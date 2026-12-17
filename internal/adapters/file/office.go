package file

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Read document text, slide text and cached spreadsheet values directly from OOXML.
func office(ctx context.Context, path, ext string) (string, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer z.Close()
	prefix := map[string]string{"docx": "word/document", "pptx": "ppt/slides/slide", "xlsx": "xl/worksheets/sheet"}[ext]
	var files []*zip.File
	var shared []string
	remaining := int64(64 << 20)
	for _, f := range z.File {
		if f.Name != "xl/sharedStrings.xml" && !(strings.HasPrefix(f.Name, prefix) && strings.HasSuffix(f.Name, ".xml")) {
			continue
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return "", fmt.Errorf("Office XML exceeds 64 MiB")
		}
		remaining -= int64(f.UncompressedSize64)
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := files[i].Name, files[j].Name
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	var out strings.Builder
	var item strings.Builder
	for _, f := range files {
		dict := f.Name == "xl/sharedStrings.xml"
		if !dict && ext != "docx" {
			if out.Len() > 0 {
				out.WriteString("\f")
			}
			out.WriteString(strings.TrimSuffix(filepath.Base(f.Name), ".xml") + "\n")
		}
		in, err := f.Open()
		if err != nil {
			return "", err
		}
		err = func() error {
			defer in.Close()
			d := xml.NewDecoder(in)
			isRef := false
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				tok, err := d.Token()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				switch node := tok.(type) {
				case xml.StartElement:
					switch node.Name.Local {
					case "c":
						isRef = false
						for _, a := range node.Attr {
							if a.Name.Local == "t" && a.Value == "s" {
								isRef = true
							}
						}
					case "t", "v":
						var s string
						if err := d.DecodeElement(&s, &node); err != nil {
							return err
						}
						if dict {
							item.WriteString(s)
							continue
						}
						if isRef {
							idx, err := strconv.Atoi(s)
							if err != nil || idx < 0 || idx >= len(shared) {
								return fmt.Errorf("bad shared string reference")
							}
							s = shared[idx]
						}
						if out.Len()+len(s) > 64<<20 {
							return fmt.Errorf("Office text exceeds 64 MiB")
						}
						out.WriteString(s)
					case "tab":
						out.WriteByte('\t')
					case "br":
						out.WriteByte('\n')
					}
				case xml.EndElement:
					switch node.Name.Local {
					case "si":
						shared = append(shared, item.String())
						item.Reset()
					case "p", "row", "tr":
						out.WriteByte('\n')
					case "c", "tc":
						out.WriteByte('\t')
					}
				}
			}
		}()
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", fmt.Errorf("%s: no extractable text", path)
	}
	return out.String(), nil
}
