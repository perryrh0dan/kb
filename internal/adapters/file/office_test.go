package file

import (
	"archive/zip"
	"context"
	"os"
	"strings"
	"testing"
)

func TestOffice(t *testing.T) {
	for ext, entry := range map[string]string{"docx": "word/document.xml", "pptx": "ppt/slides/slide1.xml", "xlsx": "xl/worksheets/sheet1.xml"} {
		f, err := os.CreateTemp(t.TempDir(), "*."+ext)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		w, _ := z.Create(entry)
		w.Write([]byte(`<doc><p><t>Alpha &amp; Beta</t></p></doc>`))
		z.Close()
		f.Close()
		s, err := office(context.Background(), f.Name(), ext)
		if err != nil || !strings.Contains(s, "Alpha & Beta") {
			t.Fatal(ext, s, err)
		}
	}
}
