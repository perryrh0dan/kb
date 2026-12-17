package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/user/kb/internal/adapters"
)

func TestLegacyModelAndKeywordRank(t *testing.T) {
	path := t.TempDir() + "/old.db"
	ctx := context.Background()
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"a", "b"} {
		doc := adapters.Document{DocumentMeta: adapters.DocumentMeta{ID: id, SourceType: "file"}}
		err = s.ReplaceDocument(ctx, doc, []Chunk{{ID: id, DocumentID: id, Embedding: make([]float32, 3072), Content: []string{"common", "common rare"}[i]}})
		if err != nil {
			t.Fatal(err)
		}
	}
	hits, err := s.Keyword(ctx, "common rare", 1, "")
	if err != nil || len(hits) != 1 || hits[0].Document.ID != "b" {
		t.Error("wrong top match", hits, err)
	}
	s.Close()
	if db, err := Open(path, 3072, "different"); err == nil {
		db.Close()
		t.Error("assumed legacy model")
	}
}

func TestBinaryCandidates(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/test.db"
	db, err := Open(path, 64, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	v := make([]float32, 64)
	for i := range v {
		v[i] = 1
	}
	doc := adapters.Document{DocumentMeta: adapters.DocumentMeta{ID: "a", SourceType: "file"}}
	put := func() {
		if err := db.ReplaceDocument(ctx, doc, []Chunk{{ID: "x", DocumentID: "a", Content: "example", Embedding: v}}); err != nil {
			t.Fatal(err)
		}
	}
	put()
	db.Close()
	db, err = OpenWithOptions(path, 64, "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for range 2 {
		hits, err := db.Search(ctx, v, 1, .99, "file")
		if err != nil || len(hits) != 1 || hits[0].Score < .99 {
			t.Fatal(hits, err)
		}
		put()
	}
	if hits, err := db.Search(ctx, v, 1, 0, "confluence"); err != nil || len(hits) > 0 {
		t.Fatal(hits, err)
	}
	if err := db.DeleteDocument(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestLegacySearchMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(initSQL + `insert into documents values('file:///1','Handbook','file','hash','{}','2026-01-01');insert into chunks values('c','file:///1','ERR_AUTH_401 Köln',0)`); err != nil {
		t.Fatal(err)
	}
	legacy.Close()
	if unconfirmed, err := Open(path, 3072, "fixture"); err == nil {
		unconfirmed.Close()
		t.Fatal("missing legacy confirmation")
	}
	t.Setenv("KB_LEGACY_MODEL", "fixture")
	st, err := Open(path, 3072, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	db := st.(*sqliteStore).db
	var count int
	if err := db.QueryRow(`select count(*) from chunk_fts where chunk_fts match 'koln'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := st.ReplaceDocument(ctx, adapters.Document{DocumentMeta: adapters.DocumentMeta{ID: "file:///1", SourceType: "file"}}, []Chunk{{ID: "c2", DocumentID: "file:///1", Content: "other", Embedding: []float32{1}}}); err == nil {
		t.Fatal("expected dimension error")
	}
	if err := db.QueryRow(`select count(*) from chunk_fts where chunk_fts match 'koln'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := st.DeleteDocument(ctx, "file:///1"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`select count(*) from chunk_fts`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	st.Close()
}
