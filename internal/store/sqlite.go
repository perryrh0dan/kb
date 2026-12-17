package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	sqlite_vec "github.com/asg017/sqlite-vec-go-bindings/cgo"
	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
	"github.com/user/kb/internal/adapters"
)

//go:embed migrations/001_init.sql
var initSQL string

func init() {
	sqlite_vec.Auto()
	sql.Register("kb-sqlite", &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error { return conn.RegisterFunc("kb_rank", rank4, true) }})
}

type sqliteStore struct {
	db        *sql.DB
	fts5      bool
	shortlist bool
	hasBits   bool
}

// NewSQLite opens (or creates) the SQLite database at dbPath and runs migrations.
func NewSQLite(dbPath string) (Store, error) {
	return Open(dbPath, 3072, "")
}

func Open(dbPath string, dims int, model string) (Store, error) {
	return OpenWithOptions(dbPath, dims, model, false)
}
func OpenWithOptions(dbPath string, dims int, model string, shortlist bool) (Store, error) {
	if dims == 0 {
		dims = 3072
	}
	if dims < 1 || dims > 8192 {
		return nil, fmt.Errorf("invalid dimensions %d", dims)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("kb-sqlite", dbPath+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=10000&_recursive_triggers=on")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	db.SetMaxOpenConns(8)
	s := &sqliteStore{db: db, shortlist: shortlist}
	if err := s.migrate(dims, model); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	return s, nil
}

func (s *sqliteStore) Close() error { return s.db.Close() }

func (s *sqliteStore) GetDocument(ctx context.Context, id string) (*adapters.Document, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, title, source_type, content_hash, metadata, ingested_at FROM documents WHERE id = ?`, id)
	var doc adapters.Document
	var metaJSON string
	var ingestedAt string
	err := row.Scan(&doc.ID, &doc.Title, &doc.SourceType, &doc.ContentHash, &metaJSON, &ingestedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc.IngestedAt, _ = time.Parse(time.RFC3339, ingestedAt)
	json.Unmarshal([]byte(metaJSON), &doc.Metadata)
	return &doc, nil
}

func (s *sqliteStore) UpsertDocument(ctx context.Context, doc adapters.Document) error {
	return upsertDocument(ctx, s.db, doc)
}

type sqlExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func upsertDocument(ctx context.Context, db sqlExecer, doc adapters.Document) error {
	meta, _ := json.Marshal(doc.Metadata)
	_, err := db.ExecContext(ctx,
		`INSERT INTO documents (id, title, source_type, content_hash, metadata, ingested_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   title=excluded.title, source_type=excluded.source_type,
		   content_hash=excluded.content_hash, metadata=excluded.metadata,
		   ingested_at=excluded.ingested_at`,
		doc.ID, doc.Title, doc.SourceType, doc.ContentHash,
		string(meta), doc.IngestedAt.UTC().Format(time.RFC3339))
	return err
}

func (s *sqliteStore) DeleteDocument(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM chunk_vectors
		WHERE chunk_id IN (SELECT id FROM chunks WHERE document_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) GetAllDocumentIDs(ctx context.Context, idPrefix string) ([]string, error) {
	// Escape LIKE special characters in the prefix so literal % and _ in paths
	// are treated as literal characters, not wildcards.
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(idPrefix)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM documents WHERE id LIKE ? ESCAPE '\'`,
		escaped+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *sqliteStore) ListDocuments(ctx context.Context, idPrefix string) ([]adapters.DocumentMeta, error) {
	return s.DocumentPage(ctx, idPrefix, -1, 0)
}
func (s *sqliteStore) DocumentPage(ctx context.Context, idPrefix string, limit, offset int) ([]adapters.DocumentMeta, error) {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(idPrefix)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, source_type, metadata, ingested_at
		   FROM documents
		  WHERE id LIKE ? ESCAPE '\'
		  ORDER BY id LIMIT ? OFFSET ?`,
		escaped+"%", limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []adapters.DocumentMeta
	for rows.Next() {
		var doc adapters.DocumentMeta
		var metaJSON, ingestedAt string
		if err := rows.Scan(&doc.ID, &doc.Title, &doc.SourceType, &metaJSON, &ingestedAt); err != nil {
			return nil, err
		}
		doc.IngestedAt, _ = time.Parse(time.RFC3339, ingestedAt)
		json.Unmarshal([]byte(metaJSON), &doc.Metadata) //nolint:errcheck
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}

func (s *sqliteStore) GetOrphanedDocuments(ctx context.Context) ([]adapters.DocumentMeta, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.id, d.title, d.source_type, d.metadata, d.ingested_at
		   FROM documents d
		   LEFT JOIN chunks c ON c.document_id = d.id
		  WHERE c.id IS NULL
		  ORDER BY d.source_type, d.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []adapters.DocumentMeta
	for rows.Next() {
		var doc adapters.DocumentMeta
		var metaJSON, ingestedAt string
		if err := rows.Scan(&doc.ID, &doc.Title, &doc.SourceType, &metaJSON, &ingestedAt); err != nil {
			return nil, err
		}
		doc.IngestedAt, _ = time.Parse(time.RFC3339, ingestedAt)
		json.Unmarshal([]byte(metaJSON), &doc.Metadata) //nolint:errcheck
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}

func (s *sqliteStore) SaveChunks(ctx context.Context, chunks []Chunk) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveChunks(ctx, tx, chunks); err != nil {
		return err
	}
	return tx.Commit()
}

func saveChunks(ctx context.Context, tx *sql.Tx, chunks []Chunk) error {
	stmt, err := tx.PrepareContext(ctx,
		`INSERT OR REPLACE INTO chunks (id, document_id, content, chunk_index,section,page,input_hash,overlap) VALUES (?, ?, ?, ?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	vectorStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO chunk_vectors(chunk_id, source_type, embedding)
		SELECT ?, source_type, ? FROM documents WHERE id = ?`)
	if err != nil {
		return err
	}
	defer vectorStmt.Close()
	var hasBits bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='chunk_bits')`).Scan(&hasBits); err != nil {
		return err
	}
	for _, ch := range chunks {
		if ch.ID == "" {
			ch.ID = uuid.New().String()
		}
		embBytes, err := sqlite_vec.SerializeFloat32(ch.Embedding)
		if err != nil {
			return fmt.Errorf("serialize embedding: %w", err)
		}
		if _, err := stmt.ExecContext(ctx, ch.ID, ch.DocumentID, ch.Content, ch.ChunkIndex, ch.Section, ch.Page, ch.InputHash, ch.Overlap); err != nil {
			return err
		}
		// vec0 text primary keys do not support INSERT OR REPLACE.
		if _, err := tx.ExecContext(ctx, `DELETE FROM chunk_vectors WHERE chunk_id = ?`, ch.ID); err != nil {
			return err
		}
		if _, err := vectorStmt.ExecContext(ctx, ch.ID, embBytes, ch.DocumentID); err != nil {
			return err
		}
		if hasBits {
			if _, err := tx.ExecContext(ctx, `INSERT INTO chunk_bits(chunk_id,source_type,bits) SELECT ?,source_type,vec_quantize_binary(?) FROM documents WHERE id=?`, ch.ID, embBytes, ch.DocumentID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *sqliteStore) ReplaceDocument(ctx context.Context, doc adapters.Document, chunks []Chunk) error {
	for _, ch := range chunks {
		if ch.DocumentID != doc.ID {
			return fmt.Errorf("chunk belongs to a different document")
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteChunks(ctx, tx, doc.ID); err != nil {
		return err
	}
	if err := upsertDocument(ctx, tx, doc); err != nil {
		return err
	}
	if err := saveChunks(ctx, tx, chunks); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteChunks(ctx context.Context, tx *sql.Tx, documentID string) error {
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM chunk_vectors
		WHERE chunk_id IN (SELECT id FROM chunks WHERE document_id = ?)`, documentID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM chunks WHERE document_id = ?`, documentID)
	return err
}

func (s *sqliteStore) Search(ctx context.Context, embedding []float32, limit int, minScore float64, sourceFilter string) ([]SearchResult, error) {
	embBytes, err := sqlite_vec.SerializeFloat32(embedding)
	if err != nil {
		return nil, fmt.Errorf("serialize embedding: %w", err)
	}

	query := `
			SELECT chunk_id, distance
			FROM chunk_vectors
			WHERE embedding MATCH ?
			  AND k = ?`

	args := []interface{}{embBytes, limit}
	if s.shortlist {
		query = `SELECT chunk_id FROM chunk_bits WHERE bits MATCH vec_quantize_binary(?) AND k=?`
		args[1] = min(4096, max(256, limit*8))
	}
	if sourceFilter != "" {
		query += " AND source_type = ?"
		args = append(args, sourceFilter)
	}
	if strings.Contains(sourceFilter, "://") {
		// A scoped search scores only documents in the requested literal ID range.
		query = `WITH matches AS MATERIALIZED (SELECT v.chunk_id,vec_distance_cosine(v.embedding,?) distance
		FROM chunks c CROSS JOIN chunk_vectors v ON v.chunk_id=c.id
		WHERE c.document_id>=? AND c.document_id<? ORDER BY distance LIMIT ?)`
		args = []any{embBytes, sourceFilter, sourceFilter + "\xff", limit}
	} else if s.shortlist {
		query = `WITH shortlist AS MATERIALIZED (` + query + `),matches AS MATERIALIZED (
		SELECT v.chunk_id,vec_distance_cosine(v.embedding,?) distance FROM shortlist l CROSS JOIN chunk_vectors v ON v.chunk_id=l.chunk_id)`
		args = append(args, embBytes)
	} else {
		query = `WITH matches AS (` + query + `)`
	}
	query += `
		SELECT c.id, c.document_id, c.content, c.chunk_index,c.section,c.page,
		       (1 - matches.distance) AS score,
		       d.title, d.source_type, d.content_hash, d.metadata, d.ingested_at
		FROM matches
		JOIN chunks c ON c.id = matches.chunk_id
		JOIN documents d ON c.document_id = d.id
		WHERE (1 - matches.distance) >= ?
		ORDER BY matches.distance ASC LIMIT ?`
	args = append(args, minScore, limit)
	return s.results(ctx, query, args...)
}

func (s *sqliteStore) results(ctx context.Context, query string, args ...any) ([]SearchResult, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search query: %w", err)
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		var metaJSON, ingestedAt string
		err := rows.Scan(
			&r.Chunk.ID, &r.Chunk.DocumentID, &r.Chunk.Content, &r.Chunk.ChunkIndex, &r.Chunk.Section, &r.Chunk.Page,
			&r.Score,
			&r.Document.Title, &r.Document.SourceType, &r.Document.ContentHash,
			&metaJSON, &ingestedAt,
		)
		if err != nil {
			return nil, err
		}
		r.Document.ID = r.Chunk.DocumentID
		r.Document.IngestedAt, _ = time.Parse(time.RFC3339, ingestedAt)
		json.Unmarshal([]byte(metaJSON), &r.Document.Metadata)
		results = append(results, r)
	}
	return results, rows.Err()
}

// GetChunks returns chunks for the given document ID.
// Note: Embedding field is not populated to avoid loading large vectors.
func (s *sqliteStore) GetChunks(ctx context.Context, documentID string) ([]Chunk, error) {
	return s.Neighbors(ctx, documentID, 0, 1<<31-1)
}
func (s *sqliteStore) Neighbors(ctx context.Context, documentID string, start, end int) ([]Chunk, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, document_id, content, chunk_index,section,page,overlap,input_hash FROM chunks WHERE document_id = ? AND chunk_index BETWEEN ? AND ? ORDER BY chunk_index`, documentID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chunks []Chunk
	for rows.Next() {
		var ch Chunk
		if err := rows.Scan(&ch.ID, &ch.DocumentID, &ch.Content, &ch.ChunkIndex, &ch.Section, &ch.Page, &ch.Overlap, &ch.InputHash); err != nil {
			return nil, err
		}
		chunks = append(chunks, ch)
	}
	return chunks, rows.Err()
}

func (s *sqliteStore) Stats(ctx context.Context) (map[string]interface{}, error) {
	stats := map[string]interface{}{}
	stats["fts5"] = s.fts5
	stats["binary_candidates"] = s.shortlist
	row := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`)
	var docCount int
	if err := row.Scan(&docCount); err != nil {
		return nil, err
	}
	stats["document_count"] = docCount

	row = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chunks`)
	var chunkCount int
	if err := row.Scan(&chunkCount); err != nil {
		return nil, err
	}
	stats["chunk_count"] = chunkCount

	rows, err := s.db.QueryContext(ctx,
		`SELECT source_type, COUNT(*), MAX(ingested_at) FROM documents GROUP BY source_type`)
	if err != nil {
		slog.Default().Warn("stats by_source query failed", "error", err)
	} else {
		defer rows.Close()
		type srcStat struct {
			Count      int    `json:"count"`
			LastIngest string `json:"last_ingested"`
		}
		bySource := map[string]srcStat{}
		for rows.Next() {
			var st, last string
			var cnt int
			if err := rows.Scan(&st, &cnt, &last); err != nil {
				slog.Default().Warn("stats by_source scan failed", "error", err)
				continue
			}
			bySource[st] = srcStat{Count: cnt, LastIngest: last}
		}
		stats["by_source"] = bySource
	}
	return stats, nil
}

// ContentHash computes SHA256 of s as a hex string.
func ContentHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", h)
}
