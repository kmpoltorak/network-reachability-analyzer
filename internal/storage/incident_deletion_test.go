package storage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/alerts"
)

func TestIncidentDeletionWaitsForConcurrentReopen(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	incident := testIncident(t, s)
	if err := s.IncidentAction(ctx, incident.ID, "resolve", "fixture", "operator"); err != nil {
		t.Fatal(err)
	}
	reopen, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reopen.Rollback(context.Background())
	if _, err = reopen.Exec(ctx, "UPDATE incidents SET status = 'OPEN', resolved_at = NULL WHERE id = $1", incident.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.DeleteIncidents(ctx, []string{incident.ID}) }()
	// Observe the real database lock, then publish the new state. A check
	// outside the locked transaction would still see RESOLVED and delete OPEN.
	for {
		var blocked bool
		if err = s.Pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE $1::integer = ANY(pg_blocking_pids(pid)))`, int(reopen.Conn().PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err = reopen.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, ErrIncidentNotResolved) {
		t.Fatalf("concurrent reopening bypassed the state restriction: %v", err)
	}
	got, err := s.Incident(ctx, incident.ID)
	if err != nil || got.Status != "OPEN" {
		t.Fatalf("active incident lost: %+v, %v", got, err)
	}
}

func TestIncidentDeletionDuringNotificationDoesNotRecreateHistory(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	incident := testIncident(t, s)
	if err := s.IncidentAction(ctx, incident.ID, "resolve", "fixture", "operator"); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}, 1), make(chan struct{})
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
	}))
	defer receiver.Close()
	if err := s.PutEntity(ctx, "destinations", "receiver", alerts.Destination{Name: "Local receiver", Kind: "webhook", URL: receiver.URL}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutEntity(ctx, "alert_rules", "rule", alerts.Rule{Name: "Recovery", Enabled: true, Recovery: true, CooldownSeconds: 1, Destinations: []string{"receiver"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.EvaluateAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.DeliverOne(ctx)
		done <- err
	}()
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Error(err)
		}
		if _, err := s.Incident(ctx, incident.ID); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("incident survived deletion during delivery: %v", err)
		}
		_, total, err := s.Deliveries(ctx, 10, 0)
		if err != nil || total != 0 {
			t.Fatalf("delivery history survived deletion: %d, %v", total, err)
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("notification worker did not reach the receiver")
	}
	if err := s.DeleteIncidents(ctx, []string{incident.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestIncidentDeletionRollsBackOnCascadeFailure(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	incident := testIncident(t, s)
	if err := s.IncidentAction(ctx, incident.ID, "resolve", "fixture", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		CREATE FUNCTION reject_timeline_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'test cascade failure'; END $$;
		CREATE TRIGGER reject_timeline_delete BEFORE DELETE ON incident_events
		FOR EACH ROW EXECUTE FUNCTION reject_timeline_delete()`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteIncidents(ctx, []string{incident.ID}); err == nil {
		t.Fatal("cascade failure was ignored")
	}
	got, err := s.Incident(ctx, incident.ID)
	if err != nil || got.Status != "RESOLVED" {
		t.Fatalf("failed deletion lost the incident: %+v, %v", got, err)
	}
	timeline, err := s.Timeline(ctx, incident.ID, 10, 0)
	if err != nil || len(timeline) != 2 {
		t.Fatalf("failed deletion lost history: %+v, %v", timeline, err)
	}
}
