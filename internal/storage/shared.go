package storage

import (
	"context"
	"fmt"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

// The query aggregates in PostgreSQL, returning a bounded list of affected
// failure domains. Detailed evidence below is a representative bounded sample.
const freshDomainFailures = `
 FROM latest_results r
 JOIN agents a ON a.id = r.agent_id
 JOIN endpoints e ON e.id = r.endpoint_id
 JOIN policies p ON p.id = e.policy_id
 WHERE a.enabled AND e.enabled
 AND a.last_seen > now() - make_interval(secs => $1)
 AND r.scheduled_at > now() - make_interval(secs => LEAST($2, (p.config->>'freshness_seconds')::int))
 AND r.scheduled_at = (SELECT max(x.scheduled_at) FROM latest_results x WHERE x.endpoint_id = r.endpoint_id)
 AND r.result->>'class' != 'SUCCESS'
`

func (s *Store) CorrelateShared(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT a.config->>'region', a.config->>'network', count(DISTINCT r.endpoint_id)`+
		freshDomainFailures+`
		GROUP BY a.config->>'region', a.config->>'network'
		HAVING count(DISTINCT r.endpoint_id) >= $3
		ORDER BY count(DISTINCT r.endpoint_id) DESC LIMIT 100`,
		s.Config.AgentDeadSeconds, s.Config.CorrelationSeconds, s.Config.SharedThreshold)
	if err != nil {
		return err
	}
	type domain struct {
		region, network string
		count           int
	}
	domains := []domain{}
	for rows.Next() {
		var d domain
		if err = rows.Scan(&d.region, &d.network, &d.count); err != nil {
			rows.Close()
			return err
		}
		domains = append(domains, d)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, d := range domains {
		evidence := correlation.Evidence{
			AffectedEndpointCount: d.count, Region: d.region, Network: d.network,
			EndpointIDs: []string{}, AgentIDs: []string{}, Observations: []model.Observation{},
			Facts:          []string{fmt.Sprintf("%d endpoints have recent failures in one network failure domain", d.count)},
			Contradictions: []string{"shared network failure is a hypothesis; independent endpoint failures remain possible"},
		}
		rows, err = s.Pool.Query(ctx, "SELECT r.result"+freshDomainFailures+`
			AND a.config->>'region' = $3 AND a.config->>'network' = $4
			ORDER BY r.endpoint_id, r.agent_id LIMIT 64`,
			s.Config.AgentDeadSeconds, s.Config.CorrelationSeconds, d.region, d.network)
		if err != nil {
			return err
		}
		seenEndpoints, seenAgents := map[string]bool{}, map[string]bool{}
		for rows.Next() {
			var observation model.Observation
			if err = rows.Scan(&observation.Result); err != nil {
				rows.Close()
				return err
			}
			observation.AgentHealthy = true
			observation.Region, observation.Network = d.region, d.network
			evidence.Observations = append(evidence.Observations, observation)
			if !seenEndpoints[observation.EndpointID] {
				evidence.EndpointIDs = append(evidence.EndpointIDs, observation.EndpointID)
				seenEndpoints[observation.EndpointID] = true
			}
			if !seenAgents[observation.AgentID] {
				evidence.AgentIDs = append(evidence.AgentIDs, observation.AgentID)
				seenAgents[observation.AgentID] = true
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		evidence.Sign()
		if err = s.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint:    "shared/" + Hash(d.region+"\x00"+d.network),
			Classification: "POSSIBLE_SHARED_NETWORK_FAILURE", Severity: "critical",
			Title: d.region + ": correlated network failures", Evidence: evidence,
		}); err != nil {
			return err
		}
	}
	return s.recoverShared(ctx)
}

func (s *Store) recoverShared(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, evidence FROM incidents
		WHERE classification = 'POSSIBLE_SHARED_NETWORK_FAILURE' AND status != 'RESOLVED'
		ORDER BY updated_at LIMIT 100`)
	if err != nil {
		return err
	}
	type active struct {
		id       string
		evidence correlation.Evidence
	}
	items := []active{}
	for rows.Next() {
		var item active
		if err = rows.Scan(&item.id, &item.evidence); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, item := range items {
		var failures, recovered int
		err = s.Pool.QueryRow(ctx, "SELECT count(*)"+freshDomainFailures+`
			AND a.config->>'region' = $3 AND a.config->>'network' = $4`,
			s.Config.AgentDeadSeconds, s.Config.CorrelationSeconds, item.evidence.Region, item.evidence.Network).Scan(&failures)
		if err != nil {
			return err
		}
		err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM endpoint_state WHERE endpoint_id = ANY($1) AND state = 'UP'", item.evidence.EndpointIDs).Scan(&recovered)
		if err != nil {
			return err
		}
		if failures == 0 && recovered == len(item.evidence.EndpointIDs) {
			if err = s.IncidentAction(ctx, item.id, "resolve", "no fresh failures in the domain and all sampled endpoints have recovered", "correlation"); err != nil {
				return err
			}
		}
	}
	return nil
}
