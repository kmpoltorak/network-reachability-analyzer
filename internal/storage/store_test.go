package storage

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("NRA_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set NRA_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + model.ID()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	cfg := config.Defaults()
	cfg.DatabaseURL = u.String()
	cfg.AdminPassword = "test-password-for-local-db"
	cfg.SecureCookies = false
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		_, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	return s
}

func registerAgent(t *testing.T, s *Store, region string, capacity int) model.Agent {
	t.Helper()
	ctx := context.Background()
	token, err := s.Provision(ctx, model.Agent{
		Name: region, Region: region, Network: region,
		Labels: map[string]string{}, Capabilities: []string{"tcp"}, Capacity: capacity,
	})
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := s.Register(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Register(ctx, token); err == nil {
		t.Fatal("provisioning token was reusable")
	}
	return a
}

func result(t model.Task, class string) model.Result {
	start := time.Now().UTC()
	return model.Result{
		TaskID: t.ID, EndpointID: t.EndpointID, AgentID: t.AgentID,
		LeaseToken: t.LeaseToken, ScheduledAt: t.ScheduledAt,
		StartedAt: start, CompletedAt: start.Add(time.Millisecond),
		DurationMS: 1, LatencyMS: 1, Class: class,
	}
}

func TestReplicatedMonitoringIdempotencyAndRecovery(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	policy := model.DefaultPolicy()
	policy.Mode, policy.Replicas, policy.Quorum = "replicated", 3, 2
	if err := s.PutEntity(ctx, "policies", "replicated", policy); err != nil {
		t.Fatal(err)
	}
	agents := []model.Agent{
		registerAgent(t, s, "west", 2), registerAgent(t, s, "east", 2), registerAgent(t, s, "north", 2),
	}
	e := model.Endpoint{ID: model.ID(), Host: "example.com", Port: 443, Enabled: true, PolicyID: "replicated"}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	for i, a := range agents {
		tasks, err := s.Acquire(ctx, a.ID, 2)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("agent %s tasks: %+v, %v", a.ID, tasks, err)
		}
		class := "CONNECTION_REFUSED"
		if i == 2 {
			class = "SUCCESS"
		}
		batch := []model.Result{result(tasks[0], class)}
		if err = s.Ingest(ctx, a.ID, batch); err != nil {
			t.Fatal(err)
		}
		if err = s.Ingest(ctx, a.ID, batch); err != nil {
			t.Fatalf("idempotent retry: %v", err)
		}
	}
	if err := s.RefreshEndpoint(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Endpoint(ctx, e.ID)
	if err != nil || got.State != "PARTIAL" {
		t.Fatalf("conflicting observations: %+v, %v", got, err)
	}
	dashboard, err := s.Dashboard(ctx)
	if err != nil || dashboard.Counters["checks_total"] != 3 {
		t.Fatalf("duplicates inflated checks: %+v, %v", dashboard.Counters, err)
	}
	incidents, total, err := s.Incidents(ctx, "OPEN", "", 20, 0)
	if err != nil || total != 1 || incidents[0].Classification != "POSSIBLE_LOCATION_SPECIFIC_FAILURE" {
		t.Fatalf("correlation: %+v, %v", incidents, err)
	}
	if err = s.RefreshEndpoint(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	incidents, total, err = s.Incidents(ctx, "OPEN", "", 20, 0)
	if err != nil || total != 1 || incidents[0].EvidenceVersion != 1 {
		t.Fatalf("stable incident identity/version: %+v, %v", incidents, err)
	}
	if _, err = s.Pool.Exec(ctx, "UPDATE agents SET last_seen = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	if err = s.RefreshEndpoint(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Endpoint(ctx, e.ID)
	if got.State != "UNKNOWN" {
		t.Fatalf("offline agents became failed connections: %s", got.State)
	}
	incidents, total, _ = s.Incidents(ctx, "OPEN", "", 20, 0)
	if total != 1 {
		t.Fatal("missing evidence incorrectly resolved an incident")
	}
}

func TestLeaseFencingAndControllerRestart(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := registerAgent(t, s, "west", 1)
	b := registerAgent(t, s, "east", 1)
	e := model.Endpoint{ID: model.ID(), Host: "example.net", Port: 443, Enabled: true, PolicyID: "default"}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	var old model.Task
	for _, agent := range []model.Agent{a, b} {
		tasks, err := s.Acquire(ctx, agent.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 1 {
			old = tasks[0]
		}
	}
	if old.ID == "" {
		t.Fatal("no sharded task assigned")
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE assignments SET lease_until = now() - interval '1 second' WHERE id = $1", old.ID); err != nil {
		t.Fatal(err)
	}
	// Reopen the same schema with a second controller, preserving its task queue.
	restarted, err := Open(ctx, s.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err = restarted.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if err = restarted.Ingest(ctx, old.AgentID, []model.Result{result(old, "SUCCESS")}); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("expired lease accepted: %v", err)
	}
	var replacement model.Task
	for _, agent := range []model.Agent{a, b} {
		tasks, err := restarted.Acquire(ctx, agent.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 1 {
			replacement = tasks[0]
		}
	}
	if replacement.ID != old.ID || replacement.LeaseToken == old.LeaseToken {
		t.Fatalf("task was not re-leased with a fencing token: %+v", replacement)
	}
	if err = restarted.Ingest(ctx, replacement.AgentID, []model.Result{result(replacement, "SUCCESS")}); err != nil {
		t.Fatal(err)
	}
}

func TestEndpointTargetEditInvalidatesOldChecks(t *testing.T) {
	for _, field := range []string{"host", "port"} {
		t.Run(field, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			a := registerAgent(t, s, "west", 2)
			e := model.Endpoint{ID: model.ID(), Host: "example.com", Port: 443, Enabled: true, PolicyID: "default"}
			if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
				t.Fatal(err)
			}
			acquire := func() model.Task {
				t.Helper()
				if err := s.Schedule(ctx); err != nil {
					t.Fatal(err)
				}
				tasks, err := s.Acquire(ctx, a.ID, 2)
				if err != nil || len(tasks) != 1 {
					t.Fatalf("expected one scheduled check: %+v, %v", tasks, err)
				}
				return tasks[0]
			}
			first := acquire()
			if err := s.Ingest(ctx, a.ID, []model.Result{result(first, "SUCCESS")}); err != nil {
				t.Fatal(err)
			}
			if err := s.RefreshEndpoint(ctx, e.ID); err != nil {
				t.Fatal(err)
			}

			// Display-only edits must preserve fresh evidence and the next check.
			e.Name = "Renamed endpoint"
			if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
				t.Fatal(err)
			}
			got, err := s.Endpoint(ctx, e.ID)
			if err != nil || got.State != "UP" {
				t.Fatalf("rename discarded current state: %+v, %v", got, err)
			}
			if _, err := s.Pool.Exec(ctx, "UPDATE endpoints SET next_due = now() WHERE id = $1", e.ID); err != nil {
				t.Fatal(err)
			}
			inFlight := acquire()
			if field == "host" {
				e.Host = "example.net"
			} else {
				e.Port = 8443
			}
			if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
				t.Fatal(err)
			}
			got, err = s.Endpoint(ctx, e.ID)
			if err != nil || got.State != "UNKNOWN" {
				t.Fatalf("new target inherited old state: %+v, %v", got, err)
			}
			observations, err := s.Observations(ctx, e.ID)
			if err != nil || len(observations) != 0 {
				t.Fatalf("new target inherited old observations: %+v, %v", observations, err)
			}
			if err := s.Ingest(ctx, a.ID, []model.Result{result(inFlight, "SUCCESS")}); !errors.Is(err, ErrStaleLease) {
				t.Fatalf("old target's in-flight result accepted: %v", err)
			}
			replacement := acquire()
			if replacement.ID == inFlight.ID || replacement.Host != e.Host || replacement.Port != e.Port {
				t.Fatalf("replacement uses the old target: %+v", replacement)
			}
			if err := s.Ingest(ctx, a.ID, []model.Result{result(replacement, "SUCCESS")}); err != nil {
				t.Fatal(err)
			}
			if err := s.RefreshEndpoint(ctx, e.ID); err != nil {
				t.Fatal(err)
			}
			got, err = s.Endpoint(ctx, e.ID)
			if err != nil || got.State != "UP" {
				t.Fatalf("replacement check did not restore state: %+v, %v", got, err)
			}
			history, err := s.History(ctx, e.ID, 10, 0)
			if err != nil || len(history) != 3 || history[1]["state"] != "UNKNOWN" {
				t.Fatalf("target change missing from retained history: %+v, %v", history, err)
			}
		})
	}
}

func TestTargetEditAndConcurrentIngestion(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a := registerAgent(t, s, "west", 1)
	e := model.Endpoint{ID: model.ID(), Host: "example.net", Port: 443, Enabled: true, PolicyID: "default"}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if err := s.Schedule(ctx); err != nil {
			t.Fatal(err)
		}
		tasks, err := s.Acquire(ctx, a.ID, 1)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("expected one check: %+v, %v", tasks, err)
		}
		completed := make(chan error, 1)
		go func() {
			completed <- s.Ingest(ctx, a.ID, []model.Result{result(tasks[0], "SUCCESS")})
		}()
		e.Port++
		if err = s.PutEndpoints(ctx, []model.Endpoint{e}); err != nil {
			t.Fatal(err)
		}
		if err = <-completed; err != nil && !errors.Is(err, ErrStaleLease) {
			t.Fatal(err)
		}
		if err = s.RefreshEndpoint(ctx, e.ID); err != nil {
			t.Fatal(err)
		}
		got, err := s.Endpoint(ctx, e.ID)
		if err != nil || got.State != "UNKNOWN" {
			t.Fatalf("concurrent old result changed the new target: %+v, %v", got, err)
		}
	}
}

