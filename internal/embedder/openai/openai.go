package openai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	oai "github.com/sashabaranov/go-openai"
	"github.com/user/kb/internal/config"
)

const batchSize = 100

type openAIEmbedder struct {
	client    *oai.Client
	model     oai.EmbeddingModel
	dims      int
	requested int
}

// NewWithClient creates an embedder using an already-configured oai.Client.
// This is the primary constructor used by the provider system.
func NewWithClient(client *oai.Client, embedCfg config.EmbedderConfig) (*openAIEmbedder, error) {
	dims := embedCfg.Dimensions
	if dims == 0 {
		dims = 3072
	}
	return &openAIEmbedder{
		client: client,
		model:  oai.EmbeddingModel(embedCfg.Model),
		dims:   dims, requested: embedCfg.Dimensions,
	}, nil
}

// NewWithBaseURL creates an embedder with a custom base URL. Used in tests only.
func NewWithBaseURL(embedCfg config.EmbedderConfig, apiKey string, baseURL string) (*openAIEmbedder, error) {
	cfg := oai.DefaultConfig(apiKey)
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	return NewWithClient(oai.NewClientWithConfig(cfg), embedCfg)
}

func (e *openAIEmbedder) Dimensions() int   { return e.dims }
func (e *openAIEmbedder) ModelName() string { return string(e.model) }

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	log := slog.Default()

	// Filter out empty/whitespace-only strings before sending to the API.
	// Track original indices so we can reconstruct a full-length result slice.
	type indexedText struct {
		orig int
		text string
	}
	var nonempty []indexedText
	for i, t := range texts {
		if strings.TrimSpace(t) != "" {
			nonempty = append(nonempty, indexedText{i, t})
		}
	}

	results := make([][]float32, len(texts)) // nil entries for empty inputs

	for batchStart := 0; batchStart < len(nonempty); batchStart += batchSize {
		batchEnd := batchStart + batchSize
		if batchEnd > len(nonempty) {
			batchEnd = len(nonempty)
		}
		batch := nonempty[batchStart:batchEnd]
		strs := make([]string, len(batch))
		for j, it := range batch {
			strs[j] = it.text
		}
		log.Debug("embedding batch", "batch_start", batchStart, "batch_end", batchEnd, "model", e.model)
		resp, err := e.request(ctx, oai.EmbeddingRequest{
			Dimensions: e.requested,
			Input:      strs,
			Model:      e.model,
		})
		if err != nil {
			log.Warn("embedding batch failed", "batch_start", batchStart, "batch_end", batchEnd, "error", err)
			return nil, fmt.Errorf("embed batch [%d:%d]: %w", batchStart, batchEnd, err)
		}
		if len(resp.Data) != len(batch) {
			return nil, fmt.Errorf("expected %d embeddings, received %d", len(batch), len(resp.Data))
		}
		for _, d := range resp.Data {
			if d.Index < 0 || d.Index >= len(batch) || results[batch[d.Index].orig] != nil || len(d.Embedding) != e.dims {
				return nil, fmt.Errorf("invalid embedding index %d or dimension %d (expected %d)", d.Index, len(d.Embedding), e.dims)
			}
			results[batch[d.Index].orig] = d.Embedding
		}
	}
	return results, nil
}

func (e *openAIEmbedder) request(ctx context.Context, r oai.EmbeddingRequest) (oai.EmbeddingResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for attempt := 0; ; attempt++ {
		resp, err := e.client.CreateEmbeddings(ctx, r)
		if err == nil || attempt >= 2 || ctx.Err() != nil {
			return resp, err
		}
		var api *oai.APIError
		var req *oai.RequestError
		var network net.Error
		status := 0
		if errors.As(err, &api) {
			status = api.HTTPStatusCode
		} else if errors.As(err, &req) {
			status = req.HTTPStatusCode
		}
		if status != 429 && status < 500 && !errors.As(err, &network) {
			return resp, err
		}
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-time.After((300 * time.Millisecond) << attempt):
		}
	}
}
