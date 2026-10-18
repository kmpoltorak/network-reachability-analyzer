package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func (s *Store) EvaluateAlerts(ctx context.Context) error {
	// Repair a bounded batch from older versions before routing notifications.
	if _, err := s.Pool.Exec(ctx, retireDeletedEndpointIncidents, nil, 100); err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(72419203)").Scan(&locked); err != nil || !locked {
		return err
	}
	rules, _, err := s.Entities(ctx, "alert_rules", 1000, 0)
	if err != nil {
		return err
	}
	maintenance, _, err := s.Entities(ctx, "maintenance", 1000, 0)
	if err != nil {
		return err
	}
	windows := map[string]alerts.Maintenance{}
	for _, entity := range maintenance {
		var window alerts.Maintenance
		if err = json.Unmarshal(entity.Config, &window); err != nil {
			return err
		}
		windows[entity.ID] = window
	}
	// Deleted endpoint incidents remain in history, but must never produce a
	// recovery alert (or another problem alert while repair catches up).
	rows, err := tx.Query(ctx, "SELECT "+incidentColumns+` FROM incidents
		WHERE fingerprint NOT LIKE 'endpoint/%'
		OR EXISTS (SELECT 1 FROM endpoints e WHERE e.id = substring(incidents.fingerprint FROM 10))
		ORDER BY alert_evaluated_at, id LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	incidents := []Incident{}
	for rows.Next() {
		i, err := scanIncident(rows)
		if err != nil {
			rows.Close()
			return err
		}
		incidents = append(incidents, i)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, incident := range incidents {
		if _, err = tx.Exec(ctx, "UPDATE incidents SET alert_evaluated_at = now() WHERE id = $1", incident.ID); err != nil {
			return err
		}
		if incident.Status == "ACKNOWLEDGED" {
			continue
		}
		for _, entity := range rules {
			var rule alerts.Rule
			if err = json.Unmarshal(entity.Config, &rule); err != nil {
				return err
			}
			if !rule.Matches(incident.Severity, incident.Classification, incident.Evidence) {
				continue
			}
			if incident.Status == "RESOLVED" && !rule.Recovery {
				continue
			}
			mutedUntil := time.Time{}
			for _, id := range rule.MaintenanceIDs {
				window := windows[id]
				if !time.Now().Before(window.StartsAt) && time.Now().Before(window.EndsAt) && window.EndsAt.After(mutedUntil) {
					mutedUntil = window.EndsAt
				}
			}
			steps := append([]alerts.Escalation{{Destinations: rule.Destinations}}, rule.Escalations...)
			for level, step := range steps {
				if level > 0 && (incident.Status == "RESOLVED" || time.Since(incident.OpenedAt) < time.Duration(step.AfterSeconds)*time.Second) {
					continue
				}
				for _, destination := range step.Destinations {
					if err = s.queueAlert(ctx, tx, incident, entity.ID, destination, level, rule.CooldownSeconds, mutedUntil); err != nil {
						return err
					}
				}
			}
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) queueAlert(ctx context.Context, tx pgx.Tx, incident Incident, ruleID, destination string, level, cooldown int, mutedUntil time.Time) error {
	event := "problem"
	if incident.Status == "RESOLVED" {
		event = "recovery"
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM destinations WHERE id = $1)", destination).Scan(&exists); err != nil || !exists {
		return err
	}
	var queued, recent int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM deliveries WHERE status IN ('queued', 'processing')").Scan(&queued); err != nil {
		return err
	}
	if queued >= 1000 {
		return nil // Backpressure: the unchanged incident is evaluated again later.
	}
	if event == "problem" {
		err := tx.QueryRow(ctx, `
			SELECT count(*) FROM deliveries WHERE incident_id = $1 AND rule_id = $2
			AND destination_id = $3 AND level = $4 AND event = 'problem'
			AND status IN ('queued', 'processing', 'sent')
			AND created_at > now() - make_interval(secs => $5)
			AND generation != $6`, incident.ID, ruleID, destination, level, cooldown, incident.EvidenceVersion).Scan(&recent)
		if err != nil || recent > 0 {
			return err
		}
	}
	// Re-admitted records keep their original creation time. Count their latest
	// scheduling/send time too, so an old deferred wave cannot bypass the cap.
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM deliveries WHERE destination_id = $1
		AND status IN ('queued', 'processing', 'sent')
		AND GREATEST(created_at, run_after, sent_at) > now() - interval '1 minute'`, destination).Scan(&recent); err != nil {
		return err
	}
	if recent >= 20 && mutedUntil.IsZero() {
		mutedUntil = time.Now().Add(time.Minute)
	}
	status, runAfter := "queued", time.Now()
	if !mutedUntil.IsZero() {
		status, runAfter = "suppressed", mutedUntil
	}
	message := alerts.Message{
		IncidentID: incident.ID, Title: incident.Title, Status: incident.Status,
		Severity: incident.Severity, Classification: incident.Classification,
		Summary:       incident.Classification + ": hypothesis supported by recorded evidence",
		EndpointCount: max(incident.Evidence.AffectedEndpointCount, len(incident.Evidence.EndpointIDs)),
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deliveries(id, incident_id, rule_id, destination_id, event, generation, level, status, payload, run_after)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT(incident_id, rule_id, destination_id, event, generation, level)
		DO UPDATE SET status = excluded.status, run_after = excluded.run_after
		WHERE deliveries.status = 'suppressed' AND deliveries.run_after <= now()`,
		model.ID(), incident.ID, ruleID, destination, event, incident.EvidenceVersion, level, status, JSON(message), runAfter)
	return err
}

type Delivery struct {
	ID            string     `json:"id"`
	IncidentID    *string    `json:"incident_id"`
	DestinationID string     `json:"destination_id"`
	Event         string     `json:"event"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	Error         string     `json:"error"`
	CreatedAt     time.Time  `json:"created_at"`
	SentAt        *time.Time `json:"sent_at"`
}

