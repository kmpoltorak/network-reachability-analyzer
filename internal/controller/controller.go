package controller

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
)

type Controller struct {
	Store *storage.Store
	Log   *slog.Logger
}

func (c *Controller) periodic(ctx context.Context, name string, interval time.Duration, run func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		started := time.Now()
		operation, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := run(operation)
		cancel()
		if err != nil && ctx.Err() == nil {
			c.Log.Error("background operation failed", "operation", name, "error", err)
		}
		c.Store.Count(ctx, name+"_duration_us", time.Since(started).Microseconds())
		c.Store.Count(ctx, name+"_runs", 1)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Controller) worker(ctx context.Context, name string, run func(context.Context) (bool, error)) {
	for ctx.Err() == nil {
		worked, err := run(ctx)
		if err != nil && ctx.Err() == nil {
			c.Log.Error("background worker failed", "worker", name, "error", err)
		}
		if worked && err == nil {
			continue
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Every worker has a fixed concurrency. PostgreSQL leases coordinate replicas;
// process restarts do not lose queued analyses, notifications or checks.
func (c *Controller) Run(ctx context.Context) {
	var workers sync.WaitGroup
	start := func(run func()) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			run()
		}()
	}
	jobs := []struct {
		name     string
		interval time.Duration
		run      func(context.Context) error
	}{
		{"scheduler", time.Second, c.Store.Schedule},
		{"aggregation", time.Second, c.Store.RefreshStates},
		{"agent_correlation", 15 * time.Second, c.Store.CorrelateAgents},
		{"shared_correlation", 15 * time.Second, c.Store.CorrelateShared},
		{"alert_evaluation", 5 * time.Second, c.Store.EvaluateAlerts},
		{"analysis_evaluation", 5 * time.Second, c.Store.AutoAnalyze},
		{"retention", time.Hour, c.Store.Cleanup},
	}
	for _, job := range jobs {
		start(func() { c.periodic(ctx, job.name, job.interval, job.run) })
	}
	for range 4 {
		start(func() { c.worker(ctx, "notification", c.Store.DeliverOne) })
	}
	if c.Store.Config.LLM.Enabled {
		for range c.Store.Config.LLM.Concurrency {
			start(func() { c.worker(ctx, "analysis", c.Store.AnalyzeOne) })
		}
	}
	workers.Wait()
}