func TestTargetEditRollsBackOnDuplicateAddress(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := registerAgent(t, s, "west", 1)
	e := model.Endpoint{ID: "first", Host: "example.com", Port: 443, Enabled: true, PolicyID: "default"}
	other := model.Endpoint{ID: "second", Host: "example.net", Port: 443, Enabled: true, PolicyID: "default"}
	if err := s.PutEndpoints(ctx, []model.Endpoint{e, other}); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.Acquire(ctx, a.ID, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected one check: %+v, %v", tasks, err)
	}
	e.Port = 8443
	other.Host, other.Port = e.Host, e.Port
	if err = s.PutEndpoints(ctx, []model.Endpoint{e, other}); err == nil {
		t.Fatal("duplicate target address accepted")
	}
	got, err := s.Endpoint(ctx, e.ID)
	if err != nil || got.Port != 443 {
		t.Fatalf("failed update changed the target: %+v, %v", got, err)
	}
	if err = s.Ingest(ctx, a.ID, []model.Result{result(tasks[0], "SUCCESS")}); err != nil {
		t.Fatalf("rolled-back edit expired an existing lease: %v", err)
	}
}

func TestAgentHealthUsesControllerTimeout(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := registerAgent(t, s, "west", 1)
	if _, err := s.Pool.Exec(ctx, "UPDATE agents SET last_seen = now() - interval '60 seconds' WHERE id = $1", a.ID); err != nil {
		t.Fatal(err)
	}
	for _, timeout := range []int{30, 120} {
		s.Config.AgentDeadSeconds = timeout
		agents, _, err := s.Agents(ctx, 10, 0)
		if err != nil || len(agents) != 1 || agents[0].Online != (timeout == 120) {
			t.Fatalf("incorrect health for timeout %d: %+v, %v", timeout, agents, err)
		}
	}
	if err := s.SetAgentEnabled(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	agents, _, err := s.Agents(ctx, 10, 0)
	if err != nil || len(agents) != 1 || agents[0].Online {
		t.Fatalf("disabled agent reported online: %+v, %v", agents, err)
	}
}