func (s *Store) Deliveries(ctx context.Context, limit, offset int) ([]Delivery, int, error) {
	var total int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM deliveries").Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, incident_id, destination_id, event, status, attempts, error, created_at, sent_at
		FROM deliveries ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Delivery{}
	for rows.Next() {
		var d Delivery
		if err = rows.Scan(&d.ID, &d.IncidentID, &d.DestinationID, &d.Event, &d.Status, &d.Attempts, &d.Error, &d.CreatedAt, &d.SentAt); err != nil {
			return nil, 0, err
		}
		items = append(items, d)
	}
	return items, total, rows.Err()
}

func (s *Store) TestNotification(ctx context.Context, destination string) (string, error) {
	var queued int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM deliveries WHERE status IN ('queued', 'processing')").Scan(&queued); err != nil {
		return "", err
	}
	if queued >= 1000 {
		return "", errors.New("notification queue is full")
	}
	id := model.ID()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO deliveries(id, destination_id, event, generation, status, payload)
		VALUES ($1, $2, 'test', 0, 'queued', $3)`, id, destination,
		JSON(alerts.Message{Title: "Test notification", Status: "TEST", Severity: "info", Summary: "Requested by an operator"}))
	return id, err
}

func (s *Store) DeliverOne(ctx context.Context) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var id string
	var destination alerts.Destination
	var message alerts.Message
	var attempts int
	err = tx.QueryRow(ctx, `
		SELECT j.id, d.config, j.payload, j.attempts FROM deliveries j
		JOIN destinations d ON d.id = j.destination_id
		WHERE (j.status = 'queued' AND j.run_after <= now())
		OR (j.status = 'processing' AND j.lease_until < now())
		ORDER BY j.run_after LIMIT 1 FOR UPDATE OF j SKIP LOCKED`).
		Scan(&id, &destination, &message, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, "UPDATE deliveries SET status = 'processing', lease_until = now() + interval '45 seconds', attempts = attempts + 1 WHERE id = $1", id)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	started := time.Now()
	err = alerts.Send(ctx, destination, message)
	s.Count(ctx, "alert_duration_us", time.Since(started).Microseconds())
	if err == nil {
		s.Count(ctx, "alerts_sent", 1)
		_, err = s.Pool.Exec(ctx, "UPDATE deliveries SET status = 'sent', sent_at = now(), error = '', lease_until = NULL WHERE id = $1", id)
		return true, err
	}
	s.Count(ctx, "alerts_failed", 1)
	status := "queued"
	if attempts+1 >= 5 {
		status = "failed"
	}
	delay := time.Duration(5*(1<<min(attempts, 6))) * time.Second
	delay += time.Duration(rand.Int64N(int64(delay/2) + 1))
	_, saveErr := s.Pool.Exec(ctx, `
		UPDATE deliveries SET status = $2, error = $3, run_after = $4, lease_until = NULL
		WHERE id = $1`, id, status, err.Error(), time.Now().Add(delay))
	if saveErr != nil {
		return true, fmt.Errorf("saving notification failure: %w", saveErr)
	}
	return true, nil
}
