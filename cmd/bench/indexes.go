package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/bench"
	"github.com/AyushKashyapII/Waypoint/internal/dataset"
	"github.com/AyushKashyapII/Waypoint/internal/distance"
	wfilter "github.com/AyushKashyapII/Waypoint/internal/filter"
	"github.com/AyushKashyapII/Waypoint/internal/flat"
	"github.com/AyushKashyapII/Waypoint/internal/hnsw"
	"github.com/AyushKashyapII/Waypoint/internal/planner"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/AyushKashyapII/Waypoint/internal/vectorstore"
	"github.com/AyushKashyapII/Waypoint/pkg/collection"
)

// flatIndex is the Phase 1 baseline: exact brute force over every row.
// With a filter it is the naive baseline: it still computes all distances
// and checks the filter row by row (no metadata index), so its cost does not
// depend on selectivity.
type flatIndex struct {
	store *vectorstore.Store
	s     *flat.Searcher
	attrs []dataset.Attributes
}

func (f *flatIndex) Name() string           { return "flat" }
func (f *flatIndex) Params() map[string]any { return map[string]any{"metric": "l2"} }

func (f *flatIndex) Build(vectors []float32, dim int, attrs []dataset.Attributes) error {
	f.attrs = attrs
	n := len(vectors) / dim
	f.store = vectorstore.New(dim)
	f.store.Reserve(n)
	for r := range n {
		if _, err := f.store.Add(uint64(r), vectors[r*dim:(r+1)*dim]); err != nil {
			return err
		}
	}
	f.s = &flat.Searcher{Data: f.store.Data(), Dim: dim, Dist: distance.L2Sq}
	return nil
}

func (f *flatIndex) Search(q []float32, k int, filter string) ([]int32, error) {
	var items []topk.Item
	if filter == "" {
		items, _ = f.s.SearchAll(q, k)
	} else {
		var err error
		if items, err = f.searchFiltered(q, k, filter); err != nil {
			return nil, err
		}
	}
	ids := make([]int32, len(items))
	for i, it := range items {
		ids[i] = int32(f.store.ID(it.ID))
	}
	return ids, nil
}

// searchFiltered scans every row in order. The filter is checked only for rows
// close enough to enter the top k, which is what a hand-written loop would do.
func (f *flatIndex) searchFiltered(q []float32, k int, expr string) ([]topk.Item, error) {
	if f.attrs == nil {
		return nil, fmt.Errorf("flat index: this workload has no attributes")
	}
	node, err := wfilter.Parse(expr)
	if err != nil {
		return nil, err
	}
	c := topk.NewCollector(k)
	dim, data := f.s.Dim, f.s.Data
	for r := range len(f.attrs) {
		d := distance.L2Sq(q, data[r*dim:(r+1)*dim])
		if d > c.Worst() {
			continue
		}
		a := &f.attrs[r]
		if wfilter.Match(node, func(field string) wfilter.Value {
			switch field {
			case "tenant_id":
				return wfilter.Value{Kind: wfilter.Int, I: int64(a.TenantID)}
			case "category":
				return wfilter.Value{Kind: wfilter.String, S: a.Category}
			case "price":
				return wfilter.Value{Kind: wfilter.Float, F: a.Price}
			}
			return wfilter.Value{}
		}) {
			c.Push(uint32(r), d)
		}
	}
	return c.Sorted(), nil
}

var _ bench.Index = (*flatIndex)(nil)

func newIndex(o options) (bench.Index, error) {
	switch o.index {
	case "dummy":
		return &bench.DummyIndex{}, nil
	case "flat":
		return &flatIndex{}, nil
	case "pgvector":
		return &pgvectorIndex{dsn: o.pgDSN, conns: o.concurrency, maxScan: o.pgMaxScan, ef: o.efs[0], strategy: o.strategies[0], label: "pgvector"}, nil
	case "collection":
		return &collectionIndex{m: o.m, efc: o.efc, cacheDir: o.graphCache, ef: o.efs[0], strategy: o.strategies[0]}, nil
	case "hnsw":
		return &hnswIndex{cfg: hnsw.Config{M: o.m, EfConstruction: o.efc, Seed: 1}, cacheDir: o.graphCache, ef: o.efs[0]}, nil
	}
	return nil, fmt.Errorf("unknown index %q", o.index)
}

