package cmd

import (
	"fmt"
	"math"
	"os"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/search"
	"github.com/user/kb/internal/store"
	"gopkg.in/yaml.v3"
)

type judgment struct {
	Query    string   `yaml:"query"`
	Expected []string `yaml:"expected"`
}
type metrics struct{ Recall5, Recall10, MRR, NDCG float64 }

// Judge at document level. Repeated overlapping chunks cannot earn extra credit.
func score(hits []store.SearchResult, expected []string) metrics {
	wanted := map[string]bool{}
	for _, id := range expected {
		wanted[id] = true
	}
	n := len(wanted)
	var m metrics
	var ideal float64
	for i := 0; i < min(10, n); i++ {
		ideal += 1 / math.Log2(float64(i+2))
	}
	for i, h := range hits[:min(10, len(hits))] {
		if !wanted[h.Document.ID] {
			continue
		}
		delete(wanted, h.Document.ID)
		if i < 5 {
			m.Recall5 += 1 / float64(n)
		}
		m.Recall10 += 1 / float64(n)
		if m.MRR == 0 {
			m.MRR = 1 / float64(i+1)
		}
		m.NDCG += 1 / math.Log2(float64(i+2)) / ideal
	}
	return m
}
func init() {
	var dataset, mode string
	cmd := &cobra.Command{Use: "evaluate --dataset file.yaml", Short: "Evaluate ranked document IDs against labeled queries", RunE: func(cmd *cobra.Command, _ []string) error {
		b, err := os.ReadFile(dataset)
		if err != nil {
			return err
		}
		var data struct {
			Queries []judgment `yaml:"queries"`
		}
		if err := yaml.Unmarshal(b, &data); err != nil {
			return err
		}
		if len(data.Queries) == 0 {
			return fmt.Errorf("empty evaluation set")
		}
		db, err := openStore()
		if err != nil {
			return err
		}
		defer db.Close()
		s := retrieval(db)
		var total metrics
		for _, j := range data.Queries {
			if len(j.Expected) == 0 {
				return fmt.Errorf("missing expected IDs for %q", j.Query)
			}
			r, err := s.Query(cmd.Context(), j.Query, search.Options{Mode: mode, Limit: 10})
			if err != nil {
				return err
			}
			if r.Degraded {
				return fmt.Errorf("embeddings unavailable; use --mode keyword for lexical evaluation")
			}
			m := score(r.Hits, j.Expected)
			total.Recall5 += m.Recall5
			total.Recall10 += m.Recall10
			total.MRR += m.MRR
			total.NDCG += m.NDCG
		}
		n := float64(len(data.Queries))
		fmt.Printf("mode=%s queries=%d recall@5=%.4f recall@10=%.4f mrr@10=%.4f ndcg@10=%.4f\n", mode, len(data.Queries), total.Recall5/n, total.Recall10/n, total.MRR/n, total.NDCG/n)
		return nil
	}}
	cmd.Flags().StringVar(&dataset, "dataset", "", "YAML judgments")
	cmd.MarkFlagRequired("dataset")
	cmd.Flags().StringVar(&mode, "mode", "hybrid", "hybrid, keyword or vector")
	rootCmd.AddCommand(cmd)
}
