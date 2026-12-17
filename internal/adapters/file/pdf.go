package file

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gen2brain/go-fitz"
	"github.com/user/kb/internal/adapters"
)

// errNoContent is returned when a PDF has no text and no visual content was extracted.
var errNoContent = errors.New("pdf contains no extractable content")

// extractPDFContent extracts text from all pages of a PDF.
// If opts.Vision is non-nil and VisionConfig.Enabled is true, pages that contain
// at least one embedded image meeting the minimum size threshold are rendered as a
// full-page PNG and sent to GPT-4o Vision. The visual description is appended to
// the page text before chunking.
// Returns errNoContent if the PDF yields no content at all.
func extractPDFContent(ctx context.Context, path string, opts Options) (string, error) {
	log := slog.Default()

	doc, err := fitz.New(path)
	if err != nil {
		if errors.Is(err, fitz.ErrNeedsPassword) {
			return "", fmt.Errorf("pdf is password-protected: %w", err)
		}
		return "", fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()

	visionEnabled := opts.Vision != nil && opts.Vision.Config.Enabled && opts.Vision.Client != nil

	if doc.NumPage() > 10000 {
		return "", fmt.Errorf("PDF exceeds 10000 pages")
	}
	pages := make([]string, doc.NumPage())
	size := 0

	for n := 0; n < doc.NumPage(); n++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var pageBuilder strings.Builder

		// --- Text extraction ---
		text, err := doc.Text(n)
		if err != nil {
			return "", fmt.Errorf("PDF page %d: %w", n+1, err)
		} else {
			text = strings.TrimSpace(text)
			if text != "" {
				pageBuilder.WriteString(strings.ReplaceAll(strings.ReplaceAll(text, "\f", "\n"), "\u00ad\n", ""))
			}
		}

		// --- Vision: render page if it contains meaningful images ---
		if visionEnabled {
			svg, err := doc.SVG(n)
			if err != nil {
				return "", fmt.Errorf("PDF page %d SVG: %w", n+1, err)
			} else if pageHasMeaningfulImages(svg) {
				log.Debug("page has meaningful images, rendering for vision", "path", path, "page", n)

				bounds, err := doc.Bound(n)
				if err != nil {
					return "", err
				}
				scale := opts.Vision.Config.DPI / 72
				if float64(bounds.Dx())*float64(bounds.Dy())*scale*scale > 16000000 {
					return "", fmt.Errorf("page %d exceeds 16 megapixels; reduce vision.dpi", n+1)
				}
				pngBytes, err := renderPageAsPNG(doc, n, opts.Vision.Config.DPI)
				if err != nil {
					return "", fmt.Errorf("render page %d: %w", n+1, err)
				} else {
					summary, err := describeVisuals(ctx, opts.Vision.Client, opts.Vision.Config.Model, pngBytes, text == "")
					if err != nil {
						return "", fmt.Errorf("vision page %d: %w", n+1, err)
					} else if summary != "" {
						if pageBuilder.Len() > 0 {
							pageBuilder.WriteString("\n\n")
						}
						pageBuilder.WriteString("[Visual content: ")
						pageBuilder.WriteString(summary)
						pageBuilder.WriteString("]")
						log.Debug("appended vision summary to pdf page", "path", path, "page", n)
					}
				}
			}
		}

		pages[n] = pageBuilder.String()
		size += len(pages[n])
		if size > adapters.MaxTextBytes {
			return "", fmt.Errorf("PDF extracted text too large")
		}
	}

	body := strings.Join(pages, "\f")
	if strings.TrimSpace(body) == "" {
		return "", errNoContent
	}
	return body, nil
}