// hnswIndex is the Phase 2 index: a raw HNSW graph, unfiltered search only.
type hnswIndex struct {
	cfg      hnsw.Config
	cacheDir string
	ef       int

	store     *vectorstore.Store
	g         *hnsw.Graph
	buildSecs float64
	cached    bool
}

func (h *hnswIndex) Name() string { return "hnsw" }
func (h *hnswIndex) Params() map[string]any {
	return map[string]any{"M": h.cfg.M, "efConstruction": h.cfg.EfConstruction, "efSearch": h.ef}
}

func (h *hnswIndex) Configure(ef int, strategy string) error {
	if strategy != "auto" {
		return fmt.Errorf("hnsw index has no strategies")
	}
	h.ef = ef
	return nil
}

func (h *hnswIndex) BuildSeconds() (float64, bool) { return h.buildSecs, h.cached }

func (h *hnswIndex) Build(vectors []float32, dim int, _ []dataset.Attributes) error {
	n := len(vectors) / dim
	h.store = vectorstore.New(dim)
	h.store.Reserve(n)
	for r := range n {
		if _, err := h.store.Add(uint64(r), vectors[r*dim:(r+1)*dim]); err != nil {
			return err
		}
	}
	h.g = hnsw.New(h.cfg, h.store, distance.L2Sq)
	var err error
	h.buildSecs, h.cached, err = buildOrLoadGraph(h.g, h.cacheDir, n, func() {
		h.g.InsertRange(0, n, 0, progress(n))
	})
	return err
}

func (h *hnswIndex) Search(q []float32, k int, filter string) ([]int32, error) {
	if filter != "" {
		return nil, fmt.Errorf("hnsw index: filters not supported (use -index collection)")
	}
	items, _ := h.g.Search(q, k, h.ef, nil, 0)
	ids := make([]int32, len(items))
	for i, it := range items {
		ids[i] = int32(h.store.ID(it.ID))
	}
	return ids, nil
}

// progress prints build progress every 10%.
func progress(n int) func(int) {
	start := time.Now()
	last := 0
	var mu sync.Mutex
	return func(done int) {
		mu.Lock()
		defer mu.Unlock()
		if pct := done * 10 / n; pct > last {
			last = pct
			fmt.Printf("  %d%% (%d rows, %v)\n", pct*10, done, time.Since(start).Round(time.Second))
		}
	}
}

// buildOrLoadGraph loads g from the cache file for (n, M, efConstruction) if
// it exists; otherwise it calls build, times it, and saves the graph. It
// returns the (original) build time and whether the graph came from cache.
// graphFile is what buildOrLoadGraph needs from a graph.
type graphFile interface {
	Config() hnsw.Config
	io.WriterTo
	io.ReaderFrom
}

func buildOrLoadGraph(g graphFile, dir string, n int, build func()) (float64, bool, error) {
	cfg := g.Config()
	name := fmt.Sprintf("sift%d_M%d_efc%d", n, cfg.M, cfg.EfConstruction)
	graphPath := filepath.Join(dir, name+".hnsw")
	metaPath := filepath.Join(dir, name+".json")

	if dir != "" {
		if meta, err := os.ReadFile(metaPath); err == nil {
			var m struct {
				BuildSeconds float64 `json:"build_seconds"`
			}
			f, ferr := os.Open(graphPath)
			if json.Unmarshal(meta, &m) == nil && ferr == nil {
				_, err := g.ReadFrom(f)
				f.Close()
				if err == nil {
					return m.BuildSeconds, true, nil
				}
				fmt.Println("  ignoring graph cache:", err)
			}
		}
	}

	start := time.Now()
	build()
	secs := time.Since(start).Seconds()
	if dir == "" {
		return secs, false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return secs, false, err
	}
	f, err := os.Create(graphPath)
	if err != nil {
		return secs, false, err
	}
	if _, err := g.WriteTo(f); err != nil {
		f.Close()
		return secs, false, err
	}
	if err := f.Close(); err != nil {
		return secs, false, err
	}
	meta, _ := json.Marshal(map[string]any{"build_seconds": secs, "M": cfg.M, "efConstruction": cfg.EfConstruction, "rows": n})
	return secs, false, os.WriteFile(metaPath, meta, 0o644)
}

