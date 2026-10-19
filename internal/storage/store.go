package storage

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/config"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"golang.org/x/crypto/bcrypt"
)

//go:embed schema/*.sql
var schema embed.FS

type Store struct {
	Pool    *pgxpool.Pool
	Config  config.Config
	queries *queryMetrics
}

func Open(ctx context.Context, c config.Config) (*Store, error) {
	pc, err := pgxpool.ParseConfig(c.DatabaseURL)
	if err != nil {
		return nil, errors.New("invalid database URL")
	}
	pc.MaxConns = 20
	pc.ConnConfig.ConnectTimeout = 5 * time.Second
	pc.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	pc.ConnConfig.RuntimeParams["lock_timeout"] = "3000"
	queries := &queryMetrics{stats: QueryStats{Buckets: []QueryBucket{
		{UpperSeconds: .001}, {UpperSeconds: .005}, {UpperSeconds: .01},
		{UpperSeconds: .05}, {UpperSeconds: .1}, {UpperSeconds: .5},
		{UpperSeconds: 1}, {UpperSeconds: 5}, {UpperSeconds: 10},
	}}}
	pc.ConnConfig.Tracer = queries
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	s := &Store{Pool: pool, Config: c, queries: queries}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("database unavailable")
	}
	if err = s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() {
	s.Pool.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(72419201)"); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations(
			version text PRIMARY KEY,
			applied_at timestamptz NOT NULL DEFAULT now()
		)`)
	if err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version='001')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		sql, _ := schema.ReadFile("schema/001.sql")
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("migration: %w", err)
		}
		if _, err = tx.Exec(ctx, "INSERT INTO schema_migrations(version) VALUES('001')"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func JSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func Hash(v string) string {
	hash := sha256.Sum256([]byte(v))
	return hex.EncodeToString(hash[:])
}

func Secret() string {
	return model.ID() + model.ID()
}

func (s *Store) Bootstrap(ctx context.Context) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(s.Config.AdminPassword), 12)
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
		INSERT INTO operators(id, username, password_hash, role)
		VALUES ($1, $2, $3, 'admin') ON CONFLICT(username) DO NOTHING`,
		model.ID(), s.Config.AdminUser, string(hash))
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO policies(id,config) VALUES('default',$1) ON CONFLICT(id) DO NOTHING", JSON(model.DefaultPolicy())); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) Count(ctx context.Context, name string, n int64) {
	// Telemetry is best effort; a metric write must not interrupt monitoring.
	_, _ = s.Pool.Exec(ctx, `
		INSERT INTO system_stats(name, value) VALUES ($1, $2)
		ON CONFLICT(name) DO UPDATE SET value = system_stats.value + excluded.value`, name, n)
}

type Entity struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}

var tables = map[string]bool{"groups": true, "policies": true, "alert_rules": true, "destinations": true, "maintenance": true}

