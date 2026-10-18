package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestSchedulerWaitsForTargetsWithoutReversingIngestionLocks(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a := registerAgent(t, s, "west", 4)
	endpoints := []model.Endpoint{
		{ID: "a", Host: "newer.example.net", Port: 443, Enabled: true},
		{ID: "b", Host: "older.example.net", Port: 443, Enabled: true},
		{ID: "c", Host: "retry.example.net", Port: 443, Enabled: true},
	}
	if err := s.PutEndpoints(ctx, endpoints); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		UPDATE endpoints SET next_due = now() - CASE id
		WHEN 'b' THEN interval '2 minutes' ELSE interval '1 minute' END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO assignments(id, endpoint_id, scheduled_at, slot, agent_id, state,
		lease_token, lease_until, deadline, timeout_ms)
		VALUES ('retry', 'c', now() - interval '2 minutes', 0, $1, 'leased',
		'expired-test-lease', now() - interval '1 second', now() + interval '5 minutes', 100)`, a.ID); err != nil {
		t.Fatal(err)
	}
	// Aggregation also locks target rows. Ingestion locks all its targets in ID
	// order before touching assignments; scheduling must respect the same order.
	ingestion, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ingestion.Rollback(context.Background())
	if _, err = ingestion.Exec(ctx, "SELECT id FROM endpoints WHERE id = 'a' FOR SHARE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Schedule(ctx) }()
	var completed bool
	var scheduleErr error
	for ctx.Err() == nil {
		select {
		case scheduleErr = <-done:
			completed = true
		default:
		}
		var blocked bool
		if err = s.Pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE $1::integer = ANY(pg_blocking_pids(pid)))`, int(ingestion.Conn().PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if completed || blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Reverse due-time order must not reverse row locks, and expired-lease
	// cleanup must not lock this assignment before the target-lock phase finishes.
	if _, err = ingestion.Exec(ctx, "SELECT id FROM endpoints WHERE id IN ('b', 'c') ORDER BY id FOR SHARE"); err != nil {
		t.Fatal(err)
	}
	if _, err = ingestion.Exec(ctx, "SELECT id FROM assignments WHERE id = 'retry' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	if err = ingestion.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if !completed {
		scheduleErr = <-done
	}
	if scheduleErr != nil {
		t.Fatal(scheduleErr)
	}
	tasks, err := s.Acquire(ctx, a.ID, 4)
	if err != nil || len(tasks) != 3 {
		t.Fatalf("one scheduling pass must make both due targets and the retry available: %+v, %v", tasks, err)
	}
}

func TestSchedulerPreservesDuePriorityAfterOrderedLocking(t *testing.T) {
	s := testStore(t)
	s.Config.MaxPending = 1
	s.Config.BatchSize = 2
	ctx := context.Background()
	a := registerAgent(t, s, "west", 2)
	if err := s.PutEndpoints(ctx, []model.Endpoint{
		{ID: "a", Host: "newer.example.net", Port: 443, Enabled: true},
		{ID: "b", Host: "older.example.net", Port: 443, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		UPDATE endpoints SET next_due = now() - CASE id
		WHEN 'b' THEN interval '2 minutes' ELSE interval '1 minute' END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.Acquire(ctx, a.ID, 2)
	if err != nil || len(tasks) != 1 || tasks[0].EndpointID != "b" {
		t.Fatalf("oldest due target lost priority: %+v, %v", tasks, err)
	}
}

func TestSchedulerTargetWaitHonorsCallerDeadline(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.PutEndpoints(ctx, []model.Endpoint{{ID: "a", Host: "example.net", Port: 443, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err = lock.Exec(ctx, "SELECT id FROM endpoints WHERE id = 'a' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err = s.Schedule(deadline); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("target lock wait ignored caller deadline: %v", err)
	}
	var assignments int
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM assignments").Scan(&assignments); err != nil || assignments != 0 {
		t.Fatalf("canceled scheduling left partial work: %d, %v", assignments, err)
	}
}

func TestInventoryLocksWholeTargetBatchBeforeAssignments(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	endpoints := []model.Endpoint{
		{ID: "a", Host: "first.example.net", Port: 443, Enabled: true},
		{ID: "b", Host: "second.example.net", Port: 443, Enabled: true},
	}
	if err := s.PutEndpoints(ctx, endpoints); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO assignments(id, endpoint_id, scheduled_at, slot, state, deadline, timeout_ms)
		VALUES ('pending', 'a', now(), 0, 'queued', now() + interval '5 minutes', 100)`); err != nil {
		t.Fatal(err)
	}
	assignment, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer assignment.Rollback(context.Background())
	if _, err = assignment.Exec(ctx, "SELECT id FROM assignments WHERE id = 'pending' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	endpoints[0].Port, endpoints[1].Port = 80, 80
	done := make(chan error, 1)
	go func() { done <- s.PutEndpoints(ctx, endpoints) }()
	// Once inventory waits on an assignment for A, it must already hold B.
	for {
		var blocked bool
		if err = s.Pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE $1::integer = ANY(pg_blocking_pids(pid)))`, int(assignment.Conn().PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err = s.Pool.Exec(ctx, "SELECT id FROM endpoints WHERE id = 'b' FOR UPDATE NOWAIT")
	var lockErr *pgconn.PgError
	if !errors.As(err, &lockErr) || lockErr.Code != "55P03" {
		t.Fatalf("inventory touched assignments before locking its entire target batch: %v", err)
	}
	if err = assignment.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	for _, e := range endpoints {
		stored, err := s.Endpoint(ctx, e.ID)
		if err != nil || stored.Port != 80 {
			t.Fatalf("inventory update did not finish: %+v, %v", stored, err)
		}
	}
}

func TestSchedulerUsesReclaimedPendingCapacityOnNextTick(t *testing.T) {
	s := testStore(t)
	s.Config.MaxPending = 1
	ctx := context.Background()
	a := registerAgent(t, s, "west", 1)
	if err := s.PutEndpoints(ctx, []model.Endpoint{
		{ID: "a", Host: "disabled.example.net", Port: 443},
		{ID: "b", Host: "due.example.net", Port: 443, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO assignments(id, endpoint_id, scheduled_at, slot, state, deadline, timeout_ms)
		VALUES ('expired', 'a', now() - interval '2 minutes', 0, 'queued', now() - interval '1 second', 100)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.Acquire(ctx, a.ID, 1)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("new rounds used cleanup capacity before the next tick: %+v, %v", tasks, err)
	}
	var state string
	if err = s.Pool.QueryRow(ctx, "SELECT state FROM assignments WHERE id = 'expired'").Scan(&state); err != nil || state != "expired" {
		t.Fatalf("cleanup did not expire the old task: %q, %v", state, err)
	}
	if err = s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err = s.Acquire(ctx, a.ID, 1)
	if err != nil || len(tasks) != 1 || tasks[0].EndpointID != "b" {
		t.Fatalf("reclaimed capacity did not schedule the waiting target: %+v, %v", tasks, err)
	}
}
