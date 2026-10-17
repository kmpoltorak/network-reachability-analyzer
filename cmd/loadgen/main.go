// loadgen measures PostgreSQL-backed controller scheduling and ingestion without
// performing TCP checks. Every run owns and removes a separate database schema.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

type Report struct {
	Endpoints                 int     `json:"endpoints"`
	Replicas                  int     `json:"replicas"`
	Results                   int     `json:"results"`
	InventorySeconds          float64 `json:"inventory_seconds"`
	EngineSeconds             float64 `json:"engine_seconds"`
	SyntheticResultsPerSecond float64 `json:"synthetic_results_per_second"`
	ScheduleP95MS             float64 `json:"schedule_p95_ms"`
	IngestP95MS               float64 `json:"ingest_p95_ms"`
	MeanSchedulingDelayMS     float64 `json:"mean_scheduling_delay_ms"`
	AggregationSample         int     `json:"aggregation_sample"`
	AggregationSeconds        float64 `json:"aggregation_seconds"`
	RestartSeconds            float64 `json:"restart_seconds"`
	LeaseRecoverySeconds      float64 `json:"lease_recovery_seconds"`
	HeapBytes                 uint64  `json:"heap_bytes"`
	HeapTotalAllocatedBytes   uint64  `json:"heap_total_allocated_bytes"`
	DatabaseAssignments       int     `json:"database_assignments"`
	DatabaseObservations      int     `json:"database_observations"`
	Environment               string  `json:"environment"`
}

func percentile(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	return values[min(len(values)-1, int(float64(len(values))*.95))]
}

