package chunker

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tiktoken-go/tokenizer"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	astx "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// CL100K's vocabulary is compiled into the binary, including for offline MCP.
var enc = func() tokenizer.Codec {
	c, err := tokenizer.Get(tokenizer.Cl100kBase)
	if err != nil {
		panic(err)
	}
	return c
}()

type Chunker struct{ ChunkSize, ChunkOverlap int }

const MaxChunks = 4096

type Piece struct {
	Text    string
	Overlap int
}

func New(size, overlap int) *Chunker { return &Chunker{size, overlap} }
func Count(s string) int {
	n, err := enc.Count(s)
	if err != nil {
		return len(s)
	}
	return n
}
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	_, tokens, err := enc.Encode(s)
	if err != nil {
		return ""
	}
	if len(tokens) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(tokens[n][0]) {
		n--
	}
	return strings.Join(tokens[:n], "")
}

// Split slices the original bytes. Prefer paragraph/line boundaries in the
// latter half of a window and never split a UTF-8 sequence.
func (c *Chunker) Split(s string) ([]string, error) {
	pieces, err := c.Pieces(s)
	if err != nil {
		return nil, err
	}
	var parts []string
	for _, p := range pieces {
		parts = append(parts, p.Text)
	}
	return parts, nil
}

func (c *Chunker) Pieces(s string) ([]Piece, error) {
	if c.ChunkSize < 1 || c.ChunkOverlap < 0 || c.ChunkOverlap >= c.ChunkSize {
		return nil, fmt.Errorf("invalid chunk budget")
	}
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("expected UTF-8 text")
	}
	_, tokens, err := enc.Encode(s)
	if err != nil {
		return nil, err
	}
	var parts []Piece
	overlap := 0
	for start := 0; start < len(tokens); {
		if len(parts) >= MaxChunks {
			return nil, fmt.Errorf("exceeds %d chunks; split document or reduce overlap", MaxChunks)
		}
		end := min(len(tokens), start+c.ChunkSize)
		if end < len(tokens) {
			for _, sep := range []string{"\n\n", "\n", ". "} {
				found := false
				for i := end; i > start+max(c.ChunkSize/2, c.ChunkOverlap); i-- {
					if strings.HasSuffix(tokens[i-1], sep) || sep == ". " && strings.HasSuffix(tokens[i-1], ".") {
						end = i
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
		var piece string
		for end > start {
			if end == len(tokens) || utf8.RuneStart(tokens[end][0]) {
				piece = strings.Join(tokens[start:end], "")
				if Count(piece) <= c.ChunkSize {
					break
				}
			}
			end--
		}
		if end == start {
			return nil, fmt.Errorf("chunk budget too small for Unicode character")
		}
		parts = append(parts, Piece{piece, overlap})
		if end == len(tokens) {
			break
		}
		start = max(start+1, end-c.ChunkOverlap)
		for start < end && !utf8.RuneStart(tokens[start][0]) {
			start++
		}
		overlap = 0
		for _, token := range tokens[start:end] {
			overlap += len(token)
		}
	}
	return parts, nil
}

type Block struct {
	Heading, Body string
	Page          int
}

// Blocks retains source Markdown, using the AST to avoid headings inside code.
func Blocks(body string, markdown, paged bool) []Block {
	var out []Block
	pages := []string{body}
	if paged {
		pages = strings.Split(body, "\f")
	}
	for i, page := range pages {
		number := 0
		if paged {
			number = i + 1
		}
		if !markdown {
			out = append(out, Block{Body: page, Page: number})
			continue
		}
		src := []byte(page)
		root := goldmark.New(goldmark.WithExtensions(extension.Table)).Parser().Parse(text.NewReader(src))
		start := 0
		var path [6]string
		emit := func(end int) {
			if end > start {
				var titles []string
				for _, title := range path {
					if title != "" {
						titles = append(titles, title)
					}
				}
				out = append(out, Block{strings.Join(titles, " > "), page[start:end], number})
			}
			start = end
		}
		isolate := false
		for n := root.FirstChild(); n != nil; n = n.NextSibling() {
			protect := n.Kind() == ast.KindFencedCodeBlock || n.Kind() == ast.KindCodeBlock || n.Kind() == astx.KindTable
			if protect || isolate {
				first := n
				for first != nil && first.Type() == ast.TypeBlock && first.Lines().Len() == 0 {
					first = first.FirstChild()
				}
				if first != nil && first.Type() == ast.TypeBlock && first.Lines().Len() > 0 {
					pos := strings.LastIndexByte(page[:first.Lines().At(0).Start], '\n') + 1
					if n.Kind() == ast.KindFencedCodeBlock && pos > 0 {
						pos = strings.LastIndexByte(page[:pos-1], '\n') + 1
					}
					if pos > start {
						emit(pos)
					}
				}
			}
			isolate = protect
			h, ok := n.(*ast.Heading)
			if !ok || h.Lines().Len() == 0 {
				continue
			}
			pos := h.Lines().At(0).Start
			emit(strings.LastIndexByte(page[:pos], '\n') + 1)
			clear(path[h.Level-1:])
			path[h.Level-1] = strings.TrimSpace(string(h.Lines().Value(src)))
		}
		emit(len(page))
	}
	return out
}
