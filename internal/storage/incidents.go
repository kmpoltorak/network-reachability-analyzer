package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

type Incident struct {
	ID              string               `json:"id"`
	Classification  string               `json:"classification"`
	Title           string               `json:"title"`
	Severity        string               `json:"severity"`
	Status          string               `json:"status"`
	Evidence        correlation.Evidence `json:"evidence"`
	EvidenceVersion int                  `json:"evidence_version"`
	OpenedAt        time.Time            `json:"opened_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
	ResolvedAt      *time.Time           `json:"resolved_at"`
}

var ErrIncidentNotResolved = errors.New("only resolved incidents can be deleted")

const incidentColumns = "id, classification, title, severity, status, evidence, evidence_version, opened_at, updated_at, resolved_at"

func scanIncident(row pgx.Row) (Incident, error) {
	var i Incident
	err := row.Scan(&i.ID, &i.Classification, &i.Title, &i.Severity, &i.Status, &i.Evidence, &i.EvidenceVersion, &i.OpenedAt, &i.UpdatedAt, &i.ResolvedAt)
	return i, err
}

func (s *Store) Incident(ctx context.Context, id string) (Incident, error) {
	return scanIncident(s.Pool.QueryRow(ctx, "SELECT "+incidentColumns+" FROM incidents WHERE id = $1", id))
}

func (s *Store) DeleteIncidents(ctx context.Context, ids []string) error {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Serialize the state check with reopening and correlation. Foreign keys
	// delete the timeline, analyses and deliveries in the same transaction.
	var count int
	var resolved bool
	if err = tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(bool_and(status = 'RESOLVED'), true) FROM (
			SELECT status FROM incidents WHERE id = ANY($1) ORDER BY id FOR UPDATE
		) AS selected_incidents`, ids).Scan(&count, &resolved); err != nil {
		return err
	}
	if count != len(ids) {
		return pgx.ErrNoRows
	}
	if !resolved {
		return ErrIncidentNotResolved
	}
	if _, err = tx.Exec(ctx, "DELETE FROM incidents WHERE id = ANY($1)", ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) Incidents(ctx context.Context, status, search string, limit, offset int) ([]Incident, int, error) {
	where := " WHERE ($1 = '' OR status = $1) AND ($2 = '' OR title ILIKE '%' || $2 || '%')"
	var total int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM incidents"+where, status, search).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, "SELECT "+incidentColumns+" FROM incidents"+where+" ORDER BY updated_at DESC LIMIT $3 OFFSET $4", status, search, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Incident{}
	for rows.Next() {
		i, err := scanIncident(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, i)
	}
	return items, total, rows.Err()
}

