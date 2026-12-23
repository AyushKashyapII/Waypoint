// Package collection is the public library API: an in-memory vector
// collection with metadata, HNSW search, and filter-aware query planning.
//
//	c, _ := collection.New(collection.Config{
//		Name: "docs", Dimension: 128, Metric: "l2",
//		Schema: []collection.Column{{Name: "tenant_id", Type: "int", Indexed: true}},
//	})
//	c.Insert([]collection.Row{{ID: 1, Vector: v, Attributes: map[string]any{"tenant_id": 42}}})
//	res, info, _ := c.Search(q, 10, "tenant_id = 42", collection.SearchOptions{})
//
// A search evaluates the filter to an exact bitmap of matching rows, counts
// it, and lets the planner choose pre-filter, post-filter or in-traversal
// execution (see internal/planner). SearchInfo reports the choice.
//
// Concurrency: any number of searches run in parallel; Insert and Delete take
// an exclusive lock.
package collection

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
	"github.com/AyushKashyapII/Waypoint/internal/executor"
	"github.com/AyushKashyapII/Waypoint/internal/filter"
	"github.com/AyushKashyapII/Waypoint/internal/hnsw"
	"github.com/AyushKashyapII/Waypoint/internal/metadata"
	"github.com/AyushKashyapII/Waypoint/internal/planner"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/AyushKashyapII/Waypoint/internal/vectorstore"
	"github.com/RoaringBitmap/roaring/v2"
)

// Column describes a metadata column.
type Column struct {
	Name    string `json:"name"`
	Type    string `json:"type"` // "int", "float" or "string"
	Indexed bool   `json:"indexed"`
}

// HNSWConfig holds the graph parameters.
type HNSWConfig struct {
	M              int `json:"m"`               // default 16
	EfConstruction int `json:"ef_construction"` // default 64
	EfSearch       int `json:"ef_search"`       // default 64
}

// Config describes a collection.
type Config struct {
	Name      string     `json:"name"`
	Dimension int        `json:"dimension"`
	Metric    string     `json:"metric"` // "l2" (default), "ip" or "cosine"
	Schema    []Column   `json:"schema"`
	Index     string     `json:"index"` // "hnsw" (default) or "flat"
	HNSW      HNSWConfig `json:"hnsw"`
}

