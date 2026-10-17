package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestDatabaseQueryMetricsIncludeLatencyAndFailures(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	before := s.QueryMetrics()
	if _, err := s.Pool.Exec(ctx, "SELECT pg_sleep(0.025)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, "SELECT 1 / 0"); err == nil {
		t.Fatal("expected a database error")
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := s.Pool.Exec(deadline, "SELECT pg_sleep(1)"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected query cancellation: %v", err)
	}
	after := s.QueryMetrics()
	if after.Count != before.Count+3 || after.Errors != before.Errors+2 || after.DurationSeconds-before.DurationSeconds < .02 {
		t.Fatalf("actual query timing/errors not recorded: before=%+v, after=%+v", before, after)
	}
	for i, bucket := range after.Buckets {
		if bucket.Count > after.Count || i > 0 && bucket.Count < after.Buckets[i-1].Count {
			t.Fatalf("inconsistent cumulative latency histogram: %+v", after)
		}
	}
	// Scrapes run concurrently with queries and must return an independent copy.
	after.Buckets[0].Count = after.Count + 100
	if s.QueryMetrics().Buckets[0].Count > after.Count {
		t.Fatal("snapshot mutation corrupted live metrics")
	}
	var queries sync.WaitGroup
	for range 8 {
		queries.Go(func() {
			if _, err := s.Pool.Exec(ctx, "SELECT 1"); err != nil {
				t.Error(err)
			}
			_ = s.QueryMetrics()
		})
	}
	queries.Wait()
	if got := s.QueryMetrics(); got.Count < after.Count+8 {
		t.Fatalf("concurrent queries lost metrics: %+v", got)
	}
}