func (s *Store) UpsertIncident(ctx context.Context, candidate correlation.Candidate) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if endpointID, ok := strings.CutPrefix(candidate.Fingerprint, "endpoint/"); ok {
		// Fence a correlation snapshot against deletion. Inventory locks targets
		// before incidents too, so an old snapshot cannot recreate an orphan.
		var id string
		err = tx.QueryRow(ctx, "SELECT id FROM endpoints WHERE id = $1 FOR SHARE", endpointID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	// The fingerprint lock also serializes the first insertion across replicas.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", candidate.Fingerprint); err != nil {
		return err
	}
	var id, status, signature string
	var manual bool
	err = tx.QueryRow(ctx, `
		SELECT id, status, evidence->>'signature', manual_resolution
		FROM incidents WHERE fingerprint = $1 FOR UPDATE`, candidate.Fingerprint).
		Scan(&id, &status, &signature, &manual)
	event := "OPENED"
	if errors.Is(err, pgx.ErrNoRows) {
		id = model.ID()
		_, err = tx.Exec(ctx, `
			INSERT INTO incidents(id, fingerprint, classification, title, severity, status, evidence)
			VALUES ($1, $2, $3, $4, $5, 'OPEN', $6)`, id, candidate.Fingerprint,
			candidate.Classification, candidate.Title, candidate.Severity, JSON(candidate.Evidence))
	} else if err == nil {
		changed := signature != candidate.Evidence.Signature
		if status == "RESOLVED" && manual && !changed {
			return nil
		}
		if status == "RESOLVED" {
			event = "REOPENED"
		} else if changed {
			event = "EVIDENCE_CHANGED"
		} else {
			event = ""
		}
		_, err = tx.Exec(ctx, `
			UPDATE incidents SET classification = $2, title = $3, severity = $4, evidence = $5,
			evidence_version = evidence_version + CASE WHEN $6 OR status = 'RESOLVED' THEN 1 ELSE 0 END,
			status = CASE WHEN status = 'RESOLVED' THEN 'OPEN' ELSE status END,
			resolved_at = NULL, manual_resolution = false,
			updated_at = CASE WHEN $6 OR status = 'RESOLVED' THEN now() ELSE updated_at END
			WHERE id = $1`, id, candidate.Classification, candidate.Title, candidate.Severity, JSON(candidate.Evidence), changed)
	}
	if err != nil {
		return err
	}
	if event != "" {
		_, err = tx.Exec(ctx, `
			INSERT INTO incident_events(incident_id, kind, note, actor, evidence)
			VALUES ($1, $2, $3, 'correlation', $4)`, id, event, candidate.Classification, JSON(candidate.Evidence))
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) IncidentAction(ctx context.Context, id, action, note, actor string) error {
	if len(note) > 4000 {
		return errors.New("note exceeds 4000 bytes")
	}
	if action != "acknowledge" && action != "resolve" && action != "reopen" && action != "note" {
		return errors.New("invalid incident action")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	if err = tx.QueryRow(ctx, "SELECT status FROM incidents WHERE id = $1 FOR UPDATE", id).Scan(&status); err != nil {
		return err
	}
	switch action {
	case "acknowledge":
		if status == "RESOLVED" {
			return errors.New("cannot acknowledge a resolved incident")
		}
		_, err = tx.Exec(ctx, "UPDATE incidents SET status = 'ACKNOWLEDGED', updated_at = now() WHERE id = $1", id)
	case "resolve":
		// A recovery snapshot may finish after inventory already retired it.
		if status == "RESOLVED" && actor == "correlation" {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE incidents SET status = 'RESOLVED', resolved_at = now(), updated_at = now(), manual_resolution = $2 WHERE id = $1", id, actor != "correlation")
	case "reopen":
		_, err = tx.Exec(ctx, "UPDATE incidents SET status = 'OPEN', resolved_at = NULL, manual_resolution = false, updated_at = now(), evidence_version = evidence_version + 1 WHERE id = $1", id)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO incident_events(incident_id, kind, note, actor)
		VALUES ($1, $2, $3, $4)`, id, action, note, actor)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) Timeline(ctx context.Context, id string, limit, offset int) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT kind, note, actor, at, evidence FROM incident_events
		WHERE incident_id = $1 ORDER BY at DESC LIMIT $2 OFFSET $3`, id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var kind, note, actor string
		var at time.Time
		var evidence json.RawMessage
		if err = rows.Scan(&kind, &note, &actor, &at, &evidence); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"kind": kind, "note": note, "actor": actor, "at": at, "evidence": evidence})
	}
	return items, rows.Err()
}

func (s *Store) CorrelateEndpoint(ctx context.Context, id string) error {
	e, err := s.Endpoint(ctx, id)
	if err != nil {
		return err
	}
	var aggregate model.Aggregate
	if err = s.Pool.QueryRow(ctx, "SELECT detail FROM endpoint_state WHERE endpoint_id = $1", id).Scan(&aggregate); err != nil {
		return err
	}
	observations, err := s.Observations(ctx, id)
	if err != nil {
		return err
	}
	policy, err := s.Policy(ctx, e.PolicyID)
	if err != nil {
		return err
	}
	fresh := []model.Observation{}
	var latest time.Time
	if len(observations) > 0 {
		latest = observations[0].ScheduledAt
	}
	for _, o := range observations {
		age := time.Since(o.ScheduledAt)
		if o.AgentHealthy && o.ScheduledAt.Equal(latest) && age <= time.Duration(min(policy.FreshnessSeconds, s.Config.CorrelationSeconds))*time.Second {
			fresh = append(fresh, o)
		}
	}
	if candidate := correlation.Endpoint(e, aggregate, fresh, s.Config.FailureThreshold); candidate != nil {
		return s.UpsertIncident(ctx, *candidate)
	}
	if aggregate.State == "UP" && e.Enabled {
		var id string
		err = s.Pool.QueryRow(ctx, "SELECT id FROM incidents WHERE fingerprint = $1 AND status != 'RESOLVED'", "endpoint/"+e.ID).Scan(&id)
		if err == nil {
			return s.IncidentAction(ctx, id, "resolve", "fresh success quorum reached", "correlation")
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return nil
}

func (s *Store) CorrelateAgents(ctx context.Context) error {
	agents, _, err := s.Agents(ctx, 4096, 0)
	if err != nil {
		return err
	}
	for _, a := range agents {
		fingerprint := "agent/" + a.ID
		if a.Enabled && time.Since(a.LastSeen) > time.Duration(s.Config.AgentDeadSeconds)*time.Second {
			evidence := correlation.Evidence{
				AgentIDs: []string{a.ID}, EndpointIDs: []string{}, Observations: []model.Observation{},
				Facts: []string{"agent heartbeat is overdue"}, Contradictions: []string{},
				Region: a.Region, Labels: a.Labels,
			}
			evidence.Sign()
			err = s.UpsertIncident(ctx, correlation.Candidate{
				Fingerprint: fingerprint, Classification: "POSSIBLE_AGENT_FAILURE",
				Title: a.Name + ": heartbeat overdue", Severity: "warning", Evidence: evidence,
			})
		} else {
			var id string
			err = s.Pool.QueryRow(ctx, "SELECT id FROM incidents WHERE fingerprint = $1 AND status != 'RESOLVED'", fingerprint).Scan(&id)
			if err == nil {
				err = s.IncidentAction(ctx, id, "resolve", "agent heartbeat recovered or agent disabled", "correlation")
			} else if errors.Is(err, pgx.ErrNoRows) {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("agent correlation: %w", err)
		}
	}
	return nil
}
