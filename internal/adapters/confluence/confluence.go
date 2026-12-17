package confluence

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/user/kb/internal/adapters"
	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/store"
)

type confluenceSource struct {
	cfg    config.ConfluenceConfig
	space  string
	pageID string
	client *http.Client
}

// New creates a Confluence Source.
// pageID is optional; if set, only that page is scanned/loaded.
func New(cfg config.ConfluenceConfig, space, pageID string) adapters.Source {
	transport := http.DefaultTransport
	if cfg.TLSInsecureSkipVerify {
		transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		}
	}
	return &confluenceSource{
		cfg:    cfg,
		space:  space,
		pageID: pageID,
		client: &http.Client{Timeout: 30 * time.Second, Transport: transport},
	}
}

// ScopePrefix returns the document ID prefix for pruning.
func (c *confluenceSource) ScopePrefix() string {
	if c.pageID != "" {
		return fmt.Sprintf("confluence://%s/%s", c.space, c.pageID)
	}
	return fmt.Sprintf("confluence://%s/", c.space)
}

func (c *confluenceSource) Includes(id string) bool {
	if c.pageID != "" {
		return id == c.ScopePrefix()
	}
	return strings.HasPrefix(id, c.ScopePrefix())
}

func (c *confluenceSource) doRequest(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if c.cfg.PAT != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.PAT)
	} else {
		req.SetBasicAuth(c.cfg.Username, c.cfg.APIToken)
	}
	req.Header.Set("Accept", "application/json")
	for attempt := 0; ; attempt++ {
		resp, err := c.client.Do(req.Clone(ctx))
		if err != nil {
			return nil, err
		}
		if attempt >= 2 || resp.StatusCode != 429 && resp.StatusCode < 500 {
			return resp, nil
		}
		delay := (250 * time.Millisecond) << attempt
		if value := resp.Header.Get("Retry-After"); value != "" {
			if seconds, err := strconv.Atoi(value); err == nil {
				if seconds > 30 {
					return resp, nil
				}
				delay = time.Duration(seconds) * time.Second
			} else if when, err := http.ParseTime(value); err == nil {
				delay = time.Until(when)
				if delay > 30*time.Second {
					return resp, nil
				}
			}
		}
		resp.Body.Close()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// pageMeta is used for Scan — no body, just identity and version info.
// Handles both v1 (version.when) and v2 (version.createdAt) response shapes.
type pageMeta struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Version struct {
		Number    int    `json:"number"`
		CreatedAt string `json:"createdAt"` // v2
		When      string `json:"when"`      // v1
	} `json:"version"`
	Links struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

// versionTS returns whichever timestamp field is populated.
func (p pageMeta) versionTS() string {
	if p.Version.CreatedAt != "" {
		return p.Version.CreatedAt
	}
	return p.Version.When
}

type pagesMetaResponse struct {
	Results []pageMeta `json:"results"`
	Links   struct {
		Next string `json:"next"`
	} `json:"_links"`
}

// pageBody is used for Load — includes the storage body.
type pageBody struct {
	pageMeta
	Body struct {
		Storage struct {
			Value *string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
}

// isV1 returns true when the config requests the v1 REST API.
func (c *confluenceSource) isV1() bool {
	return c.cfg.APIVersion == "v1"
}

// scanURL returns the initial page-listing URL for Scan.
func (c *confluenceSource) scanURL() string {
	if c.pageID != "" {
		if c.isV1() {
			return fmt.Sprintf("%s/rest/api/content/%s?expand=version", c.cfg.BaseURL, c.pageID)
		}
		return fmt.Sprintf("%s/wiki/api/v2/pages/%s", c.cfg.BaseURL, c.pageID)
	}
	if c.isV1() {
		return fmt.Sprintf("%s/rest/api/space/%s/content/page?limit=50&expand=version", c.cfg.BaseURL, c.space)
	}
	return fmt.Sprintf("%s/wiki/api/v2/spaces/%s/pages?limit=50", c.cfg.BaseURL, c.space)
}

// loadURL returns the URL to fetch a page body by ID.
func (c *confluenceSource) loadURL(pageID string) string {
	if c.isV1() {
		return fmt.Sprintf("%s/rest/api/content/%s?expand=body.storage", c.cfg.BaseURL, pageID)
	}
	return fmt.Sprintf("%s/wiki/api/v2/pages/%s?body-format=storage", c.cfg.BaseURL, pageID)
}

// pageWebURL returns a browser-friendly URL for a page given its webui link fragment.
func (c *confluenceSource) pageWebURL(webuiFragment string) string {
	if c.isV1() {
		// v1 webui links are already absolute paths like /spaces/SPACE/pages/123/Title
		return c.cfg.BaseURL + webuiFragment
	}
	return c.cfg.BaseURL + "/wiki" + webuiFragment
}

// Scan fetches page metadata (no body) and streams DocumentMeta.
// ContentHash is computed from pageID + ":" + version timestamp —
// deterministic and changes only when the page is actually updated.
func (c *confluenceSource) Scan(ctx context.Context, visit func(adapters.DocumentMeta)) error {
	log := slog.Default()
	url := c.scanURL()
	visited := map[string]bool{}
	for url != "" {
		if visited[url] {
			return fmt.Errorf("cyclic Confluence pagination")
		}
		visited[url] = true
		resp, err := c.doRequest(ctx, url)
		if err != nil {
			return fmt.Errorf("list Confluence pages: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return fmt.Errorf("list Confluence pages: HTTP %d", resp.StatusCode)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
		resp.Body.Close()
		if len(body) > 16<<20 {
			return fmt.Errorf("listing exceeds 16 MiB")
		}
		if readErr != nil {
			return fmt.Errorf("read Confluence listing: %w", readErr)
		}

		var pr pagesMetaResponse
		if c.pageID != "" {
			var single pageMeta
			if err := json.Unmarshal(body, &single); err != nil {
				return fmt.Errorf("decode page %s: %w", c.pageID, err)
			}
			if single.ID != c.pageID {
				return fmt.Errorf("expected page %s, got %q", c.pageID, single.ID)
			}
			pr.Results = []pageMeta{single}
		} else {
			if err := json.Unmarshal(body, &pr); err != nil {
				return fmt.Errorf("decode Confluence listing: %w", err)
			}
			if pr.Results == nil {
				return fmt.Errorf("Confluence listing missing results")
			}
		}

		for _, page := range pr.Results {
			if err := ctx.Err(); err != nil {
				return err
			}
			if page.ID == "" {
				return fmt.Errorf("Confluence listing missing page ID")
			}
			ts := page.versionTS()
			log.Debug("scanned confluence page", "id", page.ID, "title", page.Title)
			meta := adapters.DocumentMeta{
				ID:          fmt.Sprintf("confluence://%s/%s", c.space, page.ID),
				Title:       page.Title,
				ContentHash: store.ContentHash(fmt.Sprintf("%s:%s:%d:%s", page.ID, ts, page.Version.Number, page.Title)),
				SourceType:  "confluence",
				Metadata: map[string]string{
					"url":        c.pageWebURL(page.Links.WebUI),
					"space":      c.space,
					"page_id":    page.ID,
					"updated_at": ts,
				},
				IngestedAt: time.Now().UTC(),
			}
			visit(meta)
		}

		if pr.Links.Next != "" && c.pageID == "" {
			url = c.cfg.BaseURL + pr.Links.Next
		} else {
			url = ""
		}
	}
	return ctx.Err()
}

// Load fetches the full page body and returns a Document with stripped HTML content.
// This is the expensive operation — only called when the hash has changed.
func (c *confluenceSource) Load(ctx context.Context, meta adapters.DocumentMeta) (adapters.Document, error) {
	log := slog.Default()
	// Extract page ID from the document ID: "confluence://SPACE/PAGEID"
	const idPrefix = "confluence://"
	tail := strings.TrimPrefix(meta.ID, idPrefix)
	slashIdx := strings.LastIndex(tail, "/")
	if slashIdx < 0 || slashIdx == len(tail)-1 {
		return adapters.Document{}, fmt.Errorf("malformed confluence document ID: %q", meta.ID)
	}
	pageID := tail[slashIdx+1:]

	url := c.loadURL(pageID)
	resp, err := c.doRequest(ctx, url)
	if err != nil {
		return adapters.Document{}, fmt.Errorf("fetch page %s: %w", pageID, err)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return adapters.Document{}, fmt.Errorf("fetch page %s: HTTP %d", pageID, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	resp.Body.Close()
	if len(body) > 16<<20 {
		return adapters.Document{}, fmt.Errorf("page response exceeds 16 MiB")
	}
	if err != nil {
		return adapters.Document{}, fmt.Errorf("read body for page %s: %w", pageID, err)
	}

	var page pageBody
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Document{}, fmt.Errorf("parse page %s: %w", pageID, err)
	}

	if page.Body.Storage.Value == nil || page.ID != "" && page.ID != pageID {
		return adapters.Document{}, fmt.Errorf("incomplete body for page %s", pageID)
	}
	content := stripHTML(*page.Body.Storage.Value)
	if content == "" && strings.TrimSpace(*page.Body.Storage.Value) != "" {
		return adapters.Document{}, fmt.Errorf("no extractable content on page %s", pageID)
	}
	log.Debug("loaded confluence page", "id", meta.ID, "content_len", len(content))

	return adapters.Document{
		DocumentMeta: meta,
		Content:      content,
	}, nil
}