func benchmark(ctx context.Context, count, replicas int) (Report, error) {
	dsn := os.Getenv("NRA_TEST_DATABASE_URL")
	if dsn == "" {
		return Report{}, errors.New("NRA_TEST_DATABASE_URL is required; use a dedicated benchmark database")
	}
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return Report{}, err
	}
	defer admin.Close()
	schema := "benchmark_" + model.ID()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		return Report{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			fmt.Fprintln(os.Stderr, "benchmark schema cleanup failed:", schema, err)
		}
	}()
	u, err := url.Parse(dsn)
	if err != nil {
		return Report{}, err
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	cfg := config.Defaults()
	cfg.DatabaseURL, cfg.AdminPassword, cfg.BatchSize = u.String(), storage.Secret(), 500
	s, err := storage.Open(ctx, cfg)
	if err != nil {
		return Report{}, err
	}
	defer func() { s.Close() }()
	if err = s.Bootstrap(ctx); err != nil {
		return Report{}, err
	}
	policy := model.DefaultPolicy()
	policy.IntervalSeconds, policy.FreshnessSeconds = 86400, 172800
	policy.Replicas, policy.Quorum = replicas, replicas
	if replicas > 1 {
		policy.Mode = "replicated"
	}
	if err = s.PutEntity(ctx, "policies", "synthetic", policy); err != nil {
		return Report{}, err
	}
	agents := []model.Agent{}
	for i := range max(4, replicas) {
		token, err := s.Provision(ctx, model.Agent{
			Name: fmt.Sprintf("Synthetic agent %d", i), Region: fmt.Sprintf("region-%d", i),
			Network: "synthetic", Capacity: 500, Labels: map[string]string{"synthetic": "true"},
			Capabilities: []string{"tcp"},
		})
		if err != nil {
			return Report{}, err
		}
		a, _, err := s.Register(ctx, token)
		if err != nil {
			return Report{}, err
		}
		agents = append(agents, a)
	}
	r := Report{Endpoints: count, Replicas: replicas, Environment: runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH}
	started := time.Now()
	sample := []string{}
	for offset := 0; offset < count; offset += 500 {
		endpoints := []model.Endpoint{}
		for i := offset; i < min(offset+500, count); i++ {
			e := model.Endpoint{
				ID: model.ID(), Host: fmt.Sprintf("synthetic-%d.example.net", i), Port: 443,
				Enabled: true, PolicyID: "synthetic", Labels: map[string]string{"synthetic": "true"},
			}
			endpoints = append(endpoints, e)
			if len(sample) < 1000 {
				sample = append(sample, e.ID)
			}
		}
		if err = s.PutEndpoints(ctx, endpoints); err != nil {
			return r, err
		}
	}
	r.InventorySeconds = time.Since(started).Seconds()
	started = time.Now()
	scheduleTimes, ingestTimes := []float64{}, []float64{}
	var schedulingDelay float64
	restarted, recovered := false, false
	for r.Results < count*replicas {
		if time.Since(started) > 30*time.Minute {
			return r, errors.New("synthetic workload exceeded 30 minutes")
		}
		step := time.Now()
		if err = s.Schedule(ctx); err != nil {
			return r, err
		}
		scheduleTimes = append(scheduleTimes, float64(time.Since(step))/float64(time.Millisecond))
		for _, a := range agents {
			if err = s.Heartbeat(ctx, a.ID, ""); err != nil {
				return r, err
			}
			tasks, err := s.Acquire(ctx, a.ID, 500)
			if err != nil {
				return r, err
			}
			if len(tasks) == 0 {
				continue
			}
			if !recovered {
				step = time.Now()
				_, err = s.Pool.Exec(ctx, "UPDATE assignments SET lease_until = now() - interval '1 second' WHERE id = $1", tasks[0].ID)
				if err != nil {
					return r, err
				}
				if err = s.Schedule(ctx); err != nil {
					return r, err
				}
				tasks = tasks[1:]
				r.LeaseRecoverySeconds = time.Since(step).Seconds()
				recovered = true
			}
			batch := make([]model.Result, 0, len(tasks))
			for _, task := range tasks {
				now := time.Now().UTC()
				schedulingDelay += float64(now.Sub(task.ScheduledAt)) / float64(time.Millisecond)
				batch = append(batch, model.Result{
					TaskID: task.ID, EndpointID: task.EndpointID, AgentID: task.AgentID,
					ScheduledAt: task.ScheduledAt, LeaseToken: task.LeaseToken,
					StartedAt: now, CompletedAt: now.Add(time.Millisecond),
					DurationMS: 1, LatencyMS: .5, Class: "SUCCESS", Diagnostic: "SYNTHETIC",
				})
			}
			if len(batch) > 0 {
				step = time.Now()
				if err = s.Ingest(ctx, a.ID, batch); err != nil {
					return r, err
				}
				ingestTimes = append(ingestTimes, float64(time.Since(step))/float64(time.Millisecond))
				r.Results += len(batch)
			}
		}
		if !restarted && r.Results >= count*replicas/2 {
			step = time.Now()
			s.Close()
			s, err = storage.Open(ctx, cfg)
			if err != nil {
				return r, err
			}
			r.RestartSeconds = time.Since(step).Seconds()
			restarted = true
		}
	}
	r.EngineSeconds = time.Since(started).Seconds()
	r.SyntheticResultsPerSecond = float64(r.Results) / r.EngineSeconds
	r.MeanSchedulingDelayMS = schedulingDelay / float64(r.Results)
	r.ScheduleP95MS, r.IngestP95MS = percentile(scheduleTimes), percentile(ingestTimes)
	started = time.Now()
	for _, id := range sample {
		if err = s.RefreshEndpoint(ctx, id); err != nil {
			return r, err
		}
	}
	if err = s.CorrelateShared(ctx); err != nil {
		return r, err
	}
	r.AggregationSeconds, r.AggregationSample = time.Since(started).Seconds(), len(sample)
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	r.HeapBytes, r.HeapTotalAllocatedBytes = memory.HeapAlloc, memory.TotalAlloc
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM assignments").Scan(&r.DatabaseAssignments); err != nil {
		return r, err
	}
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM latest_results").Scan(&r.DatabaseObservations); err != nil {
		return r, err
	}
	return r, nil
}

func main() {
	count := flag.Int("endpoints", 10000, "synthetic endpoints (1..2000000)")
	replicas := flag.Int("replicas", 1, "replicas (1..16)")
	flag.Parse()
	if *count < 1 || *count > 2000000 || *replicas < 1 || *replicas > 16 {
		fmt.Fprintln(os.Stderr, "invalid workload bounds")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	report, err := benchmark(ctx, *count, *replicas)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err = encoder.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
