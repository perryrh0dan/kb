package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/embedder"
	"github.com/user/kb/internal/search"
	"github.com/user/kb/internal/store"
)

var searchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the knowledge base",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runSearch,
}

var (
	flagLimit    int
	flagMinScore float64
	flagSource   string
	flagMode     string
	flagContext  int
	flagJSON     bool
)

func init() {
	searchCmd.Flags().StringVar(&flagMode, "mode", "hybrid", "hybrid, keyword or vector")
	searchCmd.Flags().IntVar(&flagContext, "context", 0, "neighboring chunks on each side (0-3)")
	searchCmd.Flags().BoolVar(&flagJSON, "json", false, "emit machine-readable results")
	searchCmd.Flags().IntVar(&flagLimit, "limit", 10, "number of results")
	searchCmd.Flags().Float64Var(&flagMinScore, "min-score", 0.0, "minimum similarity score (0-1)")
	searchCmd.Flags().StringVar(&flagSource, "source", "", "source type or ID prefix, e.g. file:///docs/ or confluence://ENG/")
}

func retrieval(st store.Store) *search.Service {
	var emb embedder.Embedder
	if cfg.Embedder.Provider != "openai" || cfg.Providers.OpenAI.APIKey != "" {
		var err error
		emb, err = embedder.New(cfg.Embedder, cfg.Providers)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			emb = nil
		}
	}
	s := search.New(st, emb)
	s.Rerank = cfg.Rerank
	return s
}

func runSearch(cmd *cobra.Command, args []string) error {
	query := strings.Join(args, " ")

	st, err := openStore()
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	response, err := retrieval(st).Query(cmd.Context(), query, search.Options{Mode: flagMode, Limit: flagLimit, MinScore: flagMinScore, Source: flagSource, Context: flagContext})
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}

	if flagJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(response)
	}
	if response.Degraded {
		fmt.Fprintln(os.Stderr, "Embedding unavailable; showing keyword matches only.")
	}
	results := response.Hits
	if len(results) == 0 {
		fmt.Println("No results found.")
		return nil
	}

	sep := strings.Repeat("─", 60)
	for _, r := range results {
		fmt.Printf("\n%-12s %s\n", r.Document.SourceType, r.Document.Title)
		if r.Chunk.Section != "" {
			fmt.Println("  Section:", r.Chunk.Section)
		}
		if r.Chunk.Page > 0 {
			fmt.Println("  Page:", r.Chunk.Page)
		}
		fmt.Println(sep)
		if url, ok := r.Document.Metadata["url"]; ok {
			fmt.Printf("  URL:      %s\n", url)
		}
		if path, ok := r.Document.Metadata["path"]; ok {
			fmt.Printf("  Path:     %s\n", path)
		}
		if author, ok := r.Document.Metadata["author"]; ok && author != "" {
			fmt.Printf("  Author:   %s\n", author)
		}
		if updated, ok := r.Document.Metadata["updated_at"]; ok && updated != "" {
			fmt.Printf("  Updated:  %s\n", updated)
		}
		fmt.Printf("  Rank score: %.5f\n", r.RankScore)
		if r.Score != 0 {
			fmt.Printf("  Cosine: %.3f\n", r.Score)
		}
		fmt.Println(truncate(r.Chunk.Content, 600*(1+2*flagContext)))
	}
	fmt.Println()
	return nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
