package search

import (
	"context"
	"github.com/user/kb/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRerankPermutation(t *testing.T) {
	for _, second := range []string{"0", "1"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"results":[{"index":1},{"index":`+second+`}]}`)
		}))
		s := New(nil, nil)
		s.Rerank.URL = srv.URL
		out, err := s.rerank(context.Background(), "query", []store.SearchResult{{Score: .1}, {Score: .2}})
		srv.Close()
		if second == "0" && (err != nil || out[0].Score != .2) {
			t.Fatal(out, err)
		}
		if second == "1" && err == nil {
			t.Fatal("accepted duplicate index")
		}
	}
}