// Row is one item to insert.
type Row struct {
	ID         uint64         `json:"id"`
	Vector     []float32      `json:"vector"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// Result is one search hit.
type Result struct {
	ID         uint64         `json:"id"`
	Distance   float32        `json:"distance"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// SearchOptions tunes one search.
type SearchOptions struct {
	EfSearch          int    `json:"ef_search,omitempty"`          // 0 = collection default
	Strategy          string `json:"strategy,omitempty"`           // "auto" (default), "pre", "post", "in"
	IncludeAttributes bool   `json:"include_attributes,omitempty"` //
}

// SearchInfo explains how a search ran.
type SearchInfo struct {
	Strategy      string        `json:"strategy"`
	Forced        bool          `json:"forced,omitempty"`
	MatchingCount int           `json:"matching_count"`
	Selectivity   float64       `json:"selectivity"`
	Distances     int           `json:"distance_computations"`
	Fallback      bool          `json:"fallback,omitempty"`
	Rounds        int           `json:"rounds,omitempty"`
	FilterTime    time.Duration `json:"filter_time_ns"`
	Took          time.Duration `json:"took_ns"`
}

// Stats summarises a collection.
type Stats struct {
	Name          string `json:"name"`
	Dimension     int    `json:"dimension"`
	Metric        string `json:"metric"`
	Index         string `json:"index"`
	Rows          int    `json:"rows"`
	Live          int    `json:"live"`
	Deleted       int    `json:"deleted"`
	VectorBytes   uint64 `json:"vector_bytes"`
	GraphBytes    uint64 `json:"graph_bytes"`
	MetadataBytes uint64 `json:"metadata_bytes"`
}

// ErrClosed is returned by operations on a closed collection.
var ErrClosed = errors.New("collection: closed")

// Collection is an in-memory vector collection.
type Collection struct {
	mu     sync.RWMutex
	cfg    Config
	metric distance.Metric
	dist   distance.Func
	store  *vectorstore.Store
	meta   *metadata.Store
	graph  *hnsw.Graph // nil for flat collections
	exec   *executor.Executor
	plan   planner.Thresholds
	nextID uint64
	closed bool
}

// New creates an empty collection.
func New(cfg Config) (*Collection, error) {
	if cfg.Dimension <= 0 {
		return nil, fmt.Errorf("collection: dimension must be positive")
	}
	if cfg.Metric == "" {
		cfg.Metric = "l2"
	}
	metric, err := distance.Parse(cfg.Metric)
	if err != nil {
		return nil, err
	}
	if cfg.Index == "" {
		cfg.Index = "hnsw"
	}
	if cfg.Index != "hnsw" && cfg.Index != "flat" {
		return nil, fmt.Errorf("collection: unknown index %q (want hnsw or flat)", cfg.Index)
	}
	def := hnsw.DefaultConfig()
	if cfg.HNSW.M == 0 {
		cfg.HNSW.M = def.M
	}
	if cfg.HNSW.EfConstruction == 0 {
		cfg.HNSW.EfConstruction = def.EfConstruction
	}
	if cfg.HNSW.EfSearch == 0 {
		cfg.HNSW.EfSearch = 64 // recall 0.944 unfiltered on SIFT1M; see DECISIONS.md "tuning constant"
	}

	defs := make([]metadata.ColumnDef, len(cfg.Schema))
	for i, col := range cfg.Schema {
		t, err := metadata.ParseType(col.Type)
		if err != nil {
			return nil, fmt.Errorf("collection: column %q: %w", col.Name, err)
		}
		defs[i] = metadata.ColumnDef{Name: col.Name, Type: t, Indexed: col.Indexed}
	}
	c := &Collection{
		cfg: cfg, metric: metric, dist: metric.Func(),
		store: vectorstore.New(cfg.Dimension),
		plan:  planner.DefaultThresholds,
	}
	if c.meta, err = metadata.New(defs, c.store.Live()); err != nil {
		return nil, fmt.Errorf("collection: %w", err)
	}
	if cfg.Index == "hnsw" {
		c.graph = hnsw.New(hnsw.Config{M: cfg.HNSW.M, EfConstruction: cfg.HNSW.EfConstruction, Seed: 1}, c.store, c.dist)
	}
	// 4096: post-filter cap before pre-filter finishes the query (chosen, not
	// benchmarked; see DECISIONS.md "Where each tuning constant comes from").
	c.exec = &executor.Executor{Store: c.store, Graph: c.graph, Dist: c.dist, PostFilterMaxEf: 4096}
	return c, nil
}

// Config returns the collection's configuration (with defaults filled in).
func (c *Collection) Config() Config { return c.cfg }

// SetPlannerThresholds replaces the planner's decision boundaries.
func (c *Collection) SetPlannerThresholds(t planner.Thresholds) {
	c.mu.Lock()
	c.plan = t
	c.mu.Unlock()
}

// NextID returns an unused ID (one more than the largest ID inserted).
func (c *Collection) NextID() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.nextID
}

// Insert adds rows. The batch is validated as a whole first (dimensions,
// attribute types, duplicate IDs), so a rejected batch changes nothing.
func (c *Collection) Insert(rows []Row) error { return c.insert(rows, true) }

// LoadRows inserts rows without adding them to the HNSW graph. It exists for
// bulk loading in benchmarks: call BuildGraph or ReadGraph before searching.
func (c *Collection) LoadRows(rows []Row) error { return c.insert(rows, false) }

func (c *Collection) insert(rows []Row, index bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	seen := make(map[uint64]bool, len(rows))
	for i, r := range rows {
		if len(r.Vector) != c.cfg.Dimension {
			return fmt.Errorf("collection: row %d (id %d): vector has %d dimensions, want %d", i, r.ID, len(r.Vector), c.cfg.Dimension)
		}
		if _, exists := c.store.Row(r.ID); exists || seen[r.ID] {
			return fmt.Errorf("collection: row %d: id %d already exists", i, r.ID)
		}
		seen[r.ID] = true
		if err := c.meta.Validate(r.Attributes); err != nil {
			return fmt.Errorf("collection: row %d (id %d): %w", i, r.ID, err)
		}
	}

	from := c.store.Len()
	c.store.Reserve(len(rows))
	var norm []float32
	for _, r := range rows {
		v := r.Vector
		if c.metric.Normalizes() {
			norm = append(norm[:0], v...)
			distance.Normalize(norm)
			v = norm
		}
		row, err := c.store.Add(r.ID, v)
		if err != nil {
			return err // unreachable after validation
		}
		if err := c.meta.Append(row, r.Attributes); err != nil {
			return err
		}
		c.nextID = max(c.nextID, r.ID+1)
	}
	if index && c.graph != nil {
		c.graph.InsertRange(from, c.store.Len(), 0, nil)
	}
	return nil
}

// BuildGraph adds every row not yet in the graph (after LoadRows), using
// all cores. progress, if non-nil, receives the number of rows done.
func (c *Collection) BuildGraph(progress func(done int)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.graph != nil {
		c.graph.InsertRange(c.graph.Len(), c.store.Len(), 0, progress)
	}
}

