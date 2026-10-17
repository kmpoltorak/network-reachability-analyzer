package storage

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

type QueryBucket struct {
	UpperSeconds float64
	Count        uint64
}

type QueryStats struct {
	Count, Errors   uint64
	DurationSeconds float64
	Buckets         []QueryBucket
}

type queryMetrics struct {
	mu    sync.Mutex
	stats QueryStats
}

type queryStartedKey struct{}

func (m *queryMetrics) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	// Never retain SQL text, parameters, credentials or per-query labels.
	return context.WithValue(ctx, queryStartedKey{}, time.Now())
}

func (m *queryMetrics) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	duration := time.Since(ctx.Value(queryStartedKey{}).(time.Time)).Seconds()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stats.Count++
	m.stats.DurationSeconds += duration
	if data.Err != nil {
		m.stats.Errors++
	}
	for i := range m.stats.Buckets {
		if duration <= m.stats.Buckets[i].UpperSeconds {
			m.stats.Buckets[i].Count++
		}
	}
}

func (s *Store) QueryMetrics() QueryStats {
	s.queries.mu.Lock()
	defer s.queries.mu.Unlock()
	stats := s.queries.stats
	stats.Buckets = append([]QueryBucket(nil), stats.Buckets...)
	return stats
}
