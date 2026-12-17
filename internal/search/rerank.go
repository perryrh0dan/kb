package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/user/kb/internal/store"
)

// Optional Cohere-compatible endpoint. Never apply a partial permutation.
func (s *Service) rerank(ctx context.Context, q string, hits []store.SearchResult) ([]store.SearchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.Document.Title + "\n" + h.Chunk.Section + "\n" + h.Chunk.Content
	}
	body, err := json.Marshal(map[string]any{"model": s.Rerank.Model, "query": q, "documents": docs, "top_n": len(hits)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.Rerank.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := os.Getenv("KB_RERANK_API_KEY"); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("rerank: %s", resp.Status)
	}
	var result struct {
		Results []struct {
			Index *int `json:"index"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return nil, err
	}
	if len(result.Results) != len(hits) {
		return nil, fmt.Errorf("incomplete rerank")
	}
	seen := make([]bool, len(hits))
	out := make([]store.SearchResult, len(hits))
	for i, item := range result.Results {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(hits) || seen[*item.Index] {
			return nil, fmt.Errorf("invalid rerank index")
		}
		seen[*item.Index] = true
		out[i] = hits[*item.Index]
	}
	return out, nil
}