func (s *Store) Entities(ctx context.Context, table string, limit, offset int) ([]Entity, int, error) {
	if !tables[table] {
		return nil, 0, errors.New("invalid entity")
	}
	var count int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, "SELECT id,config FROM "+table+" ORDER BY id LIMIT $1 OFFSET $2", limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entity{}
	for rows.Next() {
		var e Entity
		if err = rows.Scan(&e.ID, &e.Config); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, count, rows.Err()
}

func (s *Store) PutEntity(ctx context.Context, table, id string, cfg any) error {
	if !tables[table] {
		return errors.New("invalid entity")
	}
	_, err := s.Pool.Exec(ctx, "INSERT INTO "+table+"(id,config) VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET config=excluded.config", id, JSON(cfg))
	return err
}

func (s *Store) DeleteEntity(ctx context.Context, table, id string) error {
	return s.DeleteEntities(ctx, table, []string{id})
}

var ErrProtectedEntity = errors.New("default policy cannot be deleted")

func (s *Store) DeleteEntities(ctx context.Context, table string, ids []string) error {
	if !tables[table] {
		return errors.New("invalid entity")
	}
	if table == "policies" && slices.Contains(ids, "default") {
		return ErrProtectedEntity
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock the whole selection before deletion. A missing row or a foreign-key
	// restriction must roll back the batch, including any cascading records.
	var count int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT id FROM `+table+` WHERE id = ANY($1) ORDER BY id FOR UPDATE
	) AS selected_entities`, ids).Scan(&count); err != nil {
		return err
	}
	if count != len(ids) {
		return pgx.ErrNoRows
	}
	if _, err = tx.Exec(ctx, "DELETE FROM "+table+" WHERE id = ANY($1)", ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) Policy(ctx context.Context, id string) (model.Policy, error) {
	var p model.Policy
	err := s.Pool.QueryRow(ctx, "SELECT config FROM policies WHERE id=$1", id).Scan(&p)
	return p, err
}

func (s *Store) PutEndpoints(ctx context.Context, es []model.Endpoint) error {
	es = append([]model.Endpoint(nil), es...)
	for i := range es {
		if es[i].PolicyID == "" {
			es[i].PolicyID = "default"
		}
		if es[i].ID == "" {
			es[i].ID = model.ID()
		}
		if err := es[i].Validate(); err != nil {
			return err
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].ID < es[j].ID })
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	inserted := make([]bool, len(es))
	for i, e := range es {
		tag, err := tx.Exec(ctx, `
			INSERT INTO endpoints(id, host, port, group_id, policy_id, config, enabled)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7)
			ON CONFLICT(id) DO NOTHING`,
			e.ID, e.Host, e.Port, e.GroupID, e.PolicyID, JSON(e), e.Enabled)
		if err != nil {
			return err
		}
		inserted[i] = tag.RowsAffected() == 1
	}
	// Acquire the entire batch before updating assignments. Scheduling and
	// ingestion also lock targets in ID order before touching their tasks.
	ids := make([]string, 0, len(es))
	for _, e := range es {
		ids = append(ids, e.ID)
	}
	var locked int
	if err = tx.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT id FROM endpoints WHERE id = ANY($1) ORDER BY id FOR UPDATE
		) AS locked_targets`, ids).Scan(&locked); err != nil {
		return err
	}
	for i, e := range es {
		if inserted[i] {
			continue
		}
		var host string
		var port int
		if err = tx.QueryRow(ctx, "SELECT host, port FROM endpoints WHERE id = $1", e.ID).Scan(&host, &port); err != nil {
			return err
		}
		changed := host != e.Host || port != e.Port
		if changed {
			// Ingestion holds a shared target lock, so no old result can arrive
			// between this cleanup and committing the new host/port.
			_, err = tx.Exec(ctx, `
				UPDATE assignments SET state = 'expired', agent_id = NULL,
				lease_token = NULL, lease_until = NULL
				WHERE endpoint_id = $1 AND state IN ('queued', 'leased')`, e.ID)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "DELETE FROM latest_results WHERE endpoint_id = $1", e.ID); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO transitions(endpoint_id, previous, state, reason)
				SELECT endpoint_id, state, 'UNKNOWN', 'target changed; waiting for fresh observations'
				FROM endpoint_state WHERE endpoint_id = $1 AND state != 'UNKNOWN'`, e.ID)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "DELETE FROM endpoint_state WHERE endpoint_id = $1", e.ID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			UPDATE endpoints SET host = $2, port = $3, group_id = NULLIF($4, ''),
			policy_id = $5, config = $6, enabled = $7,
			next_due = CASE WHEN $8 THEN now() ELSE next_due END WHERE id = $1`,
			e.ID, e.Host, e.Port, e.GroupID, e.PolicyID, JSON(e), e.Enabled, changed)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) Endpoint(ctx context.Context, id string) (model.Endpoint, error) {
	var e model.Endpoint
	err := s.Pool.QueryRow(ctx, `
		SELECT e.config, COALESCE(s.state, 'UNKNOWN'),
		       COALESCE(s.reason, 'no observations'), COALESCE(s.updated_at, e.next_due)
		FROM endpoints e LEFT JOIN endpoint_state s ON s.endpoint_id = e.id
		WHERE e.id = $1`, id).Scan(&e, &e.State, &e.Reason, &e.UpdatedAt)
	return e, err
}

func (s *Store) Endpoints(ctx context.Context, search, state, group, sort string, desc bool, limit, offset int) ([]model.Endpoint, int, error) {
	where := `
		WHERE ($1 = '' OR e.host ILIKE '%' || $1 || '%' OR e.config->>'name' ILIKE '%' || $1 || '%')
		AND ($2 = '' OR COALESCE(s.state, 'UNKNOWN') = $2)
		AND ($3 = '' OR e.group_id = $3)`
	var total int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM endpoints e LEFT JOIN endpoint_state s ON s.endpoint_id=e.id`+where, search, state, group).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	order := map[string]string{"host": "e.host", "name": "e.config->>'name'", "state": "COALESCE(s.state,'UNKNOWN')", "port": "e.port"}[sort]
	if order == "" {
		order = "e.host"
	}
	if desc {
		order += " DESC"
	}
	query := `
		SELECT e.config, COALESCE(s.state, 'UNKNOWN'),
		       COALESCE(s.reason, 'no observations'), COALESCE(s.updated_at, e.next_due)
		FROM endpoints e LEFT JOIN endpoint_state s ON s.endpoint_id = e.id` + where +
		` ORDER BY ` + order + `, e.id LIMIT $4 OFFSET $5`
	rows, err := s.Pool.Query(ctx, query, search, state, group, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []model.Endpoint{}
	for rows.Next() {
		var e model.Endpoint
		if err = rows.Scan(&e, &e.State, &e.Reason, &e.UpdatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) Observations(ctx context.Context, id string) ([]model.Observation, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT r.result, a.config->>'region', a.config->>'network',
		       a.enabled AND a.last_seen > now() - make_interval(secs => $2), r.received_at
		FROM latest_results r JOIN agents a ON a.id = r.agent_id
		WHERE r.endpoint_id = $1 ORDER BY r.scheduled_at DESC LIMIT 512`, id, s.Config.AgentDeadSeconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Observation{}
	for rows.Next() {
		var o model.Observation
		if err = rows.Scan(&o.Result, &o.Region, &o.Network, &o.AgentHealthy, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) History(ctx context.Context, id string, limit, offset int) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, previous, state, reason, at FROM transitions
		WHERE endpoint_id = $1 ORDER BY at DESC LIMIT $2 OFFSET $3`, id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var prev, state, reason string
		var at time.Time
		if err = rows.Scan(&id, &prev, &state, &reason, &at); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "previous": prev, "state": state, "reason": reason, "at": at})
	}
	return out, rows.Err()
}
