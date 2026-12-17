// internal/ingest/ingest_test.go
package ingest_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/adapters/confluence"
	"github.com/user/kb/internal/adapters/file"
	"github.com/user/kb/internal/chunker"
	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/embedder"
	"github.com/user/kb/internal/ingest"
	"github.com/user/kb/internal/store"
)

// stubSource emits a fixed list of documents via the two-phase Scan/Load interface.
type stubSource struct {
	docs   []adapters.Document
	prefix string // scope prefix for pruning
}

func (s *stubSource) Scan(ctx context.Context, visit func(adapters.DocumentMeta)) error {
	for _, d := range s.docs {
		visit(d.DocumentMeta)
	}
	return nil
}

func (s *stubSource) Load(ctx context.Context, meta adapters.DocumentMeta) (adapters.Document, error) {
	for _, d := range s.docs {
		if d.ID == meta.ID {
			return d, nil
		}
	}
	return adapters.Document{DocumentMeta: meta}, nil
}

func (s *stubSource) Includes(id string) bool { return strings.HasPrefix(id, s.ScopePrefix()) }

func (s *stubSource) ScopePrefix() string {
	if s.prefix != "" {
		return s.prefix
	}
	return "file:///"
}

// stubEmbedder returns a unit vector or simulates a missing embedding.
type stubEmbedder struct{ dims int }

func (e *stubEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		if e.dims > 0 {
			vecs[i] = make([]float32, e.dims)
			vecs[i][0] = 1
		}
	}
	return vecs, nil
}
func (e *stubEmbedder) Dimensions() int   { return e.dims }
func (e *stubEmbedder) ModelName() string { return "stub" }

func makeDoc(id, content string) adapters.Document {
	return adapters.Document{
		DocumentMeta: adapters.DocumentMeta{
			ID:          id,
			Title:       id,
			ContentHash: store.ContentHash(content),
			SourceType:  "file",
			Metadata:    map[string]string{},
			IngestedAt:  time.Now().UTC(),
		},
		Content: content,
	}
}

func seededStore(t *testing.T, ids ...string) store.Store {
	t.Helper()
	st, err := store.NewSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, id := range ids {
		if err := st.UpsertDocument(context.Background(), makeDoc(id, "original")); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func TestIncompleteScan(t *testing.T) {
	for _, name := range []string{"missing directory", "503", "second page", "invalid JSON", "missing results", "cancel"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case name == "invalid JSON":
					io.WriteString(w, "{")
				case name == "missing results":
					io.WriteString(w, `{}`)
				case name == "second page" && r.URL.Path != "/next":
					io.WriteString(w, `{"results":[],"_links":{"next":"/next"}}`)
				default:
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			defer srv.Close()
			src := confluence.New(config.ConfluenceConfig{BaseURL: srv.URL}, "ENG", "")
			id := "confluence://ENG/2"
			if name == "missing directory" {
				src = file.New(filepath.Join(t.TempDir(), "missing"), true, []string{"md"}, file.Options{})
				id = src.ScopePrefix() + "old.md"
			}
			if name == "cancel" {
				id = "file:///old.md"
				src = &stubSource{docs: []adapters.Document{makeDoc("file:///new.md", "new")}}
			}
			st := seededStore(t, id)
			ing := ingest.New(st, chunker.New(512, 50), &stubEmbedder{3072})
			stats, err := ing.RunWithProgress(ctx, src, "test", false, func(ingest.ProgressEvent) {
				if name == "cancel" {
					cancel()
				}
			})
			if err == nil || stats.Pruned != 0 || (name == "cancel" && !errors.Is(err, context.Canceled)) {
				t.Errorf("stats=%+v err=%v", stats, err)
			}
			if doc, err := st.GetDocument(context.Background(), id); err != nil || doc == nil {
				t.Fatalf("lost %s: %v", id, err)
			}
		})
	}
}

func TestSymlinkDirectoryScanPreservesIndex(t *testing.T) {
	root := filepath.Join(t.TempDir(), "docs")
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	src := file.New(root, true, []string{"md"}, file.Options{})
	id := src.ScopePrefix() + "original.md"
	st := seededStore(t, id)
	ing := ingest.New(st, chunker.New(512, 50), &stubEmbedder{3072})
	ctx := context.Background()
	stats, err := ing.Run(ctx, src, "file", false)
	if err == nil || stats.Pruned != 0 {
		t.Errorf("stats=%+v err=%v", stats, err)
	}
	if doc, err := st.GetDocument(ctx, id); err != nil || doc == nil {
		t.Fatalf("lost %s: %v", id, err)
	}
}

