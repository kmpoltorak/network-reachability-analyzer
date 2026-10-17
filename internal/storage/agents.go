package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func (s *Store) Provision(ctx context.Context, agent model.Agent) (string, error) {
	if err := agent.Validate(); err != nil {
		return "", err
	}
	token := Secret()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO provision_tokens(token_hash, expires_at, config)
		VALUES ($1, now() + interval '1 hour', $2)`, Hash(token), JSON(agent))
	return token, err
}

func (s *Store) Register(ctx context.Context, token string) (model.Agent, string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return model.Agent{}, "", err
	}
	defer tx.Rollback(ctx)

	// DELETE RETURNING makes provisioning single-use even with concurrent requests.
	var agent model.Agent
	err = tx.QueryRow(ctx, `
		DELETE FROM provision_tokens
		WHERE token_hash = $1 AND expires_at > now()
		RETURNING config`, Hash(token)).Scan(&agent)
	if err != nil {
		return agent, "", errors.New("invalid or expired provisioning token")
	}
	agent.ID = model.ID()
	agent.Enabled = true
	token = Secret()
	_, err = tx.Exec(ctx, "INSERT INTO agents(id, config) VALUES ($1, $2)", agent.ID, JSON(agent))
	if err != nil {
		return agent, "", err
	}
	_, err = tx.Exec(ctx, "INSERT INTO agent_credentials(token_hash, agent_id) VALUES ($1, $2)", Hash(token), agent.ID)
	if err != nil {
		return agent, "", err
	}
	return agent, token, tx.Commit(ctx)
}

func (s *Store) AuthenticateAgent(ctx context.Context, token string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		SELECT a.id FROM agents a
		JOIN agent_credentials c ON c.agent_id = a.id
		WHERE c.token_hash = $1 AND a.enabled`, Hash(token)).Scan(&id)
	return id, err
}

func (s *Store) Heartbeat(ctx context.Context, id, lastError string) error {
	if len(lastError) > 256 {
		return errors.New("agent error exceeds 256 bytes")
	}
	tag, err := s.Pool.Exec(ctx, `
		UPDATE agents SET last_seen = now(), last_error = $2
		WHERE id = $1 AND enabled`, id, lastError)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func (s *Store) Agents(ctx context.Context, limit, offset int) ([]model.Agent, int, error) {
	var total int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM agents").Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT a.config, a.last_seen, a.enabled, a.last_error,
		       a.enabled AND a.last_seen > now() - make_interval(secs => $3),
		       (SELECT count(*) FROM assignments t WHERE t.agent_id = a.id
		        AND t.state IN ('queued', 'leased'))
		FROM agents a ORDER BY a.id LIMIT $1 OFFSET $2`, limit, offset, s.Config.AgentDeadSeconds)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	agents := []model.Agent{}
	for rows.Next() {
		var a model.Agent
		if err := rows.Scan(&a, &a.LastSeen, &a.Enabled, &a.LastError, &a.Online, &a.Workload); err != nil {
			return nil, 0, err
		}
		agents = append(agents, a)
	}
	return agents, total, rows.Err()
}

func (s *Store) SetAgentEnabled(ctx context.Context, id string, enabled bool) error {
	tag, err := s.Pool.Exec(ctx, "UPDATE agents SET enabled = $2 WHERE id = $1", id, enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func (s *Store) RotateAgent(ctx context.Context, id string) (string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var locked string
	if err = tx.QueryRow(ctx, "SELECT id FROM agents WHERE id = $1 FOR UPDATE", id).Scan(&locked); err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM agent_credentials WHERE agent_id = $1", id); err != nil {
		return "", err
	}
	token := Secret()
	_, err = tx.Exec(ctx, "INSERT INTO agent_credentials(token_hash, agent_id) VALUES ($1, $2)", Hash(token), id)
	if err != nil {
		return "", err
	}
	return token, tx.Commit(ctx)
}

func (s *Store) AgentTasks(ctx context.Context, id string, limit int) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, endpoint_id, state, scheduled_at, lease_until, attempts
		FROM assignments WHERE agent_id = $1 ORDER BY scheduled_at DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var taskID, endpointID, state string
		var scheduled time.Time
		var lease *time.Time
		var attempts int
		if err := rows.Scan(&taskID, &endpointID, &state, &scheduled, &lease, &attempts); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"id": taskID, "endpoint_id": endpointID, "state": state,
			"scheduled_at": scheduled, "lease_until": lease, "attempts": attempts,
		})
	}
	return items, rows.Err()
}
