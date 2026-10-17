package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

// RefreshStates rotates through a bounded batch. Updating the timestamp moves
// each endpoint to the back of the queue, so idle endpoints still become stale.
func (s *Store) RefreshStates(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT e.id FROM endpoints e LEFT JOIN endpoint_state s ON s.endpoint_id = e.id
		ORDER BY s.updated_at NULLS FIRST, e.id LIMIT $1`, s.Config.BatchSize)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err = s.RefreshEndpoint(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RefreshEndpoint(ctx context.Context, id string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var policy model.Policy
	var enabled bool
	err = tx.QueryRow(ctx, `
		SELECT p.config, e.enabled FROM endpoints e JOIN policies p ON p.id = e.policy_id
		WHERE e.id = $1 FOR UPDATE OF e`, id).Scan(&policy, &enabled)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
		SELECT r.result, a.enabled AND a.last_seen > now() - make_interval(secs => $2)
		FROM latest_results r JOIN agents a ON a.id = r.agent_id
		WHERE r.endpoint_id = $1 AND COALESCE(NULLIF(a.config->'labels', 'null'), '{}') @> $3::jsonb
		ORDER BY r.scheduled_at DESC LIMIT 512`, id, s.Config.AgentDeadSeconds, JSON(policy.Selector))
	if err != nil {
		return err
	}
	observations := []model.Observation{}
	for rows.Next() {
		var o model.Observation
		if err = rows.Scan(&o.Result, &o.AgentHealthy); err != nil {
			rows.Close()
			return err
		}
		observations = append(observations, o)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}

	// Count one round only: observations from old assignments must not inflate
	// the replication quorum when membership changes between scheduling rounds.
	if len(observations) > 0 {
		latest := observations[0].ScheduledAt
		current := observations[:0]
		for _, o := range observations {
			if o.ScheduledAt.Equal(latest) {
				current = append(current, o)
			}
		}
		observations = current
	}
	aggregate := model.AggregateResults(time.Now(), policy, observations)
	if !enabled {
		aggregate = model.Aggregate{State: "UNKNOWN", Reason: "monitoring disabled", Missing: policy.Replicas}
	}
	var previous string
	err = tx.QueryRow(ctx, "SELECT state FROM endpoint_state WHERE endpoint_id = $1", id).Scan(&previous)
	if err != nil && err != pgx.ErrNoRows {
		return err
	}
	if previous == "" {
		previous = "UNKNOWN"
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO endpoint_state(endpoint_id, state, reason, detail) VALUES ($1, $2, $3, $4)
		ON CONFLICT(endpoint_id) DO UPDATE SET state = excluded.state,
		reason = excluded.reason, detail = excluded.detail, updated_at = now()`, id, aggregate.State, aggregate.Reason, JSON(aggregate))
	if err != nil {
		return err
	}
	if previous != aggregate.State {
		_, err = tx.Exec(ctx, `
			INSERT INTO transitions(endpoint_id, previous, state, reason)
			VALUES ($1, $2, $3, $4)`, id, previous, aggregate.State, aggregate.Reason)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	return s.CorrelateEndpoint(ctx, id)
}
