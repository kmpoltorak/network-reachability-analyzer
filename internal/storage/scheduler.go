package storage

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/scheduler"
)

func (s *Store) Schedule(ctx context.Context) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var acquired bool
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(72419202)").Scan(&acquired); err != nil || !acquired {
		return err
	}

	// Lock targets before assignments, matching ingestion and inventory updates.
	// ponytail: count before cleanup; reclaimed capacity is used on the next tick.
	var pending int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM assignments WHERE state IN ('queued', 'leased')").Scan(&pending); err != nil {
		return err
	}
	if available := s.Config.MaxPending - pending; available > 0 {
		if err = s.createRounds(ctx, tx, available); err != nil {
			return err
		}
	}

	// Expired leases may be delivered again. A new token fences the old holder.
	tag, err := tx.Exec(ctx, `
		UPDATE assignments SET state = 'queued', agent_id = NULL,
		lease_token = NULL, lease_until = NULL, attempts = attempts + 1
		WHERE state = 'leased' AND lease_until < now()`)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		_, err = tx.Exec(ctx, `
			INSERT INTO system_stats(name, value) VALUES ('lease_expirations', $1)
			ON CONFLICT(name) DO UPDATE SET value = system_stats.value + excluded.value`, tag.RowsAffected())
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `
		UPDATE assignments SET agent_id = NULL
		WHERE state = 'queued' AND agent_id IN
		(SELECT id FROM agents WHERE NOT enabled OR last_seen < now() - make_interval(secs => $1))`, s.Config.AgentDeadSeconds)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE assignments SET state = 'expired', lease_token = NULL
		WHERE state IN ('queued', 'leased') AND (deadline < now() OR attempts >= 5
		OR endpoint_id IN (SELECT id FROM endpoints WHERE NOT enabled))`)
	if err != nil {
		return err
	}

	if err = s.reserveTasks(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) createRounds(ctx context.Context, tx pgx.Tx, available int) error {
	rows, err := tx.Query(ctx, `
		WITH candidates AS MATERIALIZED (
			SELECT e.id FROM endpoints e
			WHERE e.enabled AND e.next_due <= now()
			AND NOT EXISTS (SELECT 1 FROM assignments a WHERE a.endpoint_id = e.id
			                AND a.state IN ('queued', 'leased'))
			ORDER BY e.next_due, e.id LIMIT $1
		)
		SELECT e.id, e.next_due, p.config FROM candidates c
		JOIN endpoints e ON e.id = c.id JOIN policies p ON p.id = e.policy_id
		WHERE e.enabled AND e.next_due <= now()
		ORDER BY e.id FOR UPDATE OF e`, s.Config.BatchSize)
	if err != nil {
		return err
	}
	type dueEndpoint struct {
		id     string
		at     time.Time
		policy model.Policy
	}
	due := []dueEndpoint{}
	for rows.Next() {
		var d dueEndpoint
		if err = rows.Scan(&d.id, &d.at, &d.policy); err != nil {
			rows.Close()
			return err
		}
		due = append(due, d)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	// Wait for short aggregation locks instead of repeatedly skipping a target.
	// Acquire locks in ID order, then restore oldest-due scheduling priority.
	sort.Slice(due, func(i, j int) bool {
		if due[i].at.Equal(due[j].at) {
			return due[i].id < due[j].id
		}
		return due[i].at.Before(due[j].at)
	})

	for _, d := range due {
		if available < d.policy.Replicas {
			break
		}
		now := time.Now().UTC()
		deadline := now.Add(time.Duration(max(d.policy.IntervalSeconds, s.Config.LeaseSeconds*3)) * time.Second)
		for slot := range d.policy.Replicas {
			_, err = tx.Exec(ctx, `
				INSERT INTO assignments(id, endpoint_id, scheduled_at, slot, state, deadline, timeout_ms)
				VALUES ($1, $2, $3, $4, 'queued', $5, $6)`, model.ID(), d.id, now, slot, deadline, d.policy.TimeoutMS)
			if err != nil {
				return err
			}
		}
		available -= d.policy.Replicas
		jitter := rand.Float64() * 0.05
		next := now.Add(time.Duration(float64(d.policy.IntervalSeconds)*(1+jitter)) * time.Second)
		if _, err = tx.Exec(ctx, "UPDATE endpoints SET next_due = $2 WHERE id = $1", d.id, next); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) reserveTasks(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `
		SELECT a.config, a.id,
		(SELECT count(*) FROM assignments t WHERE t.agent_id = a.id AND t.state IN ('queued', 'leased'))
		FROM agents a WHERE a.enabled AND a.last_seen > now() - make_interval(secs => $1)
		ORDER BY a.id LIMIT 4096`, s.Config.AgentDeadSeconds)
	if err != nil {
		return err
	}
	agents := []model.Agent{}
	for rows.Next() {
		var a model.Agent
		if err = rows.Scan(&a, &a.ID, &a.Workload); err != nil {
			rows.Close()
			return err
		}
		a.Enabled = true
		agents = append(agents, a)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(agents) == 0 {
		return err
	}

	rows, err = tx.Query(ctx, `
		SELECT t.id, t.endpoint_id, t.scheduled_at, p.config
		FROM assignments t JOIN endpoints e ON e.id = t.endpoint_id
		JOIN policies p ON p.id = e.policy_id
		WHERE t.state = 'queued' AND t.agent_id IS NULL
		ORDER BY t.scheduled_at, t.slot LIMIT $1 FOR UPDATE OF t SKIP LOCKED`, s.Config.BatchSize)
	if err != nil {
		return err
	}
	type waiting struct {
		id, endpointID string
		at             time.Time
		policy         model.Policy
	}
	tasks := []waiting{}
	for rows.Next() {
		var t waiting
		if err = rows.Scan(&t.id, &t.endpointID, &t.at, &t.policy); err != nil {
			rows.Close()
			return err
		}
		tasks = append(tasks, t)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, t := range tasks {
		used, domains := map[string]bool{}, map[string]bool{}
		assigned, err := tx.Query(ctx, `
			SELECT a.id, a.config->>'region', a.config->>'network'
			FROM assignments t JOIN agents a ON a.id = t.agent_id
			WHERE t.endpoint_id = $1 AND t.scheduled_at = $2`, t.endpointID, t.at)
		if err != nil {
			return err
		}
		for assigned.Next() {
			var id, region, network string
			if err = assigned.Scan(&id, &region, &network); err != nil {
				assigned.Close()
				return err
			}
			used[id], domains[region+"/"+network] = true, true
		}
		assigned.Close()
		if err = assigned.Err(); err != nil {
			return err
		}
		a := scheduler.Select(agents, t.policy.Selector, used, domains)
		if a == nil {
			continue
		}
		if _, err = tx.Exec(ctx, "UPDATE assignments SET agent_id = $2 WHERE id = $1", t.id, a.ID); err != nil {
			return err
		}
		for i := range agents {
			if agents[i].ID == a.ID {
				agents[i].Workload++
				break
			}
		}
	}
	return nil
}

func (s *Store) Acquire(ctx context.Context, agentID string, limit int) ([]model.Task, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var capacity, active int
	if err = tx.QueryRow(ctx, "SELECT (config->>'capacity')::int FROM agents WHERE id = $1 AND enabled FOR UPDATE", agentID).Scan(&capacity); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM assignments WHERE agent_id = $1 AND state = 'leased' AND lease_until > now()", agentID).Scan(&active); err != nil {
		return nil, err
	}
	limit = max(0, min(limit, capacity-active, s.Config.BatchSize))
	rows, err := tx.Query(ctx, `
		SELECT t.id, e.id, e.host, e.port, t.timeout_ms, t.scheduled_at
		FROM assignments t JOIN endpoints e ON e.id = t.endpoint_id
		WHERE t.agent_id = $1 AND t.state = 'queued' AND t.deadline > now() AND e.enabled
		ORDER BY t.scheduled_at, t.id LIMIT $2 FOR UPDATE OF t SKIP LOCKED`, agentID, limit)
	if err != nil {
		return nil, err
	}
	tasks := []model.Task{}
	for rows.Next() {
		var t model.Task
		if err = rows.Scan(&t.ID, &t.EndpointID, &t.Host, &t.Port, &t.TimeoutMS, &t.ScheduledAt); err != nil {
			rows.Close()
			return nil, err
		}
		t.AgentID = agentID
		t.LeaseToken = Secret()
		t.LeaseUntil = time.Now().UTC().Add(time.Duration(s.Config.LeaseSeconds) * time.Second)
		tasks = append(tasks, t)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range tasks {
		_, err = tx.Exec(ctx, "UPDATE assignments SET state = 'leased', lease_token = $2, lease_until = $3 WHERE id = $1", t.ID, t.LeaseToken, t.LeaseUntil)
		if err != nil {
			return nil, err
		}
	}
	return tasks, tx.Commit(ctx)
}

var ErrStaleLease = errors.New("result does not hold a current lease")

func (s *Store) Ingest(ctx context.Context, agentID string, results []model.Result) error {
	if len(results) == 0 || len(results) > model.MaxResultBatch {
		return errors.New("result batch must contain 1..512 results")
	}
	endpointIDs := map[string]bool{}
	for _, r := range results {
		if err := r.Validate(); err != nil {
			return err
		}
		endpointIDs[r.EndpointID] = true
	}
	ids := make([]string, 0, len(endpointIDs))
	for id := range endpointIDs {
		ids = append(ids, id)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock targets before tasks, in the same order as inventory updates. A target
	// edit either removes these observations afterward or fences this whole batch.
	var targets int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT id FROM endpoints WHERE id = ANY($1) ORDER BY id FOR SHARE
		) AS locked_targets`, ids).Scan(&targets)
	if err != nil {
		return err
	}
	if targets != len(ids) {
		return ErrStaleLease
	}
	results = append([]model.Result(nil), results...)
	sort.Slice(results, func(i, j int) bool { return results[i].TaskID < results[j].TaskID })
	counters := map[string]int64{}
	var successes, latencyUS int64
	for _, r := range results {
		var endpointID, owner, token, state string
		var scheduled, lease time.Time
		var timeout int
		err = tx.QueryRow(ctx, `
			SELECT endpoint_id, COALESCE(agent_id, ''), COALESCE(lease_token, ''), state,
			       scheduled_at, COALESCE(lease_until, scheduled_at), timeout_ms
			FROM assignments WHERE id = $1 FOR UPDATE`, r.TaskID).
			Scan(&endpointID, &owner, &token, &state, &scheduled, &lease, &timeout)
		if err != nil {
			return ErrStaleLease
		}
		if owner != agentID || r.AgentID != agentID || r.EndpointID != endpointID || r.LeaseToken != token || !r.ScheduledAt.Equal(scheduled) {
			return ErrStaleLease
		}
		if state == "done" {
			continue // Successful retries acknowledge the same scheduled check once.
		}
		if state != "leased" || time.Now().After(lease) {
			return ErrStaleLease
		}
		// Server-owned receipt and schedule times control freshness. Agent clocks
		// may drift slightly but cannot push invented observations into the future.
		if r.CompletedAt.After(time.Now().Add(30*time.Second)) || r.StartedAt.Before(scheduled.Add(-30*time.Second)) || r.DurationMS > float64(timeout)+1000 {
			return fmt.Errorf("result timestamps outside task bounds")
		}
		r.LeaseToken = "" // Never retain a usable lease capability in evidence or API responses.
		counters["checks_total"]++
		counters["checks_"+r.Class]++
		if r.Class == "SUCCESS" {
			successes++
		}
		latencyUS += int64(r.LatencyMS * 1000)
		for i, bound := range []float64{1, 5, 10, 50, 100, 500, 1000, 5000, 60000} {
			if r.LatencyMS <= bound {
				counters[fmt.Sprintf("latency_bucket_%d", i)]++
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE assignments SET state = 'done' WHERE id = $1", r.TaskID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO latest_results(endpoint_id, agent_id, task_id, scheduled_at, result)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT(endpoint_id, agent_id) DO UPDATE
			SET task_id = excluded.task_id, scheduled_at = excluded.scheduled_at,
			    result = excluded.result, received_at = now()
			WHERE latest_results.scheduled_at < excluded.scheduled_at`, endpointID, agentID, r.TaskID, scheduled, JSON(r))
		if err != nil {
			return err
		}
		if s.Config.RawRetentionHours > 0 {
			if _, err = tx.Exec(ctx, "INSERT INTO raw_results(task_id, result) VALUES ($1, $2) ON CONFLICT DO NOTHING", r.TaskID, JSON(r)); err != nil {
				return err
			}
		}
	}
	counters["latency_sum_us"] = latencyUS
	names := make([]string, 0, len(counters))
	for name := range counters {
		names = append(names, name)
	}
	// All batches lock shared metric rows in the same order. Random map order
	// would introduce avoidable deadlocks between concurrent ingestion requests.
	sort.Strings(names)
	for _, name := range names {
		value := counters[name]
		_, err = tx.Exec(ctx, `
			INSERT INTO system_stats(name, value) VALUES ($1, $2)
			ON CONFLICT(name) DO UPDATE SET value = system_stats.value + excluded.value`, name, value)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO metric_samples(bucket, checks, successes, latency_us)
		VALUES (date_trunc('minute', now()), $1, $2, $3)
		ON CONFLICT(bucket) DO UPDATE SET checks = metric_samples.checks + excluded.checks,
		successes = metric_samples.successes + excluded.successes, latency_us = metric_samples.latency_us + excluded.latency_us`,
		counters["checks_total"], successes, latencyUS)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.Count(ctx, "results_ingested", counters["checks_total"])
	return nil
}
