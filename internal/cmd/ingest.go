package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/adapters/confluence"
	"github.com/user/kb/internal/adapters/file"
	"github.com/user/kb/internal/chunker"
	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/embedder"
	"github.com/user/kb/internal/ingest"
	"github.com/user/kb/internal/provider"
	"github.com/user/kb/internal/store"
)

// progressPrinter returns an ingest.ProgressFunc that writes one line per
// document to stdout. It is a no-op when stdout is not a terminal.
func progressPrinter(label string) ingest.ProgressFunc {
	// Only print progress when stdout is a real terminal.
	fi, err := os.Stdout.Stat()
	if err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
		return nil
	}
	return func(e ingest.ProgressEvent) {
		var symbol string
		switch e.Action {
		case ingest.ActionIngested:
			symbol = "✓"
		case ingest.ActionSkipped:
			symbol = "~"
		case ingest.ActionPruned:
			symbol = "-"
		case ingest.ActionError:
			symbol = "✗"
		}
		title := e.Title
		title = truncate(title, 60)
		fmt.Fprintf(os.Stdout, "[%4d] %s %-8s  %s\n", e.Total, symbol, e.Action, title)
	}
}

var ingestCmd = &cobra.Command{
	Use:   "ingest",
	Short: "Ingest documents into the knowledge base",
	RunE:  runIngestAll,
}

var ingestFileCmd = &cobra.Command{
	Use:   "file <path>",
	Short: "Ingest local files",
	Args:  cobra.ExactArgs(1),
	RunE:  runIngestFile,
}

var ingestConfluenceCmd = &cobra.Command{
	Use:   "confluence",
	Short: "Ingest Confluence pages",
	RunE:  runIngestConfluence,
}

var (
	flagRecursive bool
	flagExt       string
	flagFileForce bool
	flagConfForce bool
	flagAllForce  bool
	flagSpace     string
	flagPageID    string
)

func init() {
	ingestFileCmd.Flags().BoolVar(&flagRecursive, "recursive", false, "walk subdirectories")
	ingestFileCmd.Flags().StringVar(&flagExt, "ext", "md,txt,pdf", "comma-separated file extensions")
	ingestFileCmd.Flags().BoolVar(&flagFileForce, "force", false, "force full re-index")
	ingestConfluenceCmd.Flags().StringVar(&flagSpace, "space", "", "Confluence space key (required)")
	ingestConfluenceCmd.Flags().StringVar(&flagPageID, "page", "", "scope to a single page ID")
	ingestConfluenceCmd.Flags().BoolVar(&flagConfForce, "force", false, "force full re-index")
	ingestConfluenceCmd.MarkFlagRequired("space")
	ingestCmd.Flags().BoolVar(&flagAllForce, "force", false, "force full re-index for all sources")
	ingestCmd.AddCommand(ingestFileCmd, ingestConfluenceCmd)
}

func newIngester(cfg *config.Config) (*ingest.Ingester, store.Store, error) {
	st, err := openStore()
	if err != nil {
		return nil, nil, fmt.Errorf("open store: %w", err)
	}
	emb, err := embedder.New(cfg.Embedder, cfg.Providers)
	if err != nil {
		st.Close()
		return nil, nil, fmt.Errorf("create embedder: %w", err)
	}
	c := chunker.New(cfg.Chunker.ChunkSize, cfg.Chunker.ChunkOverlap)
	ing := ingest.New(st, c, emb)
	ing.Workers = cfg.Workers
	ing.Revision = fmt.Sprintf("v2:%d:%d:%v", c.ChunkSize, c.ChunkOverlap, cfg.Vision)
	return ing, st, nil
}

func buildFileOptions(cfg *config.Config) (file.Options, error) {
	if !cfg.Vision.Enabled {
		return file.Options{}, nil
	}
	prov, err := provider.New(cfg.Vision.Provider, cfg.Providers)
	if err != nil {
		return file.Options{}, fmt.Errorf("vision provider: %w", err)
	}
	return file.Options{
		Vision: &file.VisionOptions{
			Config: cfg.Vision,
			Client: prov.Client(),
		},
	}, nil
}

