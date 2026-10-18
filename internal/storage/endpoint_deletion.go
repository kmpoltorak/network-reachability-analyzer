package storage

import "context"

// Keep the evidence and timeline: removing inventory is not network recovery.
// The same statement repairs orphans left by older controller versions.
const retireDeletedEndpointIncidents = `
	WITH removed AS (
		SELECT i.id FROM incidents i
		WHERE i.status != 'RESOLVED' AND i.fingerprint LIKE 'endpoint/%'
		AND ($1::text[] IS NULL OR substring(i.fingerprint FROM 10) = ANY($1))
		AND NOT EXISTS (SELECT 1 FROM endpoints e WHERE e.id = substring(i.fingerprint FROM 10))
		ORDER BY i.id LIMIT $2 FOR UPDATE OF i
	), resolved AS (
		UPDATE incidents i SET status = 'RESOLVED', resolved_at = now(),
		updated_at = now(), manual_resolution = true
		FROM removed r WHERE i.id = r.id RETURNING i.id
	)
	INSERT INTO incident_events(incident_id, kind, note, actor)
	SELECT id, 'resolve', 'resolved due to endpoint deletion', 'inventory' FROM resolved
`

func (s *Store) DeleteEndpoints(ctx context.Context, ids []string) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Lock the entire batch in the same order as ingestion and scheduling,
	// before cascading into assignments or locking incidents.
	var locked int
	if err = tx.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT id FROM endpoints WHERE id = ANY($1) ORDER BY id FOR UPDATE
		) AS locked_targets`, ids).Scan(&locked); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, "DELETE FROM endpoints WHERE id = ANY($1)", ids)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, retireDeletedEndpointIncidents, ids, len(ids)); err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
