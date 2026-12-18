// Command pgload loads SIFT1M and the multi-tenant labels into a pgvector
// table and builds its HNSW index with the same parameters as ours, timing
// each step. The timings are stored in the bench_meta table so the benchmark
// can report pgvector's build time.
//
//	go run ./cmd/pgload                # load + HNSW index
//	go run ./cmd/pgload -btree         # also add btree indexes on tenant_id and price
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
	"github.com/jackc/pgx/v5"
)

func main() {
	dsn := flag.String("dsn", "postgres://postgres:bench@localhost:5433/bench", "Postgres connection string")
	siftDir := flag.String("sift-dir", "data/sift", "SIFT1M directory")
	mtDir := flag.String("mt-dir", "data/multitenant", "gendata output directory")
	m := flag.Int("m", 16, "HNSW m")
	efc := flag.Int("efc", 64, "HNSW ef_construction")
	btree := flag.Bool("btree", false, "only create btree indexes on tenant_id and price (table must exist)")
	dropBtree := flag.Bool("drop-btree", false, "only drop the btree indexes")
	flag.Parse()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, *dsn)
	if err != nil {
		fail(err)
	}
	defer conn.Close(ctx)

	switch {
	case *btree:
		fail(timed(ctx, conn, "btree_seconds", "CREATE INDEX IF NOT EXISTS items_tenant ON items (tenant_id); CREATE INDEX IF NOT EXISTS items_price ON items (price); ANALYZE items"))
		return
	case *dropBtree:
		_, err := conn.Exec(ctx, "DROP INDEX IF EXISTS items_tenant; DROP INDEX IF EXISTS items_price; ANALYZE items")
		fail(err)
		return
	}

	base, dim, err := dataset.ReadFvecsFile(filepath.Join(*siftDir, "sift_base.fvecs"))
	if err != nil {
		fail(err)
	}
	attrs, err := dataset.ReadAttributesFile(filepath.Join(*mtDir, dataset.AttributesFile))
	if err != nil {
		fail(err)
	}
	n := len(base) / dim
	if len(attrs) != n {
		fail(fmt.Errorf("attributes.csv has %d rows, base has %d", len(attrs), n))
	}

	_, err = conn.Exec(ctx, fmt.Sprintf(`
		CREATE EXTENSION IF NOT EXISTS vector;
		DROP TABLE IF EXISTS items;
		CREATE TABLE IF NOT EXISTS bench_meta (key text PRIMARY KEY, value double precision);
		CREATE TABLE items (
			id        integer PRIMARY KEY,
			tenant_id integer NOT NULL,
			category  text NOT NULL,
			price     double precision NOT NULL,
			embedding vector(%d) NOT NULL
		)`, dim))
	if err != nil {
		fail(err)
	}

	// COPY in text format, streamed through a pipe.
	start := time.Now()
	pr, pw := io.Pipe()
	go func() {
		bw := bufio.NewWriterSize(pw, 1<<20)
		buf := make([]byte, 0, 2048)
		for r := range n {
			a := attrs[r]
			buf = strconv.AppendInt(buf[:0], int64(r), 10)
			buf = append(buf, '\t')
			buf = strconv.AppendInt(buf, int64(a.TenantID), 10)
			buf = append(buf, '\t')
			buf = append(buf, a.Category...)
			buf = append(buf, '\t')
			buf = strconv.AppendFloat(buf, a.Price, 'f', -1, 64)
			buf = append(buf, '\t', '[')
			for i, x := range base[r*dim : (r+1)*dim] {
				if i > 0 {
					buf = append(buf, ',')
				}
				buf = strconv.AppendFloat(buf, float64(x), 'f', -1, 32)
			}
			buf = append(buf, ']', '\n')
			if _, err := bw.Write(buf); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(bw.Flush())
	}()
	if _, err := conn.PgConn().CopyFrom(ctx, pr, "COPY items (id, tenant_id, category, price, embedding) FROM STDIN"); err != nil {
		fail(err)
	}
	load := time.Since(start).Seconds()
	fmt.Printf("loaded %d rows in %.1fs\n", n, load)
	setMeta(ctx, conn, "load_seconds", load)

	fail(timed(ctx, conn, "hnsw_build_seconds",
		fmt.Sprintf("CREATE INDEX items_hnsw ON items USING hnsw (embedding vector_l2_ops) WITH (m = %d, ef_construction = %d)", *m, *efc)))
	fail(timed(ctx, conn, "analyze_seconds", "VACUUM ANALYZE items"))

	var size int64
	if err := conn.QueryRow(ctx, "SELECT pg_relation_size('items_hnsw')").Scan(&size); err == nil {
		setMeta(ctx, conn, "hnsw_index_bytes", float64(size))
		fmt.Printf("HNSW index size: %d MB\n", size>>20)
	}
	setMeta(ctx, conn, "hnsw_m", float64(*m))
	setMeta(ctx, conn, "hnsw_ef_construction", float64(*efc))
}

func timed(ctx context.Context, conn *pgx.Conn, key, sql string) error {
	start := time.Now()
	if _, err := conn.Exec(ctx, sql); err != nil {
		return err
	}
	secs := time.Since(start).Seconds()
	fmt.Printf("%s: %.1fs\n", key, secs)
	setMeta(ctx, conn, key, secs)
	return nil
}

func setMeta(ctx context.Context, conn *pgx.Conn, key string, v float64) {
	_, _ = conn.Exec(ctx, "INSERT INTO bench_meta (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value", key, v)
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "pgload:", err)
		os.Exit(1)
	}
}
