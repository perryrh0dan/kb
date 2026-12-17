package mcp

import (
	"sort"
	"strings"

	"github.com/user/kb/internal/store"
)

// reconstructContent joins chunk content while removing the token overlap
// introduced by the chunker between adjacent chunks.
func reconstructContent(chunks []store.Chunk) string {
	if len(chunks) == 0 {
		return ""
	}

	ordered := append([]store.Chunk(nil), chunks...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].ChunkIndex < ordered[j].ChunkIndex
	})

	var result strings.Builder
	result.WriteString(ordered[0].Content)
	for i, chunk := range ordered[1:] {
		prev := result.String()
		next := chunk.Content
		if chunk.Page != ordered[i].Page || chunk.Section != ordered[i].Section {
			if !strings.HasSuffix(prev, "\n") {
				result.WriteByte('\n')
			}
			result.WriteString(next)
			continue
		}
		if chunk.InputHash != "" {
			result.WriteString(next[min(chunk.Overlap, len(next)):])
			continue
		}
		match := 0
		for n := min(len(prev), len(next)); n >= 2; n-- {
			if strings.HasSuffix(prev, next[:n]) {
				match = n
				break
			}
		}
		if match == 0 && !strings.HasSuffix(result.String(), "\n") && !strings.HasSuffix(prev, " ") && !strings.HasPrefix(next, " ") {
			result.WriteString(" ")
		}
		result.WriteString(next[match:])
	}
	return result.String()
}
