package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestPendingResultsSurviveOutageAndProcessRestart(t *testing.T) {
	status, submissions := http.StatusServiceUnavailable, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/agent/results" {
			submissions++
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"tasks":[]}`))
	}))
	defer server.Close()
	cfg := Config{
		Controller: server.URL, AllowHTTP: true, StateFile: filepath.Join(t.TempDir(), "state.json"),
		Concurrency: 2, BatchSize: 2, PollSeconds: 1,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	client.State = State{
		Agent: model.Agent{ID: "stable-agent", Capacity: 2}, Token: strings.Repeat("a", 64),
		Pending: []model.Result{{TaskID: "pending-check"}},
	}
	if err = client.save(); err != nil {
		t.Fatal(err)
	}
	if err = client.Cycle(context.Background()); err == nil {
		t.Fatal("outage unexpectedly succeeded")
	}
	restarted, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.State.Agent.ID != "stable-agent" || len(restarted.State.Pending) != 1 {
		t.Fatal("restart lost identity or pending results")
	}
	info, _ := os.Stat(cfg.StateFile)
	if info.Mode().Perm() != 0600 {
		t.Fatal("credentials are not stored privately")
	}
	status = http.StatusOK
	if err = restarted.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if submissions != 2 || len(restarted.State.Pending) != 0 {
		t.Fatal("recovered controller did not receive persisted results")
	}
	status = http.StatusConflict
	restarted.State.Pending = []model.Result{{TaskID: "expired-check"}}
	if err = restarted.flush(context.Background()); err != nil || len(restarted.State.Pending) != 0 {
		t.Fatal("expired leases blocked the queue")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if err = restarted.Run(ctx); err != nil || time.Since(started) > time.Second {
		t.Fatal("agent failed to shut down promptly")
	}
}

func TestAgentRequiresTLSAndPrivateState(t *testing.T) {
	cfg := Config{Controller: "http://example.com", StateFile: filepath.Join(t.TempDir(), "state.json"), Concurrency: 1, BatchSize: 1, PollSeconds: 1}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := New(cfg, log); err == nil {
		t.Fatal("plaintext controller accepted without explicit opt-in")
	}
	cfg.AllowHTTP = true
	if err := os.WriteFile(cfg.StateFile, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, log); err == nil {
		t.Fatal("world-readable credential file accepted")
	}
}

func TestMixedExpiredResultsPreserveUnsentResultsAcrossRestart(t *testing.T) {
	available := false
	delivered := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Results []model.Result `json:"results"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(input.Results) > 1 || input.Results[0].TaskID == "expired" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		id := input.Results[0].TaskID
		if id == "retry-after-restart" && !available {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		delivered[id]++
	}))
	defer server.Close()
	cfg := Config{
		Controller: server.URL, AllowHTTP: true, StateFile: filepath.Join(t.TempDir(), "state.json"),
		Concurrency: 3, BatchSize: 3, PollSeconds: 1,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	client.State = State{
		Agent: model.Agent{ID: "stable-agent", Capacity: 3}, Token: strings.Repeat("a", 64),
		Pending: []model.Result{{TaskID: "valid"}, {TaskID: "expired"}, {TaskID: "retry-after-restart"}},
	}
	if err = client.save(); err != nil {
		t.Fatal(err)
	}
	if err = client.flush(context.Background()); err == nil {
		t.Fatal("outage should retain the unsent part of the mixed batch")
	}
	restarted, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.State.Pending) != 1 || restarted.State.Pending[0].TaskID != "retry-after-restart" {
		t.Fatalf("wrong durable retry queue: %+v", restarted.State.Pending)
	}
	available = true
	if err = restarted.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(restarted.State.Pending) != 0 || delivered["valid"] != 1 || delivered["retry-after-restart"] != 1 || delivered["expired"] != 0 {
		t.Fatalf("mixed batch lost or repeated valid observations: %+v", delivered)
	}
}
