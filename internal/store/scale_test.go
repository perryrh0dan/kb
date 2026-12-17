package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkBinaryScale(b *testing.B) {
	db, err := OpenWithOptions(filepath.Join(b.TempDir(), "scale.db"), 1024, "fixture", true)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	sqlDB := db.(*sqliteStore).db
	bits := make([]byte, 128)
	bits[0] = 1
	for i := 0; i < 1000000; i += 10000 {
		if _, err := sqlDB.Exec(`WITH RECURSIVE seq(x) AS (VALUES(?) UNION ALL SELECT x+1 FROM seq WHERE x<?) INSERT INTO chunk_bits(chunk_id,source_type,bits) SELECT cast(x as text),'file',vec_bit(?) FROM seq`, i, i+9999, bits); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		var n int
		if err := sqlDB.QueryRow(`SELECT count(*) FROM chunk_bits WHERE bits MATCH vec_bit(?) AND k=400`, bits).Scan(&n); err != nil || n != 400 {
			b.Fatal(n, err)
		}
	}
}

// Opt-in: writes ~4 GB of deterministic synthetic vector data. Measures the
// vector scan alone, without provider, document joins, or quality claims.
func BenchmarkVectorScale(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "scale.db"), 1024, "fixture")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	db := s.(*sqliteStore).db
	prev := 0
	for _, n := range []int{100000, 500000, 1000000} {
		v := make([]byte, 4096)
		v[2] = 128
		v[3] = 63
		for i := prev; i < n; i += 10000 {
			_, err = db.Exec(`WITH RECURSIVE seq(x) AS (VALUES(?) UNION ALL SELECT x+1 FROM seq WHERE x<?) INSERT INTO chunk_vectors(chunk_id,source_type,embedding) SELECT cast(x as text),'file',? FROM seq`, i, i+9999, v)
			if err != nil {
				b.Fatal(err)
			}
		}
		prev = n
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				var count int
				err := db.QueryRowContext(ctx, `SELECT count(*) FROM chunk_vectors WHERE embedding MATCH ? AND k=50`, v).Scan(&count)
				cancel()
				if err != nil || count != 50 {
					b.Fatal(count, err)
				}
			}
		})
	}
}
