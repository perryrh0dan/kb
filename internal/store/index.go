package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"unicode"
)

//go:embed migrations/002_search.sql
var searchSQL string

func (s *sqliteStore) migrate(dims int, model string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 2 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	if err := tx.QueryRow(`select sqlite_compileoption_used('ENABLE_FTS5')`).Scan(&s.fts5); err != nil {
		return err
	}
	if version < 2 {
		var legacy bool
		if err := tx.QueryRow(`select exists(select 1 from sqlite_master where name='chunk_vectors')`).Scan(&legacy); err != nil {
			return err
		}
		if legacy && dims != 3072 {
			return fmt.Errorf("legacy index uses 3072 dimensions; select a new db.path to reindex")
		}
		if _, err := tx.Exec(strings.Replace(initSQL, "FLOAT[3072]", fmt.Sprintf("FLOAT[%d]", dims), 1)); err != nil {
			return err
		}
		if _, err := tx.Exec(searchSQL); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO index_config VALUES('',?)`, dims); err != nil {
			return err
		}
	}
	var stored string
	var size int
	if err := tx.QueryRow(`SELECT model,dimensions FROM index_config`).Scan(&stored, &size); err != nil {
		return err
	}
	if size != dims || (stored != "" && model != "" && stored != model) {
		return fmt.Errorf("index uses %q (%d dimensions); restore settings or reindex with a new db.path", stored, size)
	}
	if stored == "" && model != "" {
		var populated bool
		if err := tx.QueryRow(`select exists(select 1 from chunks)`).Scan(&populated); err != nil {
			return err
		}
		if populated && os.Getenv("KB_LEGACY_MODEL") != model {
			return fmt.Errorf("legacy vectors have no recorded model: confirm KB_LEGACY_MODEL=%s only if correct, or reindex into a new db.path", model)
		}
		if _, err := tx.Exec(`update index_config set model=?`, model); err != nil {
			return err
		}
	}
	var ddl string
	err = tx.QueryRow(`select sql from sqlite_master where name='chunk_fts'`).Scan(&ddl)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if strings.Contains(ddl, "fts5") && !s.fts5 {
		return fmt.Errorf("this index requires go build -tags sqlite_fts5")
	}
	if ddl == "" || s.fts5 && !strings.Contains(ddl, "fts5") {
		engine := "fts4(title,section,content,tokenize=unicode61)"
		if s.fts5 {
			engine = "fts5(title,section,content,tokenize='unicode61 remove_diacritics 2')"
		}
		_, err = tx.Exec(`DROP TABLE IF EXISTS chunk_fts;
   CREATE VIRTUAL TABLE chunk_fts USING ` + engine + `;
   INSERT INTO chunk_fts(rowid,title,section,content) SELECT c.rowid,d.title,c.section,c.content FROM chunks c JOIN documents d ON d.id=c.document_id;
   CREATE TRIGGER IF NOT EXISTS chunk_add AFTER INSERT ON chunks BEGIN
    INSERT INTO chunk_fts(rowid,title,section,content) SELECT new.rowid,title,new.section,new.content FROM documents WHERE id=new.document_id;
   END;
   CREATE TRIGGER IF NOT EXISTS chunk_del AFTER DELETE ON chunks BEGIN DELETE FROM chunk_fts WHERE rowid=old.rowid; END;`)
		if err != nil {
			return err
		}
	}
	if err := tx.QueryRow(`select exists(select 1 from sqlite_master where name='chunk_bits')`).Scan(&s.hasBits); err != nil {
		return err
	}
	if s.shortlist && !s.hasBits {
		if dims%8 != 0 {
			return fmt.Errorf("binary candidates require dimensions divisible by 8")
		}
		if _, err := tx.Exec(fmt.Sprintf(`CREATE VIRTUAL TABLE chunk_bits USING vec0(chunk_id TEXT PRIMARY KEY,source_type TEXT PARTITION KEY,bits BIT[%d]);
		INSERT INTO chunk_bits(chunk_id,source_type,bits) SELECT chunk_id,source_type,vec_quantize_binary(embedding) FROM chunk_vectors;
		CREATE TRIGGER bits_del AFTER DELETE ON chunks BEGIN DELETE FROM chunk_bits WHERE chunk_id=old.id; END;`, dims)); err != nil {
			return err
		}
		s.hasBits = true
	}
	return tx.Commit()
}

func (s *sqliteStore) Keyword(ctx context.Context, q string, k int, source string) ([]SearchResult, error) {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(words) == 0 {
		return nil, nil
	}
	words = words[:min(32, len(words))]
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	order := "kb_rank(matchinfo(chunk_fts,'pcx')) DESC,c.rowid"
	if s.fts5 {
		order = "bm25(chunk_fts,6,3,1),c.rowid"
	}
	filter := "(?='' OR d.source_type=?)"
	upper := source
	if strings.Contains(source, "://") {
		filter = "d.id>=? AND d.id<?"
		upper = source + "\xff"
	}
	return s.results(ctx, `SELECT c.id,c.document_id,c.content,c.chunk_index,c.section,c.page,0,d.title,d.source_type,d.content_hash,d.metadata,d.ingested_at
 FROM chunk_fts JOIN chunks c ON c.rowid=chunk_fts.rowid JOIN documents d ON d.id=c.document_id
 WHERE chunk_fts MATCH ? AND `+filter+` ORDER BY `+order+` LIMIT ?`, strings.Join(words, " OR "), source, upper, k)
}

// FTS4 compatibility for builds without sqlite_fts5. matchinfo pcx stores
// (local hits, total hits, matching documents) for each phrase/column.
func rank4(info []byte) float64 {
	if len(info) < 8 {
		return 0
	}
	cols := int(binary.NativeEndian.Uint32(info[4:]))
	weights := [3]float64{6, 3, 1}
	if cols != len(weights) {
		return 0
	}
	var score float64
	for i := 8; i+12 <= len(info); i += 12 {
		hits := binary.NativeEndian.Uint32(info[i:])
		docs := binary.NativeEndian.Uint32(info[i+8:])
		score += weights[((i-8)/12)%cols] * math.Log1p(float64(hits)) / (1 + float64(docs))
	}
	return score
}

func (s *sqliteStore) Reusable(ctx context.Context, id string) (map[string][]float32, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.input_hash,v.embedding FROM chunks c CROSS JOIN chunk_vectors v ON v.chunk_id=c.id WHERE c.document_id=? AND c.input_hash<>''`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]float32{}
	for rows.Next() {
		var key string
		var b []byte
		if err := rows.Scan(&key, &b); err != nil {
			return nil, err
		}
		v := make([]float32, len(b)/4)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
		}
		out[key] = v
	}
	return out, rows.Err()
}

func (s *sqliteStore) Check(ctx context.Context) error {
	var status string
	if err := s.db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&status); err != nil {
		return err
	}
	if status != "ok" {
		return fmt.Errorf("sqlite: %s", status)
	}
	var chunks, fts, vec, missing int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM chunks),(SELECT count(*) FROM chunk_fts),(SELECT count(*) FROM chunk_vectors),(SELECT count(*) FROM documents d WHERE NOT EXISTS (SELECT 1 FROM chunks WHERE document_id=d.id))`).Scan(&chunks, &fts, &vec, &missing); err != nil {
		return err
	}
	if chunks != fts || chunks != vec || missing != 0 {
		return fmt.Errorf("inconsistent index: chunks=%d lexical=%d vectors=%d orphans=%d", chunks, fts, vec, missing)
	}
	if s.hasBits {
		var n int
		if err := s.db.QueryRowContext(ctx, "select count(*) from chunk_bits").Scan(&n); err != nil {
			return err
		}
		if n != chunks {
			return fmt.Errorf("binary vectors=%d chunks=%d", n, chunks)
		}
	}
	return nil
}