func runIngestAll(cmd *cobra.Command, args []string) error {
	if len(cfg.Sources) == 0 {
		fmt.Println("No sources configured. Use `kb ingest file <path>` or `kb ingest confluence --space <KEY>` to add sources.")
		return nil
	}
	ing, st, err := newIngester(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	var failures []error
	for _, src := range cfg.Sources {
		if err := cmd.Context().Err(); err != nil {
			return err
		}
		if err := runSource(cmd, ing, src, flagAllForce); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", repairSourceKey(src), err))
		}
	}
	return errors.Join(failures...)
}

func runSource(cmd *cobra.Command, ing *ingest.Ingester, src config.SourceConfig, force bool) error {
	ctx := cmd.Context()
	switch src.Type {
	case "file":
		exts := []string{"md", "txt", "pdf"} // default
		if len(src.Extensions) > 0 {
			if len(src.Extensions) == 1 {
				exts = strings.Split(src.Extensions[0], ",")
			} else {
				exts = src.Extensions
			}
		}
		opts, err := buildFileOptions(cfg)
		if err != nil {
			return err
		}
		s := file.New(src.Path, src.Recursive, exts, opts)
		stats, err := ing.RunWithProgress(ctx, s, "file", force, progressPrinter(src.Path))
		if err != nil {
			return err
		}
		fmt.Printf("file %s: ingested=%d skipped=%d pruned=%d errors=%d reused_vectors=%d\n",
			src.Path, stats.Ingested, stats.Skipped, stats.Pruned, stats.Errors, stats.Reused)
		return statsError(stats)
	case "confluence":
		s := confluence.New(cfg.Confluence, src.Space, src.PageID)
		stats, err := ing.RunWithProgress(ctx, s, "confluence", force, progressPrinter(src.Space))
		if err != nil {
			return err
		}
		fmt.Printf("confluence %s: ingested=%d skipped=%d pruned=%d errors=%d reused_vectors=%d\n",
			src.Space, stats.Ingested, stats.Skipped, stats.Pruned, stats.Errors, stats.Reused)
		return statsError(stats)
	}
	return fmt.Errorf("unknown source type %q", src.Type)
}

type documentErrors int

func (n documentErrors) Error() string { return fmt.Sprintf("%d document errors", int(n)) }
func statsError(stats ingest.IngestStats) error {
	if stats.Errors > 0 {
		return documentErrors(stats.Errors)
	}
	return nil
}

func runIngestFile(cmd *cobra.Command, args []string) error {
	absPath, err := filepath.Abs(args[0])
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}
	exts := strings.Split(flagExt, ",")

	source := config.SourceConfig{
		Type: "file", Path: absPath, Recursive: flagRecursive, Extensions: exts,
	}

	ing, st, err := newIngester(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	return syncAndRegister(cmd, ing, source, flagFileForce)
}

func runIngestConfluence(cmd *cobra.Command, args []string) error {
	source := config.SourceConfig{
		Type: "confluence", Space: flagSpace, PageID: flagPageID,
	}

	ing, st, err := newIngester(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	return syncAndRegister(cmd, ing, source, flagConfForce)
}

func syncAndRegister(cmd *cobra.Command, ing *ingest.Ingester, source config.SourceConfig, force bool) error {
	err := runSource(cmd, ing, source, force)
	var partial documentErrors
	if err != nil && !errors.As(err, &partial) {
		return err
	}
	return errors.Join(err, registerSource(source))
}

// registerSource upserts a source in config and saves it.
func registerSource(src config.SourceConfig) error {
	for _, s := range cfg.Sources {
		if s.Type == src.Type && s.Path == src.Path && s.Space == src.Space && s.PageID == src.PageID && s.Recursive == src.Recursive && slices.Equal(s.Extensions, src.Extensions) {
			return nil
		}
	}
	cfg.Sources = append(cfg.Sources, src)
	return config.SaveSources(cfg.Sources)
}
