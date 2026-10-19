package tests

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/agent"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/controller"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/correlation"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

func TestBrowserWorkflows(t *testing.T) {
	if os.Getenv("NRA_BROWSER_TEST") != "1" {
		t.Skip("run the explicit browser suite after building frontend assets")
	}
	if os.Getenv("NRA_TEST_DATABASE_URL") == "" {
		t.Fatal("browser tests require an isolated NRA_TEST_DATABASE_URL")
	}
	store, server := fixture(t)
	// The real agent heartbeats every 15 seconds. Keep a scheduling margin while
	// still testing a custom health window shorter than the 90-second default.
	store.Config.AgentDeadSeconds = 45
	policy := model.DefaultPolicy()
	policy.IntervalSeconds, policy.TimeoutMS, policy.FreshnessSeconds = 2, 200, 30
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	// Synthetic history keeps both charts visible for native theme checks.
	if _, err := store.Pool.Exec(ctx, `
		INSERT INTO metric_samples(bucket, checks, successes, latency_us) VALUES
		(date_trunc('minute', now()) - interval '2 minutes', 60, 59, 300000),
		(date_trunc('minute', now()) - interval '1 minute', 120, 120, 900000)`); err != nil {
		t.Fatal(err)
	}
	if err := store.PutEntity(ctx, "policies", "default", policy); err != nil {
		t.Fatal(err)
	}
	if err := store.PutOperator(ctx, storage.Operator{ID: "browser-viewer", Username: "browser-viewer", Role: "viewer"}, "viewer-test-password"); err != nil {
		t.Fatal(err)
	}
	if err := store.PutOperator(ctx, storage.Operator{ID: "browser-operator", Username: "browser-operator", Role: "operator"}, "operator-test-password"); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{
		"Resolved fixture incident", "Bulk desktop one", "Bulk desktop two",
		"Bulk mobile one", "Bulk mobile two",
	} {
		if err := store.UpsertIncident(ctx, correlation.Candidate{
			Fingerprint: "browser/" + title, Title: title, Severity: "warning",
			Classification: "POSSIBLE_ENDPOINT_FAILURE", Evidence: correlation.Evidence{EndpointIDs: []string{}, AgentIDs: []string{}},
		}); err != nil {
			t.Fatal(err)
		}
		incidents, _, err := store.Incidents(ctx, "OPEN", title, 1, 0)
		if err != nil || len(incidents) != 1 {
			t.Fatalf("resolved incident fixture: %+v, %v", incidents, err)
		}
		if err = store.IncidentAction(ctx, incidents[0].ID, "resolve", "browser fixture", "operator"); err != nil {
			t.Fatal(err)
		}
	}
	staleToken, err := store.Provision(ctx, model.Agent{Name: "Stale fixture agent", Region: "east", Capacity: 1})
	if err != nil {
		t.Fatal(err)
	}
	stale, _, err := store.Register(ctx, staleToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Pool.Exec(ctx, "UPDATE agents SET last_seen = now() - interval '60 seconds' WHERE id = $1", stale.ID); err != nil {
		t.Fatal(err)
	}
	token, err := store.Provision(ctx, model.Agent{Name: "Browser fixture agent", Region: "west", Capacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := agent.New(agent.Config{
		Controller: server.URL, AllowHTTP: true, Concurrency: 4, BatchSize: 4,
		PollSeconds: 1, StateFile: filepath.Join(t.TempDir(), "agent.json"),
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Register(ctx, token); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connection.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, closedPort, _ := net.SplitHostPort(closed.Addr().String())
	closed.Close()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		(&controller.Controller{Store: store, Log: log}).Run(ctx)
	}()
	agentFinished := make(chan error, 1)
	go func() { agentFinished <- client.Run(ctx) }()
	defer func() {
		cancel()
		<-finished
		if err := <-agentFinished; err != nil {
			t.Error(err)
		}
	}()
	command := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test")
	originalConfig := store.Config
	command.Dir = "../web"
	command.Env = append(os.Environ(),
		"NRA_BROWSER_URL="+server.URL, "NRA_BROWSER_TARGET_PORT="+port,
		"NRA_BROWSER_CLOSED_PORT="+closedPort)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 5 * time.Second
	if err := command.Run(); err != nil {
		t.Fatalf("browser workflows failed: %v", err)
	}
	if !reflect.DeepEqual(store.Config, originalConfig) {
		t.Fatal("saving settings changed the running controller before restart")
	}
	encoded, err := json.Marshal(originalConfig)
	if err != nil {
		t.Fatal(err)
	}
	var expected, saved map[string]any
	if err = json.Unmarshal(encoded, &expected); err != nil {
		t.Fatal(err)
	}
	expected["max_pending"] = float64(12000)
	llm := expected["llm"].(map[string]any)
	llm["provider"], llm["base_url"], llm["model"] = "ollama", "http://127.0.0.1:11434", "fixture-model"
	llm["daily_cost"], llm["cost_per_million_input"], llm["redact"] = 1.25, 0.125, false
	if err = store.Pool.QueryRow(ctx, "SELECT config FROM controller_settings WHERE id").Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, expected) {
		t.Fatal("individual controller/AI fields lost values or nesting while saving settings")
	}
}
