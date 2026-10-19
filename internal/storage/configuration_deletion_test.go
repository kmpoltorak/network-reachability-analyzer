package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestConfigurationDeletionLocksSelectionBeforeCheckingCompleteness(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"a", "b"} {
		if err := s.PutEntity(ctx, "groups", id, map[string]string{"name": id}); err != nil {
			t.Fatal(err)
		}
	}
	blocker, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err = blocker.Exec(ctx, "SELECT id FROM groups WHERE id='a' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.DeleteEntities(ctx, "groups", []string{"b", "a"}) }()
	for {
		var blocked bool
		if err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE $1::integer=ANY(pg_blocking_pids(pid)))`, int(blocker.Conn().PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The batch has not locked B ahead of A. Once B disappears it must reject
	// the selection, rather than commit deletion of the remaining A alone.
	if err = s.DeleteEntity(ctx, "groups", "b"); err != nil {
		t.Fatal(err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("concurrent deletion bypassed completeness check: %v", err)
	}
	_, total, err := s.Entities(ctx, "groups", 10, 0)
	if err != nil || total != 1 {
		t.Fatalf("incomplete selection deleted the remaining group: %d, %v", total, err)
	}
}
