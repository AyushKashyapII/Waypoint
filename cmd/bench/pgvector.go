package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgvectorIndex benchmarks pgvector. The data and HNSW index are loaded
// beforehand by cmd/pgload; Build only checks the table and reads the
// recorded build time.
//
// Strategies map to pgvector settings:
//
//	default  hnsw.iterative_scan = off (pgvector's default)
//	relaxed  hnsw.iterative_scan = relaxed_order
//	strict   hnsw.iterative_scan = strict_order
//
// -ef sets hnsw.ef_search (pgvector's default is 40). For the iterative
// modes, hnsw.max_scan_tuples is set by -pg-max-scan-tuples.
type pgvectorIndex struct {
	dsn          string
	conns        int
	maxScan      int
	ef           int
	strategy     string
	label        string
	pool         *pgxpool.Pool
	buildSeconds float64
	btree        bool
}

func (p *pgvectorIndex) Name() string { return p.label }

func (p *pgvectorIndex) Params() map[string]any {
	m := map[string]any{"hnsw.ef_search": p.ef, "hnsw.iterative_scan": p.iterative(), "btree_indexes": p.btree, "M": 16, "efConstruction": 64}
	if p.strategy != "default" {
		m["hnsw.max_scan_tuples"] = p.maxScan
	}
	return m
}

func (p *pgvectorIndex) iterative() string {
	switch p.strategy {
	case "relaxed":
		return "relaxed_order"
	case "strict":
		return "strict_order"
	}
	return "off"
}

func (p *pgvectorIndex) BuildSeconds() (float64, bool) { return p.buildSeconds, true }

func (p *pgvectorIndex) Configure(ef int, strategy string) error {
	switch strategy {
	case "default", "relaxed", "strict":
	default:
		return fmt.Errorf("pgvector strategies are default, relaxed and strict, not %q", strategy)
	}
	p.ef, p.strategy = ef, strategy
	return p.connect()
}

func (p *pgvectorIndex) connect() error {
	if p.pool != nil {
		p.pool.Close()
	}
	cfg, err := pgxpool.ParseConfig(p.dsn)
	if err != nil {
		return err
	}
	cfg.MaxConns = int32(p.conns)
	cfg.MinConns = int32(p.conns)
	// Inline filters make every statement text distinct, so skip the
	// statement cache: one round trip per query with an unnamed statement.
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	settings := fmt.Sprintf("SET hnsw.ef_search = %d; SET hnsw.iterative_scan = %s; SET hnsw.max_scan_tuples = %d",
		p.ef, p.iterative(), p.maxScan)
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, settings)
		return err
	}
	p.pool, err = pgxpool.NewWithConfig(context.Background(), cfg)
	return err
}

func (p *pgvectorIndex) Build(vectors []float32, dim int, _ []dataset.Attributes) error {
	if err := p.connect(); err != nil {
		return err
	}
	ctx := context.Background()
	var n int
	if err := p.pool.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&n); err != nil {
		return fmt.Errorf("pgvector: %w (run: go run ./cmd/pgload)", err)
	}
	if n != len(vectors)/dim {
		return fmt.Errorf("pgvector: items has %d rows, dataset has %d", n, len(vectors)/dim)
	}
	if err := p.pool.QueryRow(ctx, "SELECT value FROM bench_meta WHERE key = 'hnsw_build_seconds'").Scan(&p.buildSeconds); err != nil {
		return err
	}
	var btrees int
	_ = p.pool.QueryRow(ctx, "SELECT count(*) FROM pg_indexes WHERE tablename = 'items' AND indexname IN ('items_tenant', 'items_price')").Scan(&btrees)
	p.btree = btrees == 2
	if p.btree {
		p.label = "pgvector-btree"
	}
	return nil
}

func (p *pgvectorIndex) Search(q []float32, k int, filter string) ([]int32, error) {
	var sb strings.Builder
	sb.Grow(len(q)*5 + 2)
	sb.WriteByte('[')
	for i, x := range q {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(x), 'f', -1, 32))
	}
	sb.WriteByte(']')
	sql := "SELECT id FROM items ORDER BY embedding <-> $1::vector LIMIT $2"
	if filter != "" {
		// Our filter syntax for these workloads ("tenant_id = 42",
		// "price < 10") is valid SQL; inputs come from the benchmark, not
		// from users.
		sql = "SELECT id FROM items WHERE " + filter + " ORDER BY embedding <-> $1::vector LIMIT $2"
	}
	rows, err := p.pool.Query(context.Background(), sql, sb.String(), k)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	return ids, err
}
