package store

import (
	"context"
	"database/sql"
	"errors"
)

// Scan pins one connection for a disk-backed temporary set. The main DB stays
// unlocked during network calls; committed document hashes are restart checkpoints.
type Scan struct{ conn *sql.Conn }

func (s *sqliteStore) BeginScan(ctx context.Context, prefix string) (*Scan, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err = conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.remaining; CREATE TEMP TABLE remaining(id TEXT PRIMARY KEY,hash TEXT,revision TEXT) WITHOUT ROWID;`); err == nil {
		_, err = conn.ExecContext(ctx, `INSERT INTO remaining SELECT id,content_hash,coalesce(json_extract(metadata,'$._index'),'') FROM documents WHERE id>=? AND id<?`, prefix, prefix+"\xff")
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &Scan{conn}, nil
}
func (s *Scan) Close() {
	s.conn.ExecContext(context.Background(), `DROP TABLE IF EXISTS temp.remaining`)
	s.conn.Close()
}
func (s *Scan) Seen(ctx context.Context, id, hash, revision string) (bool, error) {
	var same bool
	err := s.conn.QueryRowContext(ctx, `DELETE FROM remaining WHERE id=? RETURNING hash=? AND revision=?`, id, hash, revision).Scan(&same)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return same, err
}
func (s *Scan) Missing(ctx context.Context, visit func(string) error) error {
	rows, err := s.conn.QueryContext(ctx, `SELECT id FROM remaining`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if err := visit(id); err != nil {
			return err
		}
	}
	return rows.Err()
}
