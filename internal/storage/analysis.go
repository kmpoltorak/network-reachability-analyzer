package storage

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/analysis"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

var ErrAnalysisDisabled = errors.New("AI analysis is disabled")
var ErrAnalysisCooldown = errors.New("analysis cooldown is active or the queue is full")

type Analysis struct {
	ID              string            `json:"id"`
	IncidentID      string            `json:"incident_id"`
	EvidenceVersion int               `json:"evidence_version"`
	Status          string            `json:"status"`
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	Evidence        analysis.Evidence `json:"evidence"`
	Output          json.RawMessage   `json:"output"`
	Error           string            `json:"error"`
	InputTokens     int               `json:"input_tokens"`
	OutputTokens    int               `json:"output_tokens"`
	EstimatedCost   float64           `json:"estimated_cost"`
	CreatedAt       time.Time         `json:"created_at"`
	CompletedAt     *time.Time        `json:"completed_at"`
}

func (s *Store) QueueAnalysis(ctx context.Context, incidentID string, manual bool) (string, error) {
	if !s.Config.LLM.Enabled {
		return "", ErrAnalysisDisabled
	}
	incident, err := s.Incident(ctx, incidentID)
	if err != nil {
		return "", err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "analysis/"+incidentID); err != nil {
		return "", err
	}
	var id, status string
	var version int
	var created time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, status, evidence_version, created_at FROM analyses
		WHERE incident_id = $1 ORDER BY created_at DESC LIMIT 1`, incidentID).
		Scan(&id, &status, &version, &created)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if status == "queued" || status == "processing" {
		return id, nil
	}
	cooldown := s.Config.LLM.CooldownSeconds
	if !manual && version == incident.EvidenceVersion {
		cooldown = max(cooldown, 3600)
	}
	if time.Since(created) < time.Duration(cooldown)*time.Second {
		return "", ErrAnalysisCooldown
	}
	var pending int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM analyses WHERE status IN ('queued', 'processing')").Scan(&pending); err != nil {
		return "", err
	}
	if pending >= 100 {
		return "", ErrAnalysisCooldown
	}
	evidence := analysis.BuildEvidence(incident.Classification, incident.Severity, incident.Evidence, s.Config.LLM.Redact)
	rows, err := tx.Query(ctx, `
		SELECT classification FROM incidents
		WHERE id != $1 AND classification = $2 ORDER BY updated_at DESC LIMIT 5`, incidentID, incident.Classification)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var classification string
		if err = rows.Scan(&classification); err != nil {
			rows.Close()
			return "", err
		}
		evidence.HistoricalClassifications = append(evidence.HistoricalClassifications, classification)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return "", err
	}
	id = model.ID()
	_, err = tx.Exec(ctx, `
		INSERT INTO analyses(id, incident_id, evidence_version, status, provider, model, evidence, run_after)
		VALUES ($1, $2, $3, 'queued', $4, $5, $6, now() + interval '3 seconds')`,
		id, incidentID, incident.EvidenceVersion, s.Config.LLM.Provider, s.Config.LLM.Model, JSON(evidence))
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (s *Store) Analyses(ctx context.Context, id string, limit, offset int) ([]Analysis, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, incident_id, evidence_version, status, provider, model, evidence, output,
		error, input_tokens, output_tokens, estimated_cost, created_at, completed_at
		FROM analyses WHERE incident_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Analysis{}
	for rows.Next() {
		var a Analysis
		if err = rows.Scan(&a.ID, &a.IncidentID, &a.EvidenceVersion, &a.Status, &a.Provider, &a.Model, &a.Evidence, &a.Output, &a.Error, &a.InputTokens, &a.OutputTokens, &a.EstimatedCost, &a.CreatedAt, &a.CompletedAt); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (s *Store) AutoAnalyze(ctx context.Context) error {
	if !s.Config.LLM.Enabled {
		return nil
	}
	rows, err := s.Pool.Query(ctx, `
		UPDATE incidents SET ai_evaluated_at = now() WHERE id IN (
		  SELECT id FROM incidents WHERE status != 'RESOLVED' AND severity IN ('warning', 'critical')
		  ORDER BY ai_evaluated_at, id LIMIT 20 FOR UPDATE SKIP LOCKED
		) RETURNING id`)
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
		if _, err = s.QueueAnalysis(ctx, id, false); err != nil && !errors.Is(err, ErrAnalysisCooldown) {
			return err
		}
	}
	return nil
}

func (s *Store) AnalyzeOne(ctx context.Context) (bool, error) {
	l := s.Config.LLM
	if !l.Enabled {
		return false, nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(72419204)").Scan(&locked); err != nil || !locked {
		return false, err
	}
	var active int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM analyses WHERE status = 'processing' AND lease_until > now()").Scan(&active); err != nil || active >= l.Concurrency {
		return false, err
	}
	var id string
	var attempts int
	var evidence analysis.Evidence
	err = tx.QueryRow(ctx, `
		SELECT id, evidence, attempts FROM analyses
		WHERE (status = 'queued' AND run_after <= now()) OR (status = 'processing' AND lease_until < now())
		ORDER BY run_after LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, &evidence, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if attempts > l.Retries {
		_, err = tx.Exec(ctx, "UPDATE analyses SET status = 'failed', error = 'retry limit reached after worker interruption', completed_at = now() WHERE id = $1", id)
		if err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}
	reservedTokens := l.InputTokens + l.OutputTokens
	reservedCost := (float64(l.InputTokens)*l.CostPerMillionInput + float64(l.OutputTokens)*l.CostPerMillionOutput) / 1e6
	var budgetDay time.Time
	var requests, tokens int
	var cost float64
	if _, err = tx.Exec(ctx, "INSERT INTO llm_daily(day) VALUES ((now() AT TIME ZONE 'UTC')::date) ON CONFLICT DO NOTHING"); err != nil {
		return false, err
	}
	err = tx.QueryRow(ctx, "SELECT day, requests, reserved_tokens, estimated_cost FROM llm_daily WHERE day = (now() AT TIME ZONE 'UTC')::date FOR UPDATE").Scan(&budgetDay, &requests, &tokens, &cost)
	if err != nil {
		return false, err
	}
	if requests >= l.DailyRequests || tokens+reservedTokens > l.DailyTokens || l.DailyCost > 0 && cost+reservedCost > l.DailyCost {
		_, err = tx.Exec(ctx, `
			UPDATE analyses SET status = 'queued', lease_until = NULL, run_after = $2
			WHERE id = $1`, id, budgetDay.AddDate(0, 0, 1))
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	// Reserve the worst-case cost before making a request. Failed and interrupted
	// requests keep their reservation because provider billing can be uncertain.
	_, err = tx.Exec(ctx, `
		UPDATE llm_daily SET requests = requests + 1, reserved_tokens = reserved_tokens + $1,
		estimated_cost = estimated_cost + $2 WHERE day = $3`, reservedTokens, reservedCost, budgetDay)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE analyses SET status = 'processing', attempts = attempts + 1,
		lease_until = now() + make_interval(secs => $2) WHERE id = $1`, id, l.TimeoutSeconds+30)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	started := time.Now()
	output, usage, analyzeErr := analysis.Analyze(ctx, l, evidence)
	s.Count(ctx, "llm_requests", 1)
	s.Count(ctx, "llm_duration_us", time.Since(started).Microseconds())
	if analyzeErr == nil {
		actualCost := (float64(usage.Input)*l.CostPerMillionInput + float64(usage.Output)*l.CostPerMillionOutput) / 1e6
		_, err = s.Pool.Exec(ctx, `
			UPDATE analyses SET status = 'done', output = $2, error = '', input_tokens = $3,
			output_tokens = $4, estimated_cost = $5, completed_at = now(), lease_until = NULL WHERE id = $1`,
			id, JSON(output), usage.Input, usage.Output, actualCost)
		return true, err
	}
	s.Count(ctx, "llm_failures", 1)
	status := "queued"
	if attempts >= l.Retries {
		status = "failed"
	}
	delay := time.Duration(5*(1<<attempts))*time.Second + time.Duration(rand.IntN(3000))*time.Millisecond
	_, err = s.Pool.Exec(ctx, `
		UPDATE analyses SET status = $2, error = $3, run_after = $4, lease_until = NULL,
		completed_at = CASE WHEN $2 = 'failed' THEN now() ELSE NULL END WHERE id = $1`,
		id, status, analyzeErr.Error(), time.Now().Add(delay))
	return true, err
}
