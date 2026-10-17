package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

type Operator struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
}

var ErrCredentials = errors.New("invalid credentials")
var ErrRateLimited = errors.New("too many login attempts; retry after 15 minutes")

func (s *Store) Login(ctx context.Context, username, password, remote string) (string, Operator, error) {
	var count int
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO login_attempts(key, count, since) VALUES ($1, 1, now())
		ON CONFLICT(key) DO UPDATE SET
		count = CASE WHEN login_attempts.since < now() - interval '15 minutes' THEN 1 ELSE login_attempts.count + 1 END,
		since = CASE WHEN login_attempts.since < now() - interval '15 minutes' THEN now() ELSE login_attempts.since END
		RETURNING count`, Hash(remote)).Scan(&count)
	if err != nil {
		return "", Operator{}, err
	}
	if count > 20 {
		return "", Operator{}, ErrRateLimited
	}
	var operator Operator
	var passwordHash string
	err = s.Pool.QueryRow(ctx, `
		SELECT id, username, role, disabled, password_hash
		FROM operators WHERE username = $1`, username).
		Scan(&operator.ID, &operator.Username, &operator.Role, &operator.Disabled, &passwordHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", Operator{}, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// A valid bcrypt hash keeps unknown-user attempts on the same expensive path.
		passwordHash = "$2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6Ttx39uVqKOhROG1unJoA59U8KgHy"
	}
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil || operator.ID == "" || operator.Disabled {
		return "", Operator{}, ErrCredentials
	}
	token := Secret()
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO sessions(token_hash, operator_id, expires_at)
		VALUES ($1, $2, now() + interval '8 hours')`, Hash(token), operator.ID)
	return token, operator, err
}

func (s *Store) Session(ctx context.Context, token string) (Operator, error) {
	var o Operator
	err := s.Pool.QueryRow(ctx, `
		SELECT o.id, o.username, o.role, o.disabled FROM sessions s
		JOIN operators o ON o.id = s.operator_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT o.disabled`, Hash(token)).
		Scan(&o.ID, &o.Username, &o.Role, &o.Disabled)
	return o, err
}

func (s *Store) Logout(ctx context.Context, token string) error {
	_, err := s.Pool.Exec(ctx, "DELETE FROM sessions WHERE token_hash = $1", Hash(token))
	return err
}

func (s *Store) Operators(ctx context.Context) ([]Operator, error) {
	rows, err := s.Pool.Query(ctx, "SELECT id, username, role, disabled FROM operators ORDER BY username LIMIT 1000")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	operators := []Operator{}
	for rows.Next() {
		var o Operator
		if err = rows.Scan(&o.ID, &o.Username, &o.Role, &o.Disabled); err != nil {
			return nil, err
		}
		operators = append(operators, o)
	}
	return operators, rows.Err()
}

func (s *Store) PutOperator(ctx context.Context, o Operator, password string) error {
	if len(o.Username) < 1 || len(o.Username) > 100 || o.Role != "admin" && o.Role != "operator" && o.Role != "viewer" {
		return errors.New("username and valid role required")
	}
	if len(password) < 12 || len(password) > 72 {
		return errors.New("password must contain 12..72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO operators(id, username, role, password_hash, disabled) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT(id) DO UPDATE SET username = excluded.username, role = excluded.role,
		password_hash = excluded.password_hash, disabled = excluded.disabled`, o.ID, o.Username, o.Role, string(hash), o.Disabled)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, "DELETE FROM sessions WHERE operator_id = $1", o.ID)
	return err
}

func (s *Store) Cleanup(ctx context.Context) error {
	queries := []struct {
		sql string
		age int
	}{
		{"DELETE FROM sessions WHERE expires_at < now() - make_interval(secs => $1)", 0},
		{"DELETE FROM provision_tokens WHERE expires_at < now() - make_interval(secs => $1)", 0},
		{"DELETE FROM login_attempts WHERE since < now() - make_interval(secs => $1)", 900},
		{"DELETE FROM raw_results WHERE received_at < now() - make_interval(secs => $1)", s.Config.RawRetentionHours * 3600},
		{"DELETE FROM assignments WHERE state IN ('done', 'expired') AND scheduled_at < now() - make_interval(secs => $1)", 86400},
		{"DELETE FROM transitions WHERE at < now() - make_interval(secs => $1)", s.Config.HistoryDays * 86400},
		{"DELETE FROM incidents WHERE status = 'RESOLVED' AND resolved_at < now() - make_interval(secs => $1)", s.Config.HistoryDays * 86400},
		{"DELETE FROM deliveries WHERE status IN ('sent', 'failed', 'suppressed') AND created_at < now() - make_interval(secs => $1)", s.Config.HistoryDays * 86400},
		{"DELETE FROM metric_samples WHERE bucket < now() - make_interval(secs => $1)", 7 * 86400},
	}
	for _, q := range queries {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := s.Pool.Exec(c, q.sql, q.age)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}
