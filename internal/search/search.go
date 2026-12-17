// Package search owns retrieval policy for both MCP and the CLI.
package search

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/embedder"
	"github.com/user/kb/internal/store"
)

type Service struct {
	db     store.Store
	emb    embedder.Embedder
	mu     sync.Mutex
	cache  map[string][]float32
	Rerank config.RerankConfig
}

func New(st store.Store, emb embedder.Embedder) *Service {
	return &Service{db: st, emb: emb, cache: make(map[string][]float32)}
}

type Options struct {
	Limit        int
	MinScore     float64
	Source, Mode string
	Context      int
}
type Response struct {
	Hits     []store.SearchResult `json:"hits"`
	Mode     string               `json:"mode"`
	Degraded bool                 `json:"degraded"`
	Reranked bool                 `json:"reranked"`
}

func (s *Service) vector(ctx context.Context, q string) ([]float32, error) {
	s.mu.Lock()
	v := s.cache[q]
	s.mu.Unlock()
	if v != nil {
		return v, nil
	}
	if s.emb == nil {
		return nil, fmt.Errorf("embedding provider unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	vs, err := s.emb.Embed(ctx, []string{q})
	if err != nil {
		return nil, err
	}
	if len(vs) != 1 || len(vs[0]) == 0 {
		return nil, fmt.Errorf("missing query vector")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= 256 {
		for key := range s.cache {
			delete(s.cache, key)
			break
		}
	}
	s.cache[q] = vs[0]
	return vs[0], nil
}

func (s *Service) Query(ctx context.Context, q string, o Options) (Response, error) {
	q = strings.TrimSpace(q)
	if o.Mode == "" {
		o.Mode = "hybrid"
	}
	if o.Limit == 0 {
		o.Limit = 10
	}
	r := Response{Mode: o.Mode, Hits: []store.SearchResult{}}
	if q == "" || len(q) > 16384 || o.Limit < 1 || o.Limit > 100 || o.Context < 0 || o.Context > 3 || o.MinScore < 0 || o.MinScore > 1 {
		return r, fmt.Errorf("expected a nonempty query up to 16 KiB, limit 1-100, context 0-3 and min_score 0-1")
	}
	if o.Mode != "hybrid" && o.Mode != "keyword" && o.Mode != "vector" {
		return r, fmt.Errorf("invalid search mode %q", o.Mode)
	}
	if o.MinScore > 0 && o.Mode == "keyword" {
		return r, fmt.Errorf("min_score requires vector similarity")
	}
	if o.Source != "" && o.Source != "file" && o.Source != "confluence" && !strings.HasPrefix(o.Source, "file:///") && !strings.HasPrefix(o.Source, "confluence://") {
		return r, fmt.Errorf("invalid source %q", o.Source)
	}
	k := max(50, 2*o.Limit)
	var semantic, lexical []store.SearchResult
	var err error
	if o.Mode != "keyword" {
		v, e := s.vector(ctx, q)
		if e != nil {
			if ctx.Err() != nil {
				return r, ctx.Err()
			}
			if o.Mode == "vector" || o.MinScore > 0 {
				return r, e
			}
			r.Degraded = true
			r.Mode = "keyword"
		} else {
			semantic, err = s.db.Search(ctx, v, k, o.MinScore, o.Source)
			if err != nil {
				return r, err
			}
		}
	}
	if o.Mode != "vector" {
		lexical, err = s.db.Keyword(ctx, q, k, o.Source)
		if err != nil {
			return r, err
		}
	}
	hits := fuse(semantic, lexical, o.MinScore > 0)
	if s.Rerank.URL != "" && len(hits) > 1 && !r.Degraded && o.Mode == "hybrid" {
		candidates := hits[:min(len(hits), max(30, o.Limit))]
		ordered, err := s.rerank(ctx, q, candidates)
		if err == nil {
			copy(candidates, ordered)
			r.Reranked = true
		} else {
			slog.Warn("rerank unavailable; using fused results", "error", err)
		}
	}
	seen := map[string]bool{}
	for _, hit := range hits {
		c := &hit.Chunk
		key := store.ContentHash(c.Content)
		if seen[key] {
			continue
		}
		seen[key] = true
		if o.Context > 0 {
			ns, err := s.db.Neighbors(ctx, c.DocumentID, c.ChunkIndex-o.Context, c.ChunkIndex+o.Context)
			if err != nil {
				return r, err
			}
			var expanded strings.Builder
			for _, n := range ns {
				if n.Section == c.Section && n.Page == c.Page {
					text := n.Content
					if expanded.Len() > 0 {
						if n.InputHash == "" {
							expanded.WriteByte('\n')
						} else {
							text = text[min(n.Overlap, len(text)):]
						}
					}
					expanded.WriteString(text)
					seen[store.ContentHash(n.Content)] = true
				}
			}
			if expanded.Len() > 0 {
				c.Content = expanded.String()
			}
		}
		r.Hits = append(r.Hits, hit)
		if len(r.Hits) >= o.Limit {
			break
		}
	}
	return r, ctx.Err()
}

// RRF operates on ranks; Score remains cosine similarity, never a fused score.
func fuse(vector, lexical []store.SearchResult, threshold bool) []store.SearchResult {
	out := append([]store.SearchResult(nil), vector...)
	byID := map[string]int{}
	for i := range out {
		out[i].RankScore = 1 / float64(61+i)
		byID[out[i].Chunk.ID] = i
	}
	for i, h := range lexical {
		j, ok := byID[h.Chunk.ID]
		if !ok {
			if threshold {
				continue
			}
			j = len(out)
			out = append(out, h)
		}
		out[j].RankScore += 1 / float64(61+i)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].RankScore > out[j].RankScore })
	return out
}
