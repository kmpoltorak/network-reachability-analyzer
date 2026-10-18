package storage

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func endpointFailure(e model.Endpoint) correlation.Candidate {
	return *correlation.Endpoint(e, model.Aggregate{State: "DOWN", Failures: 1, Reason: "fresh failure"}, nil, 1)
}

func TestEndpointDeletionRetainsHistoryAndUnrelatedIncidents(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	endpoints := []model.Endpoint{
		{ID: "a", Host: "a.example.net", Port: 443, Enabled: true},
		{ID: "b", Host: "b.example.net", Port: 443, Enabled: true},
		{ID: "live", Host: "live.example.net", Port: 443, Enabled: true},
		{ID: "resolved", Host: "resolved.example.net", Port: 443, Enabled: true},
	}
	if err := s.PutEndpoints(ctx, endpoints); err != nil {
		t.Fatal(err)
	}
	for _, e := range endpoints {
		if err := s.UpsertIncident(ctx, endpointFailure(e)); err != nil {
			t.Fatal(err)
		}
	}
	items, _, err := s.Incidents(ctx, "", "", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Evidence.EndpointIDs[0] == "b" {
			err = s.IncidentAction(ctx, item.ID, "acknowledge", "investigating", "operator")
		} else if item.Evidence.EndpointIDs[0] == "resolved" {
			err = s.IncidentAction(ctx, item.ID, "resolve", "manual resolution", "operator")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// Shared evidence can include a deleted target without proving that the
	// remaining targets or the shared network recovered.
	shared := endpointFailure(endpoints[0])
	shared.Fingerprint, shared.Classification = "shared/test", "POSSIBLE_SHARED_NETWORK_FAILURE"
	shared.Evidence.EndpointIDs = []string{"a", "live"}
	shared.Evidence.Sign()
	if err = s.UpsertIncident(ctx, shared); err != nil {
		t.Fatal(err)
	}
	agent := correlation.Candidate{
		Fingerprint: "agent/test", Classification: "POSSIBLE_AGENT_FAILURE",
		Title: "Agent offline", Severity: "warning", Evidence: correlation.Evidence{},
	}
	if err = s.UpsertIncident(ctx, agent); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteEndpoints(ctx, []string{"b", "resolved", "a", "a", "missing"})
	if err != nil || deleted != 3 {
		t.Fatalf("delete count: %d, %v", deleted, err)
	}
	for _, before := range items {
		got, err := s.Incident(ctx, before.ID)
		if err != nil || got.Evidence.Signature != before.Evidence.Signature || got.EvidenceVersion != before.EvidenceVersion {
			t.Fatalf("deletion discarded evidence: %+v, %v", got, err)
		}
		expected := "RESOLVED"
		if before.Evidence.EndpointIDs[0] == "live" {
			expected = "OPEN"
		}
		if got.Status != expected || expected == "RESOLVED" && got.ResolvedAt == nil {
			t.Fatalf("wrong incident state: %+v", got)
		}
		if expected == "RESOLVED" {
			// Simulate a recovery snapshot read before inventory was deleted.
			if err = s.IncidentAction(ctx, got.ID, "resolve", "fresh success quorum reached", "correlation"); err != nil {
				t.Fatal(err)
			}
		}
		timeline, err := s.Timeline(ctx, got.ID, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		deletionEvents := 0
		for _, event := range timeline {
			if event["actor"] == "correlation" && event["kind"] == "resolve" {
				t.Fatalf("late recovery replaced the resolution reason: %+v", timeline)
			}
			if event["note"] == "resolved due to endpoint deletion" && event["actor"] == "inventory" && event["kind"] == "resolve" {
				deletionEvents++
			}
		}
		wantEvents := 1
		if before.Evidence.EndpointIDs[0] == "live" || before.Evidence.EndpointIDs[0] == "resolved" {
			wantEvents = 0
		}
		if deletionEvents != wantEvents {
			t.Fatalf("incorrect deletion timeline: %+v", timeline)
		}
	}
	if deleted, err = s.DeleteEndpoints(ctx, []string{"a", "b"}); err != nil || deleted != 0 {
		t.Fatalf("repeated deletion: %d, %v", deleted, err)
	}
	dashboard, err := s.Dashboard(ctx)
	if err != nil || dashboard.ActiveIncidents != 3 {
		t.Fatalf("live endpoint, shared and agent incidents must remain active: %+v, %v", dashboard, err)
	}
}

func TestDeletedEndpointRepairIsBoundedAndDoesNotNotifyRecovery(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.PutEntity(ctx, "destinations", "webhook", alerts.Destination{
		Name: "Unused receiver", Kind: "webhook", URL: "https://example.net/notify",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutEntity(ctx, "alert_rules", "rule", alerts.Rule{
		Name: "Recovery enabled", Enabled: true, Recovery: true, CooldownSeconds: 1, Destinations: []string{"webhook"},
	}); err != nil {
		t.Fatal(err)
	}
	// Reproduce the old version: evidence survives a plain inventory DELETE.
	for i := range 101 {
		e := model.Endpoint{ID: fmt.Sprintf("orphan-%03d", i), Host: "example.net", Port: 1000 + i, Enabled: true}
		if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertIncident(ctx, endpointFailure(e)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Pool.Exec(ctx, "DELETE FROM endpoints"); err != nil {
		t.Fatal(err)
	}
	for pass, wantResolved := range []int{100, 101, 101} {
		if err := s.EvaluateAlerts(ctx); err != nil {
			t.Fatal(err)
		}
		_, total, err := s.Incidents(ctx, "RESOLVED", "", 1, 0)
		if err != nil || total != wantResolved {
			t.Fatalf("repair pass %d: %d resolved, want %d, %v", pass, total, wantResolved, err)
		}
		_, deliveries, err := s.Deliveries(ctx, 1, 0)
		if err != nil || deliveries != 0 {
			t.Fatalf("deletion queued a problem/recovery notification: %d, %v", deliveries, err)
		}
	}
	var events int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM incident_events WHERE actor = 'inventory'").Scan(&events); err != nil || events != 101 {
		t.Fatalf("repair duplicated/lost history: %d, %v", events, err)
	}
}

func TestEndpointDeletionFencesConcurrentAndLateCorrelation(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e := model.Endpoint{ID: "target", Host: "example.net", Port: 443, Enabled: true}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	candidate := endpointFailure(e)
	blocker, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err = blocker.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", candidate.Fingerprint); err != nil {
		t.Fatal(err)
	}
	correlated := make(chan error, 1)
	go func() { correlated <- s.UpsertIncident(ctx, candidate) }()
	var correlationPID int
	for {
		if err = s.Pool.QueryRow(ctx, `
			SELECT COALESCE((SELECT pid FROM pg_stat_activity
			WHERE $1::integer = ANY(pg_blocking_pids(pid)) LIMIT 1), 0)`, int(blocker.Conn().PgConn().PID())).Scan(&correlationPID); err != nil {
			t.Fatal(err)
		}
		if correlationPID != 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := s.DeleteEndpoints(ctx, []string{e.ID})
		deleted <- err
	}()
	// Deletion must wait for the correlation's shared target lock, even
	// though correlation itself is still waiting to insert the incident.
	for {
		var blocked bool
		if err = s.Pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE $1::integer = ANY(pg_blocking_pids(pid)))`, correlationPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for _, done := range []chan error{correlated, deleted} {
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
	// Changed evidence must neither reopen the retained incident nor create a
	// first incident from a snapshot whose endpoint has since disappeared.
	candidate.Evidence.Facts = []string{"late changed failure"}
	candidate.Evidence.Sign()
	if err = s.UpsertIncident(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	candidate.Fingerprint = "endpoint/never-existed"
	if err = s.UpsertIncident(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.Incidents(ctx, "", "", 10, 0)
	if err != nil || total != 1 || items[0].Status != "RESOLVED" {
		t.Fatalf("stale correlation recreated an active orphan: %+v, %v", items, err)
	}
}

func TestEndpointDeletionRollsBackWhenTimelineFails(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	e := model.Endpoint{ID: "target", Host: "example.net", Port: 443, Enabled: true}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertIncident(ctx, endpointFailure(e)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		CREATE FUNCTION reject_deletion_event() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'test timeline failure'; END $$;
		CREATE TRIGGER reject_deletion_event BEFORE INSERT ON incident_events
		FOR EACH ROW EXECUTE FUNCTION reject_deletion_event()`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteEndpoints(ctx, []string{e.ID}); err == nil {
		t.Fatal("timeline failure was ignored")
	}
	if _, err := s.Endpoint(ctx, e.ID); err != nil {
		t.Fatalf("failed deletion lost inventory: %v", err)
	}
	items, total, err := s.Incidents(ctx, "OPEN", "", 10, 0)
	if err != nil || total != 1 || items[0].ResolvedAt != nil {
		t.Fatalf("failed deletion changed incident state: %+v, %v", items, err)
	}
}
