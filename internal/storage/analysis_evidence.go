package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/analysis"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
)

func (s *Store) analysisEvidence(ctx context.Context, tx pgx.Tx, incident Incident) (analysis.Evidence, error) {
	e := analysis.BuildEvidence(incident.Classification, incident.Severity, incident.Evidence, false)
	e.WindowEnd = time.Now().UTC()
	e.WindowStart = e.WindowEnd.Add(-time.Duration(s.Config.CorrelationSeconds) * time.Second)
	e.EarlierObservations = []analysis.Observation{}
	e.Transitions = []analysis.Transition{}
	e.History = []analysis.HistoricalIncident{}
	ids := append([]string{}, incident.Evidence.EndpointIDs[:min(32, len(incident.Evidence.EndpointIDs))]...)
	// Counts describe this bounded endpoint sample and the latest stored
	// aggregate, not unobserved endpoints elsewhere in a large shared incident.
	err := tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(sum(COALESCE((s.detail->>'missing')::int,
		(p.config->>'replicas')::int)), 0) FROM endpoints e JOIN policies p ON p.id = e.policy_id
		LEFT JOIN endpoint_state s ON s.endpoint_id = e.id WHERE e.id = ANY($1)`, ids).
		Scan(&e.ContextEndpoints, &e.MissingObservations)
	if err != nil {
		return e, err
	}
	rows, err := tx.Query(ctx, `
		SELECT endpoint_id, previous, state, at FROM transitions
		WHERE endpoint_id = ANY($1) AND at BETWEEN $2 AND $3 ORDER BY at DESC, id DESC LIMIT 32`, ids, e.WindowStart, e.WindowEnd)
	if err != nil {
		return e, err
	}
	for rows.Next() {
		var transition analysis.Transition
		if err = rows.Scan(&transition.Endpoint, &transition.Previous, &transition.State, &transition.At); err != nil {
			rows.Close()
			return e, err
		}
		e.Transitions = append(e.Transitions, transition)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return e, err
	}
	rows, err = tx.Query(ctx, `
		SELECT evidence FROM incident_events WHERE incident_id = $1 AND evidence IS NOT NULL
		AND at BETWEEN $2 AND $3 ORDER BY at DESC, id DESC LIMIT 4`, incident.ID, e.WindowStart, e.WindowEnd)
	if err != nil {
		return e, err
	}
	seen := map[string]bool{}
	for rows.Next() {
		var previous correlation.Evidence
		if err = rows.Scan(&previous); err != nil {
			rows.Close()
			return e, err
		}
		for _, old := range previous.Observations {
			key := old.TaskID
			if seen[key] || old.ScheduledAt.Before(e.WindowStart) || len(e.EarlierObservations) >= 16 {
				continue
			}
			for _, current := range e.Observations {
				if old.EndpointID == current.Endpoint && old.AgentID == current.Agent && old.ScheduledAt.Before(current.ScheduledAt) {
					observation := analysis.Observation{
						ID:       fmt.Sprintf("earlier-observation-%d", len(e.EarlierObservations)+1),
						Endpoint: old.EndpointID, Agent: old.AgentID, Region: old.Region,
						Class: old.Class, LatencyMS: old.LatencyMS, ScheduledAt: old.ScheduledAt,
					}
					e.EarlierObservations = append(e.EarlierObservations, observation)
					seen[key] = true
					break
				}
			}
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return e, err
	}
	rows, err = tx.Query(ctx, `
		SELECT classification, severity, status, opened_at, resolved_at,
		GREATEST(COALESCE((evidence->>'affected_endpoint_count')::int, 0),
		jsonb_array_length(COALESCE(NULLIF(evidence->'endpoint_ids', 'null'), '[]')))
		FROM incidents WHERE id != $1 AND updated_at >= $6 AND (
		(evidence->'endpoint_ids') ?| $2 OR
		(cardinality($2) = 0 AND (evidence->'agent_ids') ?| $3) OR
		($4 != '' AND evidence->>'network' = $4 AND evidence->>'region' = $5))
		ORDER BY updated_at DESC, id LIMIT 5`, incident.ID, ids, incident.Evidence.AgentIDs,
		incident.Evidence.Network, incident.Evidence.Region, e.WindowEnd.AddDate(0, 0, -s.Config.HistoryDays))
	if err != nil {
		return e, err
	}
	for rows.Next() {
		var historical analysis.HistoricalIncident
		if err = rows.Scan(&historical.Classification, &historical.Severity, &historical.Status,
			&historical.OpenedAt, &historical.ResolvedAt, &historical.EndpointCount); err != nil {
			rows.Close()
			return e, err
		}
		e.History = append(e.History, historical)
		e.HistoricalClassifications = append(e.HistoricalClassifications, historical.Classification)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return e, err
	}
	if s.Config.LLM.Redact {
		analysis.Redact(&e)
	}
	return e, nil
}
