package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/chunker"
	"github.com/user/kb/internal/embedder"
	"github.com/user/kb/internal/store"
)

type IngestStats struct{ Ingested, Skipped, Pruned, Errors, Reused int }
type ProgressAction string

const (
	ActionIngested ProgressAction = "ingested"
	ActionSkipped  ProgressAction = "skipped"
	ActionError    ProgressAction = "error"
	ActionPruned   ProgressAction = "pruned"
)

type ProgressEvent struct {
	Action ProgressAction
	Title  string
	Total  int
}

// ProgressFunc is serialized even when documents are processed concurrently.
type ProgressFunc func(ProgressEvent)
type Ingester struct {
	store    store.Store
	chunker  *chunker.Chunker
	embedder embedder.Embedder
	Workers  int
	Revision string
	pdf      sync.Mutex
	writer   sync.Mutex
}

func New(st store.Store, c *chunker.Chunker, emb embedder.Embedder) *Ingester {
	return &Ingester{store: st, chunker: c, embedder: emb, Workers: 1}
}

func (ing *Ingester) Run(ctx context.Context, src adapters.Source, kind string, force bool) (IngestStats, error) {
	return ing.RunWithProgress(ctx, src, kind, force, nil)
}
func (ing *Ingester) RunWithProgress(ctx context.Context, src adapters.Source, _ string, force bool, progress ProgressFunc) (IngestStats, error) {
	scan, err := ing.store.BeginScan(ctx, src.ScopePrefix())
	if err != nil {
		return IngestStats{}, err
	}
	defer scan.Close()
	return ing.process(ctx, src, src.Scan, scan, force, progress)
}
func (ing *Ingester) RepairDocuments(ctx context.Context, docs []adapters.DocumentMeta, src adapters.Source, progress ProgressFunc) (IngestStats, error) {
	return ing.process(ctx, src, func(ctx context.Context, visit func(adapters.DocumentMeta)) error {
		for _, d := range docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			visit(d)
		}
		return nil
	}, nil, true, progress)
}

type listing func(context.Context, func(adapters.DocumentMeta)) error

func (ing *Ingester) process(ctx context.Context, src adapters.Source, list listing, scan *store.Scan, force bool, progress ProgressFunc) (IngestStats, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stats IngestStats
	var mu sync.Mutex
	report := func(title string, action ProgressAction, reused int, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			action = ActionError
			slog.Warn("document failed", "title", title, "error", err)
		}
		switch action {
		case ActionIngested:
			stats.Ingested++
		case ActionSkipped:
			stats.Skipped++
		case ActionPruned:
			stats.Pruned++
		case ActionError:
			stats.Errors++
		}
		stats.Reused += reused
		if progress != nil {
			progress(ProgressEvent{action, title, stats.Ingested + stats.Skipped + stats.Pruned + stats.Errors})
		}
	}
	jobs := make(chan adapters.DocumentMeta, max(1, ing.Workers))
	var wg sync.WaitGroup
	for range max(1, ing.Workers) {
		wg.Go(func() {
			for m := range jobs {
				if ctx.Err() != nil {
					return
				}
				action, reused, err := ing.index(ctx, src, m, force)
				report(m.Title, action, reused, err)
			}
		})
	}
	var scanErr error
	err := list(ctx, func(m adapters.DocumentMeta) {
		if ctx.Err() != nil {
			return
		}
		if scan != nil {
			same, err := scan.Seen(ctx, m.ID, m.ContentHash, ing.Revision)
			if err != nil {
				scanErr = err
				cancel()
				return
			}
			if same && !force {
				report(m.Title, ActionSkipped, 0, nil)
				return
			}
		}
		select {
		case jobs <- m:
		case <-ctx.Done():
		}
	})
	close(jobs)
	wg.Wait()
	if scanErr != nil {
		return stats, scanErr
	}
	if err != nil {
		return stats, fmt.Errorf("scan source: %w", err)
	}
	if ctx.Err() != nil || scan == nil {
		return stats, ctx.Err()
	}
	err = scan.Missing(ctx, func(id string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if src.Includes(id) {
			report(id, ActionPruned, 0, ing.store.DeleteDocument(ctx, id))
		}
		return ctx.Err()
	})
	return stats, err
}

