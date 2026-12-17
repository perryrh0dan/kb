package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/chunker"
	"github.com/user/kb/internal/search"
	"github.com/user/kb/internal/store"
)

// Server is the MCP server wrapping the knowledge base.
type Server struct {
	store  store.Store
	search *search.Service
}

// New creates a new MCP Server.
func New(st store.Store, service *search.Service) *Server {
	return &Server{store: st, search: service}
}

// Run starts the MCP server on stdio and blocks until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	log := slog.Default()
	log.Info("MCP server starting", "transport", "stdio")

	srv := mcp.NewServer(&mcp.Implementation{Name: "kb", Version: "1.0.0"}, nil)

	// Tool: search_knowledge_base
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_knowledge_base",
		Description: "Hybrid lexical and semantic search. Includes section, source and page citations. Degraded means keyword-only fallback. max_tokens limits excerpt tokens.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query":     {"type": "string", "description": "Search query"},
				"mode":{"type":"string","enum":["hybrid","keyword","vector"]},
				"context":{"type":"integer","minimum":0,"maximum":3},
				"max_tokens":{"type":"integer","minimum":64,"maximum":32000},
				"limit":     {"type": "integer", "description": "Max results (default 10)", "default": 10},
				"min_score": {"type": "number", "description": "Minimum similarity score 0-1 (default 0)"},
				"source":    {"type": "string", "description": "file, confluence or ID prefix such as file:///docs/ or confluence://ENG/"}
			},
			"required": ["query"]
		}`),
	}, func(ctx context.Context, req *mcp.CallToolRequest, args searchArgs) (*mcp.CallToolResult, any, error) {
		if args.Limit == 0 {
			args.Limit = 10
		}
		log.Debug("tool called: search_knowledge_base", "query", args.Query, "limit", args.Limit)
		results, err := s.search.Query(ctx, args.Query, search.Options{Mode: args.Mode, Context: args.Context, Limit: args.Limit, MinScore: args.MinScore, Source: args.Source})
		if err != nil {
			log.Warn("store search failed", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("search error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		budget := args.MaxTokens
		if budget == 0 {
			budget = 4096
		}
		for i := range results.Hits {
			c := &results.Hits[i].Chunk
			c.Content = chunker.Truncate(c.Content, budget/(len(results.Hits)-i))
			budget -= chunker.Count(c.Content)
		}
		b, err := json.Marshal(results)
		if err != nil {
			log.Error("json.Marshal failed for search results", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("marshal error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		log.Debug("search_knowledge_base returned results", "count", len(results.Hits))
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
		}, nil, nil
	})

	// Tool: list_sources
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_sources",
		Description: "List all ingested sources with document and chunk counts.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, func(ctx context.Context, req *mcp.CallToolRequest, args struct{}) (*mcp.CallToolResult, any, error) {
		log.Debug("tool called: list_sources")
		stats, err := s.store.Stats(ctx)
		if err != nil {
			log.Warn("store stats failed", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
				IsError: true,
			}, nil, nil
		}
		b, err := json.Marshal(stats)
		if err != nil {
			log.Error("json.Marshal failed for stats", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("marshal error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
		}, nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_section", Description: "Read a matching section or page. Use chunk_index and DocumentID from search. Returns up to 12 chunks starting at that position."}, func(ctx context.Context, _ *mcp.CallToolRequest, a sectionArgs) (*mcp.CallToolResult, any, error) {
		if a.Index < 0 {
			return nil, nil, fmt.Errorf("negative index")
		}
		cs, err := s.store.Neighbors(ctx, a.ID, a.Index, a.Index+11)
		if err != nil {
			return nil, nil, err
		}
		if len(cs) == 0 {
			return nil, nil, fmt.Errorf("section not found")
		}
		for i, c := range cs {
			if c.Section != cs[0].Section || c.Page != cs[0].Page {
				cs = cs[:i]
				break
			}
		}
		b, err := json.Marshal(cs)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, err
	})
	// Tool: get_document
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_document",
		Description: "Read document metadata and up to eight chunks. Continue at next_chunk when present.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"document_id": {"type": "string", "description": "Document ID (source URI)"},
				"start_chunk":{"type":"integer","minimum":0,"maximum":2147483638}
			},
			"required": ["document_id"]
		}`),
	}, func(ctx context.Context, req *mcp.CallToolRequest, args getDocArgs) (*mcp.CallToolResult, any, error) {
		log.Debug("tool called: get_document", "document_id", args.DocumentID)
		doc, err := s.store.GetDocument(ctx, args.DocumentID)
		if err != nil {
			log.Warn("store GetDocument failed", "document_id", args.DocumentID, "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
				IsError: true,
			}, nil, nil
		}
		if doc == nil {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "document not found"}},
				IsError: true,
			}, nil, nil
		}
		chunks, err := s.store.Neighbors(ctx, args.DocumentID, args.Start, args.Start+8)
		if err != nil {
			log.Warn("store GetChunks failed", "document_id", args.DocumentID, "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
				IsError: true,
			}, nil, nil
		}
		next := 0
		if len(chunks) > 0 && chunks[len(chunks)-1].ChunkIndex == args.Start+8 {
			next = args.Start + 8
			chunks = chunks[:len(chunks)-1]
		}
		doc.Content = reconstructContent(chunks)
		b, err := json.Marshal(struct {
			*adapters.Document
			Next int `json:"next_chunk,omitempty"`
		}{doc, next})
		if err != nil {
			log.Error("json.Marshal failed for document", "document_id", args.DocumentID, "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("marshal error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
		}, nil, nil
	})

	// Tool: list_documents
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_documents",
		Description: "List documents in the knowledge base. " +
			"Filter by source_type ('file' or 'confluence') and source " +
			"(folder path for files, space key for Confluence). " +
			"Omit both to list everything.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"source_type": {"type": "string", "description": "Filter by source type: file|confluence"},
				"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":200},
				"source":      {"type": "string", "description": "Space key (e.g. PublicCloud) or folder path (e.g. /docs)"}
			}
		}`),
	}, func(ctx context.Context, req *mcp.CallToolRequest, args listDocsArgs) (*mcp.CallToolResult, any, error) {
		log.Debug("tool called: list_documents", "source_type", args.SourceType, "source", args.Source)

		prefix := buildDocPrefix(args.SourceType, args.Source)

		if args.Limit == 0 {
			args.Limit = 50
		}
		docs, err := s.store.DocumentPage(ctx, prefix, args.Limit, args.Offset)
		if err != nil {
			log.Warn("store ListDocuments failed", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("list error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		if len(docs) == 0 {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "[]"}},
			}, nil, nil
		}
		b, err := json.Marshal(docs)
		if err != nil {
			log.Error("json.Marshal failed for document list", "error", err)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("marshal error: %v", err)}},
				IsError: true,
			}, nil, nil
		}
		log.Debug("list_documents returned results", "count", len(docs))
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
		}, nil, nil
	})

	return srv.Run(ctx, &mcp.StdioTransport{})
}

type searchArgs struct {
	Mode      string  `json:"mode,omitempty"`
	Context   int     `json:"context,omitempty"`
	MaxTokens int     `json:"max_tokens,omitempty"`
	Query     string  `json:"query"`
	Limit     int     `json:"limit"`
	MinScore  float64 `json:"min_score"`
	Source    string  `json:"source"`
}

type sectionArgs struct {
	ID    string `json:"document_id"`
	Index int    `json:"chunk_index"`
}
type getDocArgs struct {
	Start      int    `json:"start_chunk,omitempty"`
	DocumentID string `json:"document_id"`
}

type listDocsArgs struct {
	Limit      int    `json:"limit,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	SourceType string `json:"source_type"`
	Source     string `json:"source"`
}

// buildDocPrefix converts source_type + source into a document ID prefix
// suitable for ListDocuments. Examples:
//
//	("confluence", "PublicCloud") → "confluence://PublicCloud/"
//	("file", "/root/workspace/kb/docs") → "file:///root/workspace/kb/docs/"
//	("file", "") → "file://"
//	("", "") → ""
func buildDocPrefix(sourceType, source string) string {
	switch sourceType {
	case "confluence":
		if source == "" {
			return "confluence://"
		}
		return "confluence://" + source + "/"
	case "file":
		if source == "" {
			return "file://"
		}
		// Ensure trailing slash so we don't match /docs2 when filtering /docs
		p := source
		if len(p) > 0 && p[len(p)-1] != '/' {
			p += "/"
		}
		return "file://" + p
	default:
		return ""
	}
}