// collectionIndex benchmarks the full database (pkg/collection): filter
// parsing and evaluation, planning and execution all count in the latency.
type collectionIndex struct {
	m, efc   int
	cacheDir string
	ef       int
	strategy string

	c         *collection.Collection
	buildSecs float64
	cached    bool

	mu     sync.Mutex
	counts map[string]int
}

func (ci *collectionIndex) Name() string { return "collection" }
func (ci *collectionIndex) Params() map[string]any {
	return map[string]any{"M": ci.m, "efConstruction": ci.efc, "efSearch": ci.ef, "strategy": ci.strategy}
}

func (ci *collectionIndex) Configure(ef int, strategy string) error {
	if _, _, err := planner.Parse(strategy); err != nil {
		return err
	}
	ci.ef, ci.strategy = ef, strategy
	return nil
}

func (ci *collectionIndex) BuildSeconds() (float64, bool) { return ci.buildSecs, ci.cached }

func (ci *collectionIndex) TakeStrategyCounts() map[string]int {
	ci.mu.Lock()
	defer ci.mu.Unlock()
	out := ci.counts
	ci.counts = map[string]int{}
	return out
}

func (ci *collectionIndex) Build(vectors []float32, dim int, attrs []dataset.Attributes) error {
	c, err := collection.New(collection.Config{
		Name: "bench", Dimension: dim, Metric: "l2",
		Schema: []collection.Column{
			{Name: "tenant_id", Type: "int", Indexed: true},
			{Name: "category", Type: "string", Indexed: true},
			{Name: "price", Type: "float", Indexed: true},
		},
		HNSW: collection.HNSWConfig{M: ci.m, EfConstruction: ci.efc, EfSearch: ci.ef},
	})
	if err != nil {
		return err
	}
	ci.c = c
	n := len(vectors) / dim
	const batch = 100_000
	for from := 0; from < n; from += batch {
		to := min(from+batch, n)
		rows := make([]collection.Row, 0, to-from)
		for r := from; r < to; r++ {
			row := collection.Row{ID: uint64(r), Vector: vectors[r*dim : (r+1)*dim]}
			if attrs != nil {
				a := attrs[r]
				row.Attributes = map[string]any{"tenant_id": a.TenantID, "category": a.Category, "price": a.Price}
			}
			rows = append(rows, row)
		}
		if err := c.LoadRows(rows); err != nil {
			return err
		}
	}
	g := &collectionGraph{c}
	ci.buildSecs, ci.cached, err = buildOrLoadGraph(g, ci.cacheDir, n, func() { c.BuildGraph(progress(n)) })
	return err
}

func (ci *collectionIndex) Search(q []float32, k int, filter string) ([]int32, error) {
	res, info, err := ci.c.Search(q, k, filter, collection.SearchOptions{EfSearch: ci.ef, Strategy: ci.strategy})
	if err != nil {
		return nil, err
	}
	name := info.Strategy
	if info.Fallback {
		name += "+fallback"
	}
	ci.mu.Lock()
	if ci.counts == nil {
		ci.counts = map[string]int{}
	}
	ci.counts[name]++
	ci.mu.Unlock()
	ids := make([]int32, len(res))
	for i, r := range res {
		ids[i] = int32(r.ID)
	}
	return ids, nil
}

// collectionGraph adapts a collection to the graph cache helper.
type collectionGraph struct{ c *collection.Collection }

func (g *collectionGraph) Config() hnsw.Config {
	cfg := g.c.Config().HNSW
	return hnsw.Config{M: cfg.M, EfConstruction: cfg.EfConstruction}
}
func (g *collectionGraph) WriteTo(w io.Writer) (int64, error)  { return 0, g.c.WriteGraph(w) }
func (g *collectionGraph) ReadFrom(r io.Reader) (int64, error) { return 0, g.c.ReadGraph(r) }
