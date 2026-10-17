package tests

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
)

func TestMetricsExposeQueryTimingAndLLMUsage(t *testing.T) {
	store, server := fixture(t)
	ctx := context.Background()
	metricsToken := strings.Repeat("m", 32)
	t.Setenv("NRA_METRICS_TOKEN", metricsToken)
	scrape := func(authenticate bool, expectedStatus int) map[string]float64 {
		t.Helper()
		request, _ := http.NewRequest("GET", server.URL+"/metrics", nil)
		if authenticate {
			request.Header.Set("Authorization", "Bearer "+metricsToken)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != expectedStatus {
			t.Fatalf("metrics response: %d, %s, %v", response.StatusCode, body, err)
		}
		values := map[string]float64{}
		if expectedStatus != http.StatusOK {
			return values
		}
		if !strings.Contains(response.Header.Get("Content-Type"), "text/plain") {
			t.Fatal("metrics are not Prometheus text")
		}
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 2 || strings.HasPrefix(fields[0], "#") {
				continue
			}
			value, err := strconv.ParseFloat(fields[1], 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				t.Fatalf("invalid metric sample: %s", line)
			}
			values[fields[0]] = value
		}
		return values
	}
	scrape(false, http.StatusUnauthorized)
	empty := scrape(true, http.StatusOK)
	for _, name := range []string{"nra_llm_input_tokens_today", "nra_llm_reserved_tokens_today", "nra_llm_reported_estimated_cost_today"} {
		if value, exists := empty[name]; !exists || value != 0 {
			t.Fatalf("missing zero-usage metric %s: %+v", name, empty)
		}
	}
	if _, err := store.Pool.Exec(ctx, "SELECT pg_sleep(0.025)"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pool.Exec(ctx, "SELECT 1 / 0"); err == nil {
		t.Fatal("expected a failed SQL query")
	}
	var unavailable atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		output := `{"summary":"Insufficient measurements","hypotheses":[],"diagnostic_actions":[],"remediation_actions":[],"additional_measurements":[],"insufficient_evidence":true}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": output}}},
			"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 25},
		})
	}))
	defer provider.Close()
	store.Config.LLM.Enabled = true
	store.Config.LLM.BaseURL, store.Config.LLM.Model = provider.URL, "test-model"
	store.Config.LLM.CostPerMillionInput, store.Config.LLM.CostPerMillionOutput = 2, 4
	store.Config.LLM.Retries = 0
	for _, fingerprint := range []string{"metrics-success", "metrics-outage"} {
		evidence := correlation.Evidence{EndpointIDs: []string{}, AgentIDs: []string{}, Facts: []string{"missing observations"}}
		evidence.Sign()
		if err := store.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint: fingerprint, Classification: "INSUFFICIENT_EVIDENCE", Title: fingerprint,
			Severity: "warning", Evidence: evidence,
		}); err != nil {
			t.Fatal(err)
		}
		incidents, _, err := store.Incidents(ctx, "OPEN", fingerprint, 10, 0)
		if err != nil || len(incidents) != 1 {
			t.Fatalf("incident setup: %+v, %v", incidents, err)
		}
		id, err := store.QueueAnalysis(ctx, incidents[0].ID, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.Pool.Exec(ctx, "UPDATE analyses SET run_after = now() WHERE id = $1", id); err != nil {
			t.Fatal(err)
		}
		if worked, err := store.AnalyzeOne(ctx); err != nil || !worked {
			t.Fatalf("analysis processing: %v, %v", worked, err)
		}
		unavailable.Store(true)
	}
	// Yesterday's reservations are not today's usage, independent of the DB timezone.
	if _, err := store.Pool.Exec(ctx, `INSERT INTO llm_daily(day, requests, reserved_tokens, estimated_cost)
		VALUES ((now() AT TIME ZONE 'UTC')::date - 1, 999, 999999, 1000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pool.Exec(ctx, `
		INSERT INTO analyses(id, incident_id, evidence_version, status, provider, model, evidence,
		input_tokens, output_tokens, estimated_cost, completed_at)
		SELECT id || '-yesterday', incident_id, evidence_version, 'done', provider, model, evidence,
		999999, 999999, 1000, now() - interval '1 day' FROM analyses WHERE status = 'done' LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	values := scrape(true, http.StatusOK)
	for name, expected := range map[string]float64{
		"nra_llm_requests_today": 2, "nra_llm_input_tokens_today": 100, "nra_llm_output_tokens_today": 25,
		"nra_llm_reported_estimated_cost_today": .0003,
		"nra_llm_reserved_tokens_today":         float64(2 * (store.Config.LLM.InputTokens + store.Config.LLM.OutputTokens)),
		"nra_llm_reserved_estimated_cost_today": 2 * (float64(store.Config.LLM.InputTokens)*2 + float64(store.Config.LLM.OutputTokens)*4) / 1e6,
	} {
		if got, exists := values[name]; !exists || math.Abs(got-expected) > 1e-10 {
			t.Errorf("%s = %g, want %g", name, got, expected)
		}
	}
	if values["nra_database_query_duration_seconds_count"] <= empty["nra_database_query_duration_seconds_count"] ||
		values["nra_database_query_duration_seconds_sum"] < empty["nra_database_query_duration_seconds_sum"]+.02 ||
		values["nra_database_query_errors_total"] < empty["nra_database_query_errors_total"]+1 {
		t.Fatalf("database work not reflected in metrics: %+v", values)
	}
	if values[`nra_database_query_duration_seconds_bucket{le="+Inf"}`] != values["nra_database_query_duration_seconds_count"] {
		t.Fatal("histogram +Inf does not match the completed query count")
	}
}
