package api

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
)

func (s *Server) metricsAuthorized(r *http.Request) bool {
	if token := os.Getenv("NRA_METRICS_TOKEN"); len(token) >= 32 {
		provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(token), []byte(provided)) == 1 {
			return true
		}
	}
	cookie, err := r.Cookie("nra_session")
	if err != nil {
		return false
	}
	_, err = s.Store.Session(r.Context(), cookie.Value)
	return err == nil
}

func (s *Server) metricsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/dashboard", s.operator("viewer", func(w http.ResponseWriter, r *http.Request) {
		dashboard, err := s.Store.Dashboard(r.Context())
		if err != nil {
			s.failure(w, err)
			return
		}
		respond(w, http.StatusOK, dashboard)
	}))
	// Metrics are authenticated because even aggregate inventory information may
	// be sensitive. Prometheus can use the dedicated NRA_METRICS_TOKEN below.
	mux.HandleFunc("GET /metrics", s.metrics)
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if !s.metricsAuthorized(r) {
		problem(w, http.StatusUnauthorized, "metrics credential required")
		return
	}
	d, err := s.Store.Dashboard(r.Context())
	if err != nil {
		s.failure(w, err)
		return
	}
	usage, err := s.Store.LLMUsageToday(r.Context())
	if err != nil {
		s.failure(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	for _, state := range []string{"UP", "DOWN", "PARTIAL", "UNKNOWN"} {
		fmt.Fprintf(w, "nra_endpoints{state=%q} %d\n", state, d.States[state])
	}
	fmt.Fprintf(w, "nra_agents_online %d\nnra_agents_total %d\nnra_agent_capacity %d\n", d.AgentsOnline, d.AgentsTotal, d.Capacity)
	fmt.Fprintf(w, "nra_tasks_queued %d\nnra_tasks_leased %d\nnra_tasks_overdue %d\n", d.Backlog, d.Leased, d.Overdue)
	fmt.Fprintf(w, "nra_oldest_pending_seconds %f\nnra_incidents_active %d\n", d.OldestPendingSeconds, d.ActiveIncidents)
	fmt.Fprintf(w, "nra_alerts_pending %d\nnra_alerts_failed %d\n", d.PendingAlerts, d.FailedAlerts)
	names := make([]string, 0, len(d.Counters))
	for name := range d.Counters {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !strings.HasPrefix(name, "latency_bucket_") {
			fmt.Fprintf(w, "nra_%s %d\n", name, d.Counters[name])
		}
	}
	fmt.Fprintln(w, "# TYPE nra_check_latency_seconds histogram")
	for i, bound := range []string{"0.001", "0.005", "0.01", "0.05", "0.1", "0.5", "1", "5", "60"} {
		fmt.Fprintf(w, "nra_check_latency_seconds_bucket{le=%q} %d\n", bound, d.Counters[fmt.Sprintf("latency_bucket_%d", i)])
	}
	fmt.Fprintf(w, "nra_check_latency_seconds_bucket{le=\"+Inf\"} %d\n", d.Counters["checks_total"])
	fmt.Fprintf(w, "nra_check_latency_seconds_count %d\n", d.Counters["checks_total"])
	fmt.Fprintf(w, "nra_check_latency_seconds_sum %f\n", float64(d.Counters["latency_sum_us"])/1e6)
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	fmt.Fprintf(w, "nra_controller_heap_bytes %d\nnra_controller_goroutines %d\n", memory.HeapAlloc, runtime.NumGoroutine())
	fmt.Fprintf(w, "nra_database_connections %d\n", s.Store.Pool.Stat().TotalConns())
	queries := s.Store.QueryMetrics()
	fmt.Fprintln(w, "# TYPE nra_database_query_duration_seconds histogram")
	for _, bucket := range queries.Buckets {
		fmt.Fprintf(w, "nra_database_query_duration_seconds_bucket{le=%q} %d\n", fmt.Sprint(bucket.UpperSeconds), bucket.Count)
	}
	fmt.Fprintf(w, "nra_database_query_duration_seconds_bucket{le=\"+Inf\"} %d\n", queries.Count)
	fmt.Fprintf(w, "nra_database_query_duration_seconds_count %d\n", queries.Count)
	fmt.Fprintf(w, "nra_database_query_duration_seconds_sum %g\n", queries.DurationSeconds)
	fmt.Fprintln(w, "# TYPE nra_database_query_errors_total counter")
	fmt.Fprintf(w, "nra_database_query_errors_total %d\n", queries.Errors)
	// UTC-day gauges reset at midnight; they must not be exported as counters.
	for _, metric := range []struct {
		name  string
		value float64
	}{
		{"nra_llm_requests_today", float64(usage.Requests)},
		{"nra_llm_input_tokens_today", float64(usage.InputTokens)},
		{"nra_llm_output_tokens_today", float64(usage.OutputTokens)},
		{"nra_llm_reported_estimated_cost_today", usage.ReportedCost},
		{"nra_llm_reserved_tokens_today", float64(usage.ReservedTokens)},
		{"nra_llm_reserved_estimated_cost_today", usage.ReservedCost},
	} {
		fmt.Fprintf(w, "# TYPE %s gauge\n%s %g\n", metric.name, metric.name, metric.value)
	}
}
