package store

import (
	"context"

	"github.com/user/kb/internal/adapters"
)

// Chunk is a piece of a document with its embedding.
type Chunk struct {
	Overlap    int    `json:"-"`
	Section    string `json:"section,omitempty"`
	Page       int    `json:"page,omitempty"`
	InputHash  string `json:"-"`
	ID         string
	DocumentID string
	Content    string
	ChunkIndex int
	Embedding  []float32 `json:"-"`
}

// SearchResult is returned by similarity search.
type SearchResult struct {
	RankScore float64 `json:"rank_score,omitempty"`
	Score     float64
	Chunk     Chunk
	Document  adapters.Document
}

// Store persists documents and chunks and provides similarity search.
type Store interface {
	Keyword(context.Context, string, int, string) ([]SearchResult, error)
	Neighbors(context.Context, string, int, int) ([]Chunk, error)
	Reusable(context.Context, string) (map[string][]float32, error)
	BeginScan(context.Context, string) (*Scan, error)
	Check(context.Context) error
	// Document operations
	GetDocument(ctx context.Context, id string) (*adapters.Document, error)
	UpsertDocument(ctx context.Context, doc adapters.Document) error
	// ReplaceDocument atomically replaces the metadata, chunks and vectors.
	ReplaceDocument(ctx context.Context, doc adapters.Document, chunks []Chunk) error
	DeleteDocument(ctx context.Context, id string) error
	// GetAllDocumentIDs returns IDs of all documents whose ID starts with idPrefix.
	// Use the source's ScopePrefix() as the prefix to limit pruning to that scope.
	GetAllDocumentIDs(ctx context.Context, idPrefix string) ([]string, error)

	// ListDocuments returns metadata for all documents whose ID starts with idPrefix.
	// Pass an empty prefix to list everything.
	ListDocuments(ctx context.Context, idPrefix string) ([]adapters.DocumentMeta, error)
	DocumentPage(ctx context.Context, prefix string, limit, offset int) ([]adapters.DocumentMeta, error)

	// GetOrphanedDocuments returns metadata for documents that have no chunks.
	// These are documents whose hash was written but embedding failed, leaving
	// them permanently skipped on subsequent ingest runs without --force.
	GetOrphanedDocuments(ctx context.Context) ([]adapters.DocumentMeta, error)

	// Chunk operations
	SaveChunks(ctx context.Context, chunks []Chunk) error
	GetChunks(ctx context.Context, documentID string) ([]Chunk, error)

	// Search
	Search(ctx context.Context, embedding []float32, limit int, minScore float64, sourceFilter string) ([]SearchResult, error)

	// Stats
	Stats(ctx context.Context) (map[string]interface{}, error)

	Close() error
}
