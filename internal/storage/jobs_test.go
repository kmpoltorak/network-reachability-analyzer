package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
)

func testIncident(t *testing.T, s *Store) Incident {
	t.Helper()
	evidence := correlation.Evidence{EndpointIDs: []string{}, AgentIDs: []string{}, Facts: []string{"agent heartbeat is overdue"}}
	evidence.Sign()
	if err := s.UpsertIncident(context.Background(), correlation.Candidate{
		Fingerprint: "agent/test", Classification: "POSSIBLE_AGENT_FAILURE",
		Title: "Example agent offline", Severity: "critical", Evidence: evidence,
	}); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.Incidents(context.Background(), "OPEN", "", 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("incident setup: %+v, %v", items, err)
	}
	return items[0]
}

func TestAlertDeduplicationRecoveryAndMaintenance(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	incident := testIncident(t, s)
	calls := make(chan alerts.Message, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message alerts.Message
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			t.Error(err)
		}
		calls <- message
	}))
	defer server.Close()
	if err := s.PutEntity(ctx, "destinations", "webhook", alerts.Destination{Name: "Example webhook", Kind: "webhook", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	rule := alerts.Rule{Name: "Example rule", Enabled: true, Destinations: []string{"webhook"}, CooldownSeconds: 300, Recovery: true}
	if err := s.PutEntity(ctx, "alert_rules", "rule", rule); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.EvaluateAlerts(ctx); err != nil {
			t.Fatal(err)
		}
	}
	items, total, err := s.Deliveries(ctx, 20, 0)
	if err != nil || total != 1 || items[0].Status != "queued" {
		t.Fatalf("alert deduplication: %+v, %v", items, err)
	}
	if worked, err := s.DeliverOne(ctx); err != nil || !worked {
		t.Fatalf("delivery: %v, %v", worked, err)
	}
	if message := <-calls; message.Status != "OPEN" {
		t.Fatal("problem notification lost incident state")
	}
	if err = s.IncidentAction(ctx, incident.ID, "resolve", "Recovered", "operator"); err != nil {
		t.Fatal(err)
	}
	if err = s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.DeliverOne(ctx); err != nil || !worked {
		t.Fatalf("recovery: %v, %v", worked, err)
	}
	if message := <-calls; message.Status != "RESOLVED" {
		t.Fatal("recovery notification not delivered")
	}
	if err = s.IncidentAction(ctx, incident.ID, "reopen", "Test maintenance", "operator"); err != nil {
		t.Fatal(err)
	}
	rule.MaintenanceIDs = []string{"maintenance"}
	if err = s.PutEntity(ctx, "maintenance", "maintenance", alerts.Maintenance{Name: "Planned work", StartsAt: time.Now().Add(-time.Minute), EndsAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err = s.PutEntity(ctx, "alert_rules", "rule", rule); err != nil {
		t.Fatal(err)
	}
	// Move the earlier problem outside its cooldown to isolate maintenance.
	if _, err = s.Pool.Exec(ctx, "UPDATE deliveries SET created_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	if err = s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	items, _, err = s.Deliveries(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	suppressed := false
	for _, delivery := range items {
		suppressed = suppressed || delivery.Status == "suppressed"
	}
	if !suppressed {
		t.Fatal("maintenance did not suppress a problem notification")
	}
}

func TestAnalysisQueueBudgetsAndProviderOutage(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	incident := testIncident(t, s)
	if _, err := s.QueueAnalysis(ctx, incident.ID, true); !errors.Is(err, ErrAnalysisDisabled) {
		t.Fatal("disabled AI accepted work")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	s.Config.LLM.Enabled = true
	s.Config.LLM.BaseURL, s.Config.LLM.Model = server.URL, "test-model"
	s.Config.LLM.Retries = 0
	s.Config.LLM.DailyRequests = 1
	id, err := s.QueueAnalysis(ctx, incident.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.QueueAnalysis(ctx, incident.ID, true)
	if err != nil || duplicate != id {
		t.Fatal("analysis queue did not deduplicate pending work")
	}
	if _, err = s.Pool.Exec(ctx, "UPDATE analyses SET run_after = now()"); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.AnalyzeOne(ctx); err != nil || !worked {
		t.Fatalf("outage worker: %v, %v", worked, err)
	}
	analyses, err := s.Analyses(ctx, incident.ID, 20, 0)
	if err != nil || len(analyses) != 1 || analyses[0].Status != "failed" || analyses[0].Error == "" {
		t.Fatalf("provider failure not recorded: %+v, %v", analyses, err)
	}
	if _, err = s.Pool.Exec(ctx, "UPDATE analyses SET created_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	id, err = s.QueueAnalysis(ctx, incident.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Pool.Exec(ctx, "UPDATE analyses SET run_after = now() WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	if worked, err := s.AnalyzeOne(ctx); err != nil || worked {
		t.Fatalf("daily request budget ignored: %v, %v", worked, err)
	}
	got, err := s.Incident(ctx, incident.ID)
	if err != nil || got.Status != "OPEN" || got.Classification != incident.Classification {
		t.Fatal("AI outage changed deterministic incident state")
	}
}

func TestDeferredNotificationsRespectAdmissionLimit(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	var delivered atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if err := s.PutEntity(ctx, "destinations", "webhook", alerts.Destination{Name: "Local receiver", Kind: "webhook", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	window := alerts.Maintenance{Name: "Deferred wave", StartsAt: time.Now().Add(-time.Hour), EndsAt: time.Now().Add(time.Hour)}
	if err := s.PutEntity(ctx, "maintenance", "window", window); err != nil {
		t.Fatal(err)
	}
	if err := s.PutEntity(ctx, "alert_rules", "rule", alerts.Rule{
		Name: "Deferred failures", Enabled: true, Destinations: []string{"webhook"},
		CooldownSeconds: 300, MaintenanceIDs: []string{"window"},
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		evidence := correlation.Evidence{Facts: []string{"fixture failure"}}
		evidence.Sign()
		if err := s.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint: fmt.Sprintf("deferred-%d", i), Title: "Deferred fixture", Severity: "critical",
			Classification: "POSSIBLE_ENDPOINT_FAILURE", Evidence: evidence,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	// Advance the stored maintenance/admission window without a minute-long
	// sleep. Original record creation must remain available in delivery history.
	if _, err := s.Pool.Exec(ctx, "UPDATE deliveries SET created_at = now() - interval '2 minutes', run_after = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	before, total, err := s.Deliveries(ctx, 100, 0)
	if err != nil || total != 50 {
		t.Fatalf("expected 50 deferred records: %d, %v", total, err)
	}
	created := map[string]time.Time{}
	for _, delivery := range before {
		if delivery.Status != "suppressed" {
			t.Fatalf("maintenance did not defer delivery: %+v", delivery)
		}
		created[delivery.ID] = delivery.CreatedAt
	}
	window.EndsAt = time.Now().Add(-time.Minute)
	if err := s.PutEntity(ctx, "maintenance", "window", window); err != nil {
		t.Fatal(err)
	}
	if err := s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		worked, err := s.DeliverOne(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}
	if delivered.Load() != 20 {
		t.Fatalf("deferred wave bypassed destination limit: delivered %d, want 20", delivered.Load())
	}
	if err := s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	after, _, err := s.Deliveries(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	suppressed := 0
	for _, delivery := range after {
		if !delivery.CreatedAt.Equal(created[delivery.ID]) {
			t.Fatal("re-admission rewrote original delivery history")
		}
		if delivery.Status == "suppressed" {
			suppressed++
		} else if delivery.Status != "sent" {
			t.Fatalf("unexpected extra queued delivery: %+v", delivery)
		}
	}
	if suppressed != 30 {
		t.Fatalf("remaining backlog lost: %d deferred, want 30", suppressed)
	}
}
