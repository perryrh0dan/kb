package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/search"
	"github.com/user/kb/internal/store"
)

func TestPartialSourceRetry(t *testing.T) {
	t.Setenv("KB_CONFIG_PATH", t.TempDir()+"/kb.yaml")
	old := cfg
	defer func() { cfg = old }()
	var err error
	cfg, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DB.Path = t.TempDir() + "/db"
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/bad.pdf", []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	if err := runIngestFile(cmd, []string{dir}); err == nil || len(cfg.Sources) != 1 {
		t.Fatal(err, cfg.Sources)
	}
}

func TestIncrementalWorkflow(t *testing.T) {
	var inputs atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input      []string
			Dimensions int
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Dimensions != 2 {
			t.Errorf("embedding request: %+v %v", req, err)
		}
		inputs.Add(int32(len(req.Input)))
		var data []any
		for i := len(req.Input) - 1; i >= 0; i-- {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1, 0}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer endpoint.Close()
	old := cfg
	defer func() { cfg = old }()
	cfg = &config.Config{Workers: 4, DB: config.DBConfig{Path: t.TempDir() + "/db"}, Chunker: config.ChunkerConfig{ChunkSize: 128, ChunkOverlap: 10}, Embedder: config.EmbedderConfig{Provider: "azure", Model: "fixture", Dimensions: 2}, Providers: config.ProvidersConfig{Azure: config.AzureProviderConfig{BaseURL: endpoint.URL}}}
	ctx := context.Background()
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	dir := t.TempDir()
	src := config.SourceConfig{Type: "file", Path: dir}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one.md", "# A\nERR_401\n## B\nprevious")
	write("two.md", "# C\nother")
	for i, want := range []int32{3, 3, 4} {
		if i == 2 {
			write("one.md", "# A\nERR_401\n## B\nnewvalue")
		}
		ing, st, err := newIngester(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := runSource(cmd, ing, src, false); err != nil {
			t.Fatal(err)
		}
		st.Close()
		if got := inputs.Load(); got != want {
			t.Fatalf("round %d embedded %d inputs, want %d", i, got, want)
		}
	}
	db, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := search.New(db, nil).Query(ctx, "newvalue", search.Options{Mode: "keyword"})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Chunk.Section != "A > B" {
		t.Fatal(r, err)
	}
}

func TestEvaluationDoesNotDoubleCount(t *testing.T) {
	h := store.SearchResult{}
	h.Document.ID = "x"
	m := score([]store.SearchResult{{}, h, h}, []string{"x", "y"})
	if m.Recall5 != .5 || m.MRR != .5 || m.NDCG < .38 || m.NDCG > .39 {
		t.Fatal(m)
	}
}
