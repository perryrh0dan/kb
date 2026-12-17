package search

import (
	"context"
	"testing"

	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/store"
)

type fixture struct{ calls int }

func (f *fixture) Embed(ctx context.Context, s []string) ([][]float32, error) {
	f.calls++
	return [][]float32{{1, 0}}, nil
}
func (f *fixture) Dimensions() int   { return 2 }
func (f *fixture) ModelName() string { return "fixture" }
func TestScopeBeforeRanking(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir()+"/index", 2, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, id := range []string{"file:///docs2/a", "file:///docs/a"} {
		doc := adapters.Document{DocumentMeta: adapters.DocumentMeta{ID: id, SourceType: "file"}}
		if err := db.ReplaceDocument(ctx, doc, []store.Chunk{{ID: id, DocumentID: id, Content: "Köln", Embedding: [][]float32{{1, 0}, {.8, .2}}[i]}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"keyword", "vector", "hybrid"} {
		r, err := New(db, &fixture{}).Query(ctx, "Köln", Options{Source: "file:///docs/", Mode: mode, Limit: 1})
		if err != nil || len(r.Hits) != 1 || r.Hits[0].Document.ID != "file:///docs/a" {
			t.Fatal(mode, r, err)
		}
	}
}

func TestHybridOffline(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir()+"/test.db", 2, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, id := range []string{"a", "b"} {
		doc := adapters.Document{DocumentMeta: adapters.DocumentMeta{ID: id, Title: id, SourceType: "file"}}
		if err := db.ReplaceDocument(ctx, doc, []store.Chunk{{ID: id, DocumentID: id, Content: []string{"generic", "ERR_LOGIN_502 Köln"}[i], Embedding: [][]float32{{1, 0}, {0, 1}}[i]}}); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{}
	s := New(db, f)
	for range 2 {
		r, err := s.Query(ctx, "ERR_LOGIN_502", Options{})
		if err != nil || len(r.Hits) != 2 || r.Hits[0].Document.ID != "b" {
			t.Fatal(r, err)
		}
	}
	if f.calls != 1 {
		t.Fatal(f.calls)
	}
	r, err := New(db, nil).Query(ctx, "Köln", Options{})
	if err != nil || !r.Degraded || len(r.Hits) != 1 {
		t.Fatal(r, err)
	}
	r, err = s.Query(ctx, "ERR_LOGIN_502", Options{MinScore: 0.8})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Document.ID != "a" {
		t.Fatal(r, err)
	}
}