func (ing *Ingester) load(ctx context.Context, src adapters.Source, m adapters.DocumentMeta) (adapters.Document, error) {
	if strings.EqualFold(filepath.Ext(m.ID), ".pdf") {
		ing.pdf.Lock()
		defer ing.pdf.Unlock()
	}
	return src.Load(ctx, m)
}

func (ing *Ingester) index(ctx context.Context, src adapters.Source, m adapters.DocumentMeta, force bool) (ProgressAction, int, error) {
	doc, err := ing.load(ctx, src, m)
	if err != nil {
		return ActionError, 0, err
	}
	if len(doc.Content) > adapters.MaxTextBytes {
		return ActionError, 0, fmt.Errorf("extracted text exceeds %d bytes", adapters.MaxTextBytes)
	}
	if strings.TrimSpace(doc.Content) == "" {
		ing.writer.Lock()
		defer ing.writer.Unlock()
		return ActionSkipped, 0, ing.store.DeleteDocument(ctx, doc.ID)
	}
	if doc.Metadata == nil {
		doc.Metadata = map[string]string{}
	}
	doc.Metadata["_index"] = ing.Revision
	var cached map[string][]float32
	if !force {
		cached, err = ing.store.Reusable(ctx, doc.ID)
		if err != nil {
			return ActionError, 0, err
		}
	}
	chunks, reused, err := ing.prepare(ctx, doc, cached)
	if err != nil {
		return ActionError, 0, err
	}
	ing.writer.Lock()
	defer ing.writer.Unlock()
	return ActionIngested, reused, ing.store.ReplaceDocument(ctx, doc, chunks)
}

func (ing *Ingester) prepare(ctx context.Context, doc adapters.Document, cached map[string][]float32) ([]store.Chunk, int, error) {
	ext := strings.ToLower(filepath.Ext(doc.ID))
	markdown := doc.SourceType == "confluence" || ext == ".md" || ext == ".markdown"
	blocks := chunker.Blocks(doc.Content, markdown, ext == ".pdf" || ext == ".pptx" || ext == ".xlsx")
	var chunks []store.Chunk
	var inputs []string
	var positions []int
	reused := 0
	occurrences := map[string]int{}
	for _, block := range blocks {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		header := chunker.Truncate(strings.TrimSpace(doc.Metadata["space"]+" "+doc.Title+"\n"+block.Heading), 128) + "\n\n"
		parts, err := ing.chunker.Pieces(block.Body)
		if err != nil {
			return nil, 0, err
		}
		if len(chunks)+len(parts) > chunker.MaxChunks {
			return nil, 0, fmt.Errorf("document exceeds %d chunks", chunker.MaxChunks)
		}
		for _, piece := range parts {
			part := piece.Text
			if strings.TrimSpace(part) == "" {
				continue
			}
			input := header + part
			key := store.ContentHash(fmt.Sprintf("%s:%d:%s", ing.embedder.ModelName(), ing.embedder.Dimensions(), input))
			id := store.ContentHash(fmt.Sprintf("%s:%s:%d", doc.ID, key, occurrences[key]))
			occurrences[key]++
			ch := store.Chunk{ID: id, DocumentID: doc.ID, ChunkIndex: len(chunks), Content: part, Section: block.Heading, Page: block.Page, InputHash: key, Embedding: cached[key], Overlap: piece.Overlap}
			if len(ch.Embedding) == 0 {
				inputs = append(inputs, input)
				positions = append(positions, len(chunks))
			} else {
				reused++
			}
			chunks = append(chunks, ch)
		}
	}
	if len(chunks) == 0 {
		return nil, 0, fmt.Errorf("no indexable chunks")
	}
	if len(inputs) > 0 {
		vectors, err := ing.embedder.Embed(ctx, inputs)
		if err != nil {
			return nil, 0, err
		}
		if len(vectors) != len(inputs) {
			return nil, 0, fmt.Errorf("incomplete embedding batch")
		}
		for i, v := range vectors {
			if len(v) == 0 {
				return nil, 0, fmt.Errorf("missing vector %d", i)
			}
			chunks[positions[i]].Embedding = v
		}
	}
	return chunks, reused, nil
}
