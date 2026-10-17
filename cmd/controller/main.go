package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/api"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/controller"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/storage"
	"github.com/kmpoltorak/network-reachability-analyzer/web"
)

var version = "development"

func run() error {
	path := flag.String("config", "", "controller YAML configuration")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	store, err := storage.Open(startup, cfg)
	if err != nil {
		cancel()
		return err
	}
	defer store.Close()
	if err = store.LoadSettings(startup); err != nil {
		cancel()
		return err
	}
	cfg = store.Config
	err = store.Bootstrap(startup)
	cancel()
	if err != nil {
		return err
	}
	apiServer := &api.Server{Store: store, Log: log, Version: version}
	server := &http.Server{
		Addr: cfg.Listen, Handler: apiServer.Handler(web.Handler()),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384,
	}
	backgroundDone := make(chan struct{})
	go func() {
		defer close(backgroundDone)
		(&controller.Controller{Store: store, Log: log}).Run(ctx)
	}()
	serverErrors := make(chan error, 1)
	go func() {
		log.Info("controller listening", "address", cfg.Listen, "version", version)
		if cfg.TLSCert != "" {
			serverErrors <- server.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			serverErrors <- server.ListenAndServe()
		}
	}()
	select {
	case <-ctx.Done():
	case err = <-serverErrors:
		stop()
	}
	shutdown, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	shutdownErr := server.Shutdown(shutdown)
	<-backgroundDone
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return shutdownErr
}

func main() {
	if err := run(); err != nil {
		slog.Error("controller stopped", "error", err)
		os.Exit(1)
	}
}
