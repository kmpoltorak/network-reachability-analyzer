package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/agent"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
)

func run() error {
	path := flag.String("config", "", "agent YAML configuration")
	flag.Parse()
	cfg := agent.Config{
		Controller: "https://localhost:8080", StateFile: "agent-state.json",
		Concurrency: 32, BatchSize: 32, PollSeconds: 2,
	}
	if err := config.ReadYAML(*path, &cfg); err != nil {
		return err
	}
	if v := os.Getenv("NRA_CONTROLLER"); v != "" {
		cfg.Controller = v
	}
	if v := os.Getenv("NRA_AGENT_STATE_FILE"); v != "" {
		cfg.StateFile = v
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	client, err := agent.New(cfg, log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = client.Register(ctx, os.Getenv("NRA_PROVISION_TOKEN")); err != nil {
		return err
	}
	return client.Run(ctx)
}

func main() {
	if err := run(); err != nil {
		slog.Error("agent stopped", "error", err)
		os.Exit(1)
	}
}