func TestPruneSelection(t *testing.T) {
	ctx := context.Background()
	t.Run("file filters", func(t *testing.T) {
		src := file.New(t.TempDir(), false, []string{".md"}, file.Options{})
		root := src.ScopePrefix()
		st := seededStore(t, root+"gone.MD", root+"keep.pdf", root+"sub/keep.md")
		ing := ingest.New(st, chunker.New(512, 50), &stubEmbedder{3072})
		stats, err := ing.Run(ctx, src, "file", false)
		if err != nil || stats.Pruned != 1 {
			t.Fatalf("stats=%+v err=%v", stats, err)
		}
		if doc, err := st.GetDocument(ctx, root+"gone.MD"); err != nil || doc != nil {
			t.Fatalf("expected removed: %v %v", doc, err)
		}
	})
	t.Run("page ID", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"id":"123","body":{"storage":{"value":"hello"}}}`)
		}))
		defer srv.Close()
		src := confluence.New(config.ConfluenceConfig{BaseURL: srv.URL}, "ENG", "123")
		st := seededStore(t, "confluence://ENG/1234")
		ing := ingest.New(st, chunker.New(512, 50), &stubEmbedder{3072})
		stats, err := ing.Run(ctx, src, "confluence", false)
		if err != nil || stats.Pruned != 0 || stats.Ingested != 1 {
			t.Fatalf("stats=%+v err=%v", stats, err)
		}
		if doc, err := st.GetDocument(ctx, "confluence://ENG/1234"); err != nil || doc == nil {
			t.Fatalf("lost page 1234: %v", err)
		}
	})
}

func TestReplaceRollback(t *testing.T) {
	for _, mode := range []string{"ingest", "repair", "missing embedding"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			id := "file:///doc.md"
			st := seededStore(t, id)
			vector := make([]float32, 3072)
			vector[0] = 1
			if err := st.SaveChunks(ctx, []store.Chunk{{ID: "original", DocumentID: id, Content: "original", Embedding: vector}}); err != nil {
				t.Fatal(err)
			}
			doc := makeDoc(id, "replacement")
			src := &stubSource{docs: []adapters.Document{doc}}
			emb := &stubEmbedder{2}
			if mode == "missing embedding" {
				emb.dims = 0
			}
			ing := ingest.New(st, chunker.New(512, 50), emb)
			var stats ingest.IngestStats
			var err error
			if mode == "repair" {
				stats, err = ing.RepairDocuments(ctx, []adapters.DocumentMeta{doc.DocumentMeta}, src, nil)
			} else {
				stats, err = ing.Run(ctx, src, "file", false)
			}
			if err != nil || stats.Errors != 1 {
				t.Errorf("stats=%+v err=%v", stats, err)
			}
			old, err := st.GetDocument(ctx, id)
			if err != nil || old == nil || old.ContentHash != store.ContentHash("original") {
				t.Errorf("lost original hash: %v %v", old, err)
			}
			chunks, err := st.GetChunks(ctx, id)
			if err != nil || len(chunks) != 1 || chunks[0].Content != "original" {
				t.Errorf("lost original chunk: %v %v", chunks, err)
			}
			hits, err := st.Search(ctx, vector, 5, 0.9, "")
			if err != nil || len(hits) != 1 || hits[0].Chunk.ID != "original" {
				t.Errorf("lost original search result: %v %v", hits, err)
			}
			emb.dims = 3072
			stats, err = ing.Run(ctx, src, "file", false)
			if err != nil || stats.Ingested != 1 {
				t.Errorf("retry: %+v %v", stats, err)
			}
			hits, err = st.Search(ctx, vector, 5, 0.9, "")
			if err != nil || len(hits) != 1 || hits[0].Chunk.Content != "replacement" {
				t.Errorf("replacement search: %v %v", hits, err)
			}
		})
	}
}

func TestIngestNewDocument(t *testing.T) {
	st, _ := store.NewSQLite(t.TempDir() + "/test.db")
	defer st.Close()

	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)

	src := &stubSource{docs: []adapters.Document{makeDoc("file:///a.md", "hello world")}}
	stats, err := ing.Run(context.Background(), src, "file", false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stats.Ingested != 1 {
		t.Errorf("ingested = %d, want 1", stats.Ingested)
	}
}

func TestIngestSkipsUnchanged(t *testing.T) {
	st, _ := store.NewSQLite(t.TempDir() + "/test.db")
	defer st.Close()

	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)
	doc := makeDoc("file:///a.md", "hello world")

	// First ingest
	ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", false)
	// Second ingest — same content
	stats, _ := ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", false)
	if stats.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", stats.Skipped)
	}
}

func TestIngestPrunesDeletedDocuments(t *testing.T) {
	st, _ := store.NewSQLite(t.TempDir() + "/test.db")
	defer st.Close()

	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)

	// Both docs share the same scope prefix — simulates a single directory scan.
	scope := "file:///"

	// Ingest two docs
	ing.Run(context.Background(), &stubSource{
		docs:   []adapters.Document{makeDoc("file:///a.md", "aaa"), makeDoc("file:///b.md", "bbb")},
		prefix: scope,
	}, "file", false)

	// Second ingest — only one doc remains in source
	stats, _ := ing.Run(context.Background(), &stubSource{
		docs:   []adapters.Document{makeDoc("file:///a.md", "aaa")},
		prefix: scope,
	}, "file", false)

	if stats.Pruned != 1 {
		t.Errorf("pruned = %d, want 1", stats.Pruned)
	}
	// b.md should be gone
	doc, _ := st.GetDocument(context.Background(), "file:///b.md")
	if doc != nil {
		t.Errorf("file:///b.md still exists after prune")
	}
}

// TestIngestScopedPruning verifies that pruning is limited to the source's scope.
// Documents outside the scope must NOT be deleted even if unseen.
func TestIngestScopedPruning(t *testing.T) {
	st, err := store.NewSQLite(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)

	// First: ingest a doc from a different scope (security/)
	security := &stubSource{
		docs:   []adapters.Document{makeDoc("file:///docs/security/auth.md", "auth content")},
		prefix: "file:///docs/security/",
	}
	if _, err := ing.Run(context.Background(), security, "file", false); err != nil {
		t.Fatalf("first ingest: %v", err)
	}

	// Second: ingest from a different scope (k8s/) — should NOT prune security doc
	k8s := &stubSource{
		docs:   []adapters.Document{makeDoc("file:///docs/k8s/deploy.md", "deploy content")},
		prefix: "file:///docs/k8s/",
	}
	stats, err := ing.Run(context.Background(), k8s, "file", false)
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}

	if stats.Pruned != 0 {
		t.Errorf("pruned = %d, want 0 (security doc should not be pruned)", stats.Pruned)
	}

	// Security doc must still exist
	doc, _ := st.GetDocument(context.Background(), "file:///docs/security/auth.md")
	if doc == nil {
		t.Errorf("security doc was wrongly pruned by k8s ingest")
	}
}

func TestIngestForceReindex(t *testing.T) {
	st, err := store.NewSQLite(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()
	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)
	doc := makeDoc("file:///a.md", "hello world")

	// First ingest
	ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", false)
	// Second ingest with same content but force=true
	stats, err := ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stats.Ingested != 1 {
		t.Errorf("force=true: ingested = %d, want 1", stats.Ingested)
	}
	if stats.Skipped != 0 {
		t.Errorf("force=true: skipped = %d, want 0", stats.Skipped)
	}
}

func TestEmptyUpdateRemovesStaleContent(t *testing.T) {
	ctx := context.Background()
	st := seededStore(t)
	ing := ingest.New(st, chunker.New(512, 50), &stubEmbedder{3072})
	for _, text := range []string{"old", " "} {
		stats, err := ing.Run(ctx, &stubSource{docs: []adapters.Document{makeDoc("file:///x.md", text)}}, "file", false)
		if err != nil || stats.Errors != 0 {
			t.Fatal(err, stats)
		}
	}
	if cs, err := st.GetChunks(ctx, "file:///x.md"); err != nil || len(cs) != 0 {
		t.Fatal("stale chunks", err)
	}
}

func TestIngestZeroChunkFallback(t *testing.T) {
	st, err := store.NewSQLite(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()
	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)
	// Empty content — chunker returns nil chunks, document should be skipped (not an error)
	doc := makeDoc("file:///empty.md", "")
	stats, err := ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stats.Errors != 0 {
		t.Errorf("errors = %d, want 0", stats.Errors)
	}
	if stats.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", stats.Skipped)
	}
	if stats.Ingested != 0 {
		t.Errorf("ingested = %d, want 0", stats.Ingested)
	}
}

// trackingSource wraps stubSource and counts Load() calls.
type trackingSource struct {
	*stubSource
	loadCalls int
}

func (ts *trackingSource) Load(ctx context.Context, meta adapters.DocumentMeta) (adapters.Document, error) {
	ts.loadCalls++
	return ts.stubSource.Load(ctx, meta)
}

func (ts *trackingSource) ScopePrefix() string {
	return ts.stubSource.ScopePrefix()
}

func TestIngestLoadNotCalledOnSkip(t *testing.T) {
	st, err := store.NewSQLite(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	c := chunker.New(512, 50)
	emb := &stubEmbedder{dims: 3072}
	ing := ingest.New(st, c, emb)
	doc := makeDoc("file:///a.md", "hello world")

	// First ingest — populates DB
	if _, err := ing.Run(context.Background(), &stubSource{docs: []adapters.Document{doc}}, "file", false); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Second ingest with same content — Load() must NOT be called
	ts := &trackingSource{stubSource: &stubSource{docs: []adapters.Document{doc}}}
	stats, err := ing.Run(context.Background(), ts, "file", false)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if stats.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", stats.Skipped)
	}
	if ts.loadCalls != 0 {
		t.Errorf("Load() called %d times on unchanged document, want 0", ts.loadCalls)
	}
}

// Ensure the stubEmbedder satisfies the embedder.Embedder interface at compile time.
var _ embedder.Embedder = (*stubEmbedder)(nil)
