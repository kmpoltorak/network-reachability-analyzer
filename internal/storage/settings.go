package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
)

// LoadSettings runs once, before workers start. Runtime settings are immutable
// to keep all background loops consistent and avoid configuration data races.
func (s *Store) LoadSettings(ctx context.Context) error {
	cfg := s.Config
	err := s.Pool.QueryRow(ctx, "SELECT config FROM controller_settings WHERE id").Scan(&cfg)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err = config.FromEnvironment(cfg)
	if err != nil {
		return err
	}
	s.Config = cfg
	return nil
}

func (s *Store) SaveSettings(ctx context.Context, cfg config.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO controller_settings(id, config) VALUES (true, $1)
		ON CONFLICT(id) DO UPDATE SET config = excluded.config`, JSON(cfg))
	return err
}