// WriteGraph saves the HNSW graph structure (benchmark convenience).
func (c *Collection) WriteGraph(w io.Writer) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.graph == nil {
		return errors.New("collection: no graph")
	}
	_, err := c.graph.WriteTo(w)
	return err
}

// ReadGraph loads a graph saved by WriteGraph (or by hnsw.Graph.WriteTo)
// for exactly the rows currently loaded.
func (c *Collection) ReadGraph(r io.Reader) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.graph == nil {
		return errors.New("collection: no graph")
	}
	_, err := c.graph.ReadFrom(r)
	return err
}

// Delete removes rows by ID. Unknown IDs are ignored. It returns the number
// of rows deleted. Deleted rows stay in the graph (searches can still pass
// through them) but are never returned.
func (c *Collection) Delete(ids []uint64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, ErrClosed
	}
	n := 0
	for _, id := range ids {
		if row, ok := c.store.Delete(id); ok {
			c.meta.Delete(row)
			n++
		}
	}
	return n, nil
}

// Search returns the k rows nearest to query among those matching filter
// ("" = no filter), closest first.
func (c *Collection) Search(query []float32, k int, filterExpr string, opts SearchOptions) ([]Result, SearchInfo, error) {
	start := time.Now()
	var info SearchInfo
	if len(query) != c.cfg.Dimension {
		return nil, info, fmt.Errorf("collection: query has %d dimensions, want %d", len(query), c.cfg.Dimension)
	}
	if k <= 0 {
		return nil, info, fmt.Errorf("collection: k must be positive")
	}
	forcedStrategy, forced, err := planner.Parse(opts.Strategy)
	if err != nil {
		return nil, info, err
	}
	var ast filter.Node
	if filterExpr != "" {
		if ast, err = filter.Parse(filterExpr); err != nil {
			return nil, info, err
		}
	}
	if c.metric.Normalizes() {
		query = slices.Clone(query)
		distance.Normalize(query)
	}
	ef := opts.EfSearch
	if ef <= 0 {
		ef = c.cfg.HNSW.EfSearch
	}

	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return nil, info, ErrClosed
	}
	live := c.store.LiveCount()

	// Evaluate the filter to an exact bitmap of matching live rows.
	var match *roaring.Bitmap
	switch {
	case ast != nil:
		if match, err = filter.Eval(ast, c.meta); err != nil {
			return nil, info, err
		}
	case c.store.HasDeletes() || c.graph == nil:
		match = c.store.Live()
	}
	info.FilterTime = time.Since(start)

	strategy := planner.Unfiltered
	if match != nil {
		info.MatchingCount = int(match.GetCardinality())
		info.Selectivity = float64(info.MatchingCount) / float64(max(1, live))
		strategy = c.plan.Choose(info.MatchingCount, live, c.graph != nil)
	} else {
		info.MatchingCount, info.Selectivity = live, 1
	}
	if forced {
		if c.graph == nil && forcedStrategy != planner.PreFilter {
			return nil, info, fmt.Errorf("collection: strategy %q needs an HNSW index", opts.Strategy)
		}
		if match == nil {
			match = c.store.Live() // forced strategies always run filtered code paths
			info.MatchingCount = live
		}
		strategy, info.Forced = forcedStrategy, true
	}

	var items []topk.Item
	var ex executor.Info
	switch strategy {
	case planner.Unfiltered:
		items, ex = c.exec.Unfiltered(query, k, ef)
	case planner.PreFilter:
		items, ex = c.exec.PreFilter(query, k, match)
	case planner.PostFilter:
		items, ex = c.exec.PostFilter(query, k, ef, match)
	case planner.InTraversal:
		items, ex = c.exec.InTraversal(query, k, ef, match)
	}
	info.Strategy = strategy.String()
	info.Distances, info.Fallback, info.Rounds = ex.Distances, ex.Fallback, ex.Rounds

	results := make([]Result, len(items))
	for i, it := range items {
		results[i] = Result{ID: c.store.ID(it.ID), Distance: it.Dist}
		if opts.IncludeAttributes {
			results[i].Attributes = c.meta.Attributes(it.ID)
		}
	}
	info.Took = time.Since(start)
	return results, info, nil
}

// Stats reports collection statistics.
func (c *Collection) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := Stats{
		Name: c.cfg.Name, Dimension: c.cfg.Dimension, Metric: c.cfg.Metric, Index: c.cfg.Index,
		Rows: c.store.Len(), Live: c.store.LiveCount(),
		VectorBytes: c.store.MemoryBytes(), MetadataBytes: c.meta.SizeBytes(),
	}
	s.Deleted = s.Rows - s.Live
	if c.graph != nil {
		s.GraphBytes = c.graph.MemoryBytes()
	}
	return s
}

// Close releases the collection. Later calls return ErrClosed.
func (c *Collection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}
