package cmd

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/search"
)

var (
	flagBenchmarkIterations int
	flagBenchmarkLimit      int
	flagBenchmarkMinScore   float64
	flagBenchmarkSource     string
	benchMode               string
)

var benchmarkCmd = &cobra.Command{
	Use:   "benchmark <query>",
	Short: "Measure retrieval with a warm query cache",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runBenchmark,
}

func init() {
	benchmarkCmd.Flags().StringVar(&benchMode, "mode", "hybrid", "hybrid, keyword or vector")
	benchmarkCmd.Flags().IntVar(&flagBenchmarkIterations, "iterations", 20, "number of local search iterations")
	benchmarkCmd.Flags().IntVar(&flagBenchmarkLimit, "limit", 10, "number of results per search")
	benchmarkCmd.Flags().Float64Var(&flagBenchmarkMinScore, "min-score", 0, "minimum similarity score (0-1)")
	benchmarkCmd.Flags().StringVar(&flagBenchmarkSource, "source", "", "filter by source type: file|confluence")
}

func runBenchmark(cmd *cobra.Command, args []string) error {
	if flagBenchmarkIterations < 1 || flagBenchmarkLimit < 1 {
		return fmt.Errorf("iterations and limit must be positive")
	}

	st, err := openStore()
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	s := retrieval(st)
	s.Rerank.URL = ""
	o := search.Options{Limit: flagBenchmarkLimit, Mode: benchMode, Source: flagBenchmarkSource, MinScore: flagBenchmarkMinScore}
	query := strings.Join(args, " ")
	embedStart := time.Now()
	first, err := s.Query(cmd.Context(), query, o)
	if err != nil {
		return err
	}
	if first.Degraded {
		o.Mode = "keyword"
	}
	embedDuration := time.Since(embedStart)
	var timings []time.Duration
	var total time.Duration
	resultCount := 0
	for i := 0; i < flagBenchmarkIterations; i++ {
		start := time.Now()
		results, err := s.Query(cmd.Context(), query, o)
		d := time.Since(start)
		timings = append(timings, d)
		total += d
		if err != nil {
			return fmt.Errorf("search iteration %d: %w", i+1, err)
		}
		resultCount = len(results.Hits)
	}

	slices.Sort(timings)
	fmt.Printf("mode=%s degraded=%t cold=%s p50=%s p95=%s\n", first.Mode, first.Degraded, embedDuration, timings[(len(timings)-1)/2], timings[(len(timings)*95-1)/100])
	fmt.Printf("iterations=%d limit=%d source=%q results=%d\n", flagBenchmarkIterations, flagBenchmarkLimit, flagBenchmarkSource, resultCount)
	fmt.Printf("search_total=%s average=%s\n", total.Round(time.Millisecond), (total / time.Duration(flagBenchmarkIterations)).Round(time.Microsecond))
	return nil
}
