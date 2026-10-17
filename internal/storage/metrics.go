package storage

import (
	"context"
	"time"
)

type Sample struct {
	At        time.Time `json:"at"`
	Checks    int64     `json:"checks"`
	Successes int64     `json:"successes"`
	LatencyMS float64   `json:"latency_ms"`
}

type LLMUsage struct {
	Requests                   int64
	InputTokens, OutputTokens  int64
	ReservedTokens             int64
	ReportedCost, ReservedCost float64
}

// Reported usage includes completed successful analyses today. Reservations
// also include failed/interrupted attempts whose provider billing is uncertain.
func (s *Store) LLMUsageToday(ctx context.Context) (LLMUsage, error) {
	var usage LLMUsage
	err := s.Pool.QueryRow(ctx, `
		SELECT COALESCE(sum(input_tokens), 0), COALESCE(sum(output_tokens), 0),
		COALESCE(sum(estimated_cost), 0) FROM analyses
		WHERE status = 'done' AND completed_at >= date_trunc('day', now(), 'UTC')`).
		Scan(&usage.InputTokens, &usage.OutputTokens, &usage.ReportedCost)
	if err != nil {
		return usage, err
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT COALESCE(sum(requests), 0), COALESCE(sum(reserved_tokens), 0),
		COALESCE(sum(estimated_cost), 0) FROM llm_daily
		WHERE day = (now() AT TIME ZONE 'UTC')::date`).
		Scan(&usage.Requests, &usage.ReservedTokens, &usage.ReservedCost)
	return usage, err
}

type Dashboard struct {
	States               map[string]int   `json:"states"`
	AgentsOnline         int              `json:"agents_online"`
	AgentsTotal          int              `json:"agents_total"`
	Capacity             int              `json:"capacity"`
	Backlog              int              `json:"backlog"`
	Leased               int              `json:"leased"`
	Overdue              int              `json:"overdue"`
	OldestPendingSeconds float64          `json:"oldest_pending_seconds"`
	ActiveIncidents      int              `json:"active_incidents"`
	PendingAlerts        int              `json:"pending_alerts"`
	FailedAlerts         int              `json:"failed_alerts"`
	Counters             map[string]int64 `json:"counters"`
	Samples              []Sample         `json:"samples"`
	Regions              []map[string]any `json:"regions"`
	UpdatedAt            time.Time        `json:"updated_at"`
}

func (s *Store) Dashboard(ctx context.Context) (Dashboard, error) {
	d := Dashboard{
		States:   map[string]int{"UP": 0, "DOWN": 0, "PARTIAL": 0, "UNKNOWN": 0},
		Counters: map[string]int64{}, Samples: []Sample{}, Regions: []map[string]any{},
		UpdatedAt: time.Now().UTC(),
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT COALESCE(s.state, 'UNKNOWN'), count(*) FROM endpoints e
		LEFT JOIN endpoint_state s ON s.endpoint_id = e.id GROUP BY COALESCE(s.state, 'UNKNOWN')`)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var state string
		var count int
		if err = rows.Scan(&state, &count); err != nil {
			rows.Close()
			return d, err
		}
		d.States[state] = count
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return d, err
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE enabled AND last_seen > now() - make_interval(secs => $1)),
		COALESCE(sum((config->>'capacity')::int) FILTER (WHERE enabled AND last_seen > now() - make_interval(secs => $1)), 0)
		FROM agents`, s.Config.AgentDeadSeconds).Scan(&d.AgentsTotal, &d.AgentsOnline, &d.Capacity)
	if err != nil {
		return d, err
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'queued'), count(*) FILTER (WHERE state = 'leased'),
		count(*) FILTER (WHERE state = 'leased' AND lease_until < now()),
		COALESCE(extract(epoch FROM now() - min(scheduled_at) FILTER (WHERE state IN ('queued', 'leased'))), 0)
		FROM assignments`).Scan(&d.Backlog, &d.Leased, &d.Overdue, &d.OldestPendingSeconds)
	if err != nil {
		return d, err
	}
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM incidents WHERE status != 'RESOLVED'").Scan(&d.ActiveIncidents); err != nil {
		return d, err
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status IN ('queued', 'processing')),
		count(*) FILTER (WHERE status = 'failed') FROM deliveries`).Scan(&d.PendingAlerts, &d.FailedAlerts)
	if err != nil {
		return d, err
	}
	rows, err = s.Pool.Query(ctx, "SELECT name, value FROM system_stats ORDER BY name")
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var name string
		var value int64
		if err = rows.Scan(&name, &value); err != nil {
			rows.Close()
			return d, err
		}
		d.Counters[name] = value
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return d, err
	}
	rows, err = s.Pool.Query(ctx, `
		SELECT bucket, checks, successes, CASE WHEN checks = 0 THEN 0 ELSE latency_us::float8 / checks / 1000 END
		FROM metric_samples WHERE bucket > now() - interval '6 hours' ORDER BY bucket LIMIT 360`)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var sample Sample
		if err = rows.Scan(&sample.At, &sample.Checks, &sample.Successes, &sample.LatencyMS); err != nil {
			rows.Close()
			return d, err
		}
		d.Samples = append(d.Samples, sample)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return d, err
	}
	rows, err = s.Pool.Query(ctx, `
		SELECT a.config->>'region', count(*), count(*) FILTER (WHERE r.result->>'class' = 'SUCCESS')
		FROM latest_results r JOIN agents a ON a.id = r.agent_id
		JOIN endpoints e ON e.id = r.endpoint_id JOIN policies p ON p.id = e.policy_id
		WHERE a.enabled AND a.last_seen > now() - make_interval(secs => $1)
		AND r.scheduled_at > now() - make_interval(secs => (p.config->>'freshness_seconds')::int)
		GROUP BY a.config->>'region' ORDER BY a.config->>'region' LIMIT 100`, s.Config.AgentDeadSeconds)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var region string
		var checks, successes int
		if err = rows.Scan(&region, &checks, &successes); err != nil {
			return d, err
		}
		d.Regions = append(d.Regions, map[string]any{"region": region, "observations": checks, "successes": successes})
	}
	return d, rows.Err()
}
