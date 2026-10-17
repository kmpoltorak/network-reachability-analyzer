package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestAnalysisContextUsesRelatedHistoryAndRedactsAllSources(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	s.Config.LLM.Enabled = true
	s.Config.LLM.Redact = true
	a := registerAgent(t, s, "private.example.net", 1)
	e := model.Endpoint{ID: model.ID(), Host: "example.net", Port: 443, PolicyID: "default", Enabled: true}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	old := model.Observation{
		Result: model.Result{TaskID: "old-check", EndpointID: e.ID, AgentID: a.ID, Class: "TIMEOUT",
			LatencyMS: 10, ScheduledAt: time.Now().Add(-10 * time.Second), Diagnostic: "do-not-send"},
		Region: a.Region,
	}
	current := old
	current.TaskID, current.LatencyMS, current.ScheduledAt = "new-check", 30, time.Now().Add(-time.Second)
	put := func(fingerprint, classification string, observation model.Observation) Incident {
		t.Helper()
		evidence := correlation.Evidence{
			EndpointIDs: []string{observation.EndpointID}, AgentIDs: []string{observation.AgentID},
			Observations: []model.Observation{observation}, Facts: []string{"fresh measurements failed"},
		}
		evidence.Sign()
		if err := s.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint: fingerprint, Classification: classification, Title: fingerprint,
			Severity: "warning", Evidence: evidence,
		}); err != nil {
			t.Fatal(err)
		}
		incidents, _, err := s.Incidents(ctx, "", fingerprint, 10, 0)
		if err != nil || len(incidents) != 1 {
			t.Fatalf("incident setup: %+v, %v", incidents, err)
		}
		return incidents[0]
	}
	related := put("private-title-do-not-send", "POSSIBLE_LOCATION_SPECIFIC_FAILURE", old)
	if err := s.IncidentAction(ctx, related.ID, "resolve", "private-operator-note", "operator"); err != nil {
		t.Fatal(err)
	}
	unrelated := old
	unrelated.EndpointID = "unrelated-endpoint"
	put("unrelated", "POSSIBLE_ENDPOINT_FAILURE", unrelated)
	incident := put("current", "POSSIBLE_ENDPOINT_FAILURE", old)
	// Equal classifications keep the original event snapshot while the latest
	// observations advance. This provides real earlier latency context.
	put("current", "POSSIBLE_ENDPOINT_FAILURE", current)
	if err := s.IncidentAction(ctx, incident.ID, "note", "private-operator-note", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO transitions(endpoint_id, previous, state, reason, at) VALUES
		($1, 'UP', 'DOWN', 'fixture', now()), ($1, 'UNKNOWN', 'UP', 'old fixture', now() - interval '31 days')`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueAnalysis(ctx, incident.ID, true); err != nil {
		t.Fatal(err)
	}
	analyses, err := s.Analyses(ctx, incident.ID, 10, 0)
	if err != nil || len(analyses) != 1 {
		t.Fatalf("analysis not queued: %+v, %v", analyses, err)
	}
	context := analyses[0].Evidence
	if len(context.History) != 1 || context.History[0].Classification != related.Classification ||
		context.History[0].Status != "RESOLVED" || context.History[0].ResolvedAt == nil {
		t.Fatalf("history was selected by class instead of related targets: %+v", context.History)
	}
	if len(context.Transitions) != 1 || context.Transitions[0].Previous != "UP" || context.Transitions[0].State != "DOWN" {
		t.Fatalf("missing transition or wrong window: %+v", context.Transitions)
	}
	if context.WindowStart.IsZero() || context.WindowEnd.Before(context.WindowStart) || context.ContextEndpoints != 1 || context.MissingObservations != 1 {
		t.Fatalf("missing window or sampled missing observations: %+v", context)
	}
	if len(context.EarlierObservations) != 1 || context.EarlierObservations[0].LatencyMS != 10 || context.Observations[0].LatencyMS != 30 {
		t.Fatalf("earlier latency context missing/duplicated: %+v", context)
	}
	if context.Observations[0].Endpoint != context.EarlierObservations[0].Endpoint ||
		context.Observations[0].Endpoint != context.Transitions[0].Endpoint {
		t.Fatal("aliases differ between current and historical observations")
	}
	data, _ := json.Marshal(context)
	for _, secret := range []string{e.ID, a.ID, a.Region, "do-not-send", "private-operator-note"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("context leaked %s", secret)
		}
	}
}

func TestAgentOnlyAnalysisFindsRelatedHistory(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	s.Config.LLM.Enabled = true
	var current Incident
	for _, name := range []string{"prior-agent", "unrelated-agent", "current-agent"} {
		agentID := "same-agent"
		if name == "unrelated-agent" {
			agentID = "different-agent"
		}
		evidence := correlation.Evidence{AgentIDs: []string{agentID}, Facts: []string{"heartbeat overdue"}}
		evidence.Sign()
		if err := s.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint: name, Title: name, Classification: "POSSIBLE_AGENT_FAILURE", Severity: "warning", Evidence: evidence,
		}); err != nil {
			t.Fatal(err)
		}
		if name == "current-agent" {
			items, _, err := s.Incidents(ctx, "OPEN", name, 10, 0)
			if err != nil || len(items) != 1 {
				t.Fatalf("missing current incident: %+v, %v", items, err)
			}
			current = items[0]
		}
	}
	if _, err := s.QueueAnalysis(ctx, current.ID, true); err != nil {
		t.Fatal(err)
	}
	items, err := s.Analyses(ctx, current.ID, 10, 0)
	if err != nil || len(items) != 1 || len(items[0].Evidence.History) != 1 || items[0].Evidence.ContextEndpoints != 0 {
		t.Fatalf("agent-only context did not select the related agent: %+v, %v", items, err)
	}
}
