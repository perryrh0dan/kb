package file

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	oai "github.com/sashabaranov/go-openai"
	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/config"
)

// VisionOptions configures GPT-4o Vision analysis for PDF images.
type VisionOptions struct {
	Config config.VisionConfig
	Client *oai.Client
}

// Options configures optional capabilities of the file adapter.
type Options struct {
	Vision *VisionOptions // nil = Vision disabled
}

type fileSource struct {
	path       string
	recursive  bool
	extensions map[string]bool
	opts       Options
}

// New creates a file Source. extensions should be like []string{"md","txt","pdf"}.
func New(path string, recursive bool, extensions []string, opts Options) adapters.Source {
	exts := make(map[string]bool, len(extensions))
	for _, e := range extensions {
		exts[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))] = true
	}
	return &fileSource{path: path, recursive: recursive, extensions: exts, opts: opts}
}

// ScopePrefix returns the document ID prefix for this file source.
func (f *fileSource) ScopePrefix() string {
	abs, err := filepath.Abs(f.path)
	if err != nil {
		abs = f.path
	}
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		return "file://" + abs
	}
	if len(abs) > 0 && abs[len(abs)-1] != filepath.Separator {
		abs += string(filepath.Separator)
	}
	return "file://" + abs
}

func (f *fileSource) matchesExtension(path string) bool {
	return f.extensions[strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))]
}

func (f *fileSource) Includes(id string) bool {
	prefix := f.ScopePrefix()
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		return id == prefix && f.matchesExtension(id)
	}
	rel, ok := strings.CutPrefix(id, prefix)
	return ok && rel != "" && (f.recursive || filepath.Base(rel) == rel) && f.matchesExtension(rel)
}

// Scan walks the source directory and streams DocumentMeta for each matching file.
// It reads raw file bytes to compute the ContentHash but does NOT parse PDFs or
// call Vision — those happen in Load() only when the hash has changed.
func (f *fileSource) Scan(ctx context.Context, visit func(adapters.DocumentMeta)) error {
	log := slog.Default()
	return filepath.WalkDir(f.path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// WalkDir does not descend into a symlink root. An unvisited
		// directory must not authorize pruning its previous contents.
		if p == f.path && d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Stat(p)
			if err != nil {
				return err
			}
			if target.IsDir() {
				return fmt.Errorf("cannot scan directory symlink %q; use the target directory", p)
			}
		}
		if d.IsDir() {
			if !f.recursive && p != f.path {
				return filepath.SkipDir
			}
			return nil
		}
		if !f.matchesExtension(p) {
			return nil
		}

		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular file: %s", p)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		h := sha256.New()
		if _, err := io.Copy(h, in); err != nil {
			return err
		}

		absPath, err := filepath.Abs(p)
		if err != nil {
			return err
		}

		modTime := info.ModTime()

		meta := adapters.DocumentMeta{
			ID:          "file://" + absPath,
			Title:       filepath.Base(p),
			ContentHash: fmt.Sprintf("%x", h.Sum(nil)),
			SourceType:  "file",
			Metadata: map[string]string{
				"path":     absPath,
				"filename": filepath.Base(p),
				"modified": modTime.UTC().Format(time.RFC3339),
			},
			IngestedAt: time.Now().UTC(),
		}
		log.Debug("scanned file", "path", absPath)
		visit(meta)
		return ctx.Err()
	})
}

// Load extracts the full content for the file identified by meta.
// For PDFs this includes text extraction and optional Vision analysis.
// This is the expensive operation — only called when the hash has changed.
func (f *fileSource) Load(ctx context.Context, meta adapters.DocumentMeta) (adapters.Document, error) {
	log := slog.Default()
	absPath := strings.TrimPrefix(meta.ID, "file://")

	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(absPath), "."))
	var content string

	if ext == "pdf" {
		log.Debug("loading PDF with content extraction", "path", absPath)
		text, err := extractPDFContent(ctx, absPath, f.opts)
		if err != nil {
			return adapters.Document{}, fmt.Errorf("extract pdf content %s: %w", absPath, err)
		}
		content = text
	} else if ext == "docx" || ext == "pptx" || ext == "xlsx" {
		text, err := office(ctx, absPath, ext)
		if err != nil {
			return adapters.Document{}, err
		}
		content = text
	} else {
		in, err := os.Open(absPath)
		if err != nil {
			return adapters.Document{}, err
		}
		defer in.Close()
		rawBytes, err := io.ReadAll(io.LimitReader(in, adapters.MaxTextBytes+1))
		if err != nil {
			return adapters.Document{}, err
		}
		content = string(rawBytes)
	}

	return adapters.Document{
		DocumentMeta: meta,
		Content:      content,
	}, nil
}
