// Package hnsw implements the Hierarchical Navigable Small World graph index
// (Malkov and Yashunin, 2016).
//
// Nodes are the rows of a vectorstore.Store. Layer 0 (which holds every node)
// is one flat []uint32 with a fixed 2*M slots per node, so a node's neighbour
// list is a contiguous slice and the whole layer is a single allocation.
// Upper layers (about 1/M of nodes reach layer 1) are stored per node.
//
// Concurrency: Insert may be called from many goroutines at once (each node
// has its own lock; the entry point has a global lock), after Grow has been
// called for the new rows. Searches may run concurrently with each other but
// not with Insert or Grow; the collection's read-write lock guarantees this.
package hnsw

import (
	"math"
	"math/rand/v2"
	"slices"
	"sync"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/AyushKashyapII/Waypoint/internal/vectorstore"
)

// Config holds the build parameters.
type Config struct {
	M              int    // max neighbours per node on layers >= 1 (2*M on layer 0)
	EfConstruction int    // candidate list size while inserting
	Seed           uint64 // level generator seed
}

// DefaultConfig matches pgvector's defaults (m = 16, ef_construction = 64),
// so both systems are built with the same parameters.
func DefaultConfig() Config { return Config{M: 16, EfConstruction: 64, Seed: 1} }

// Graph is an HNSW index over the rows of a store.
type Graph struct {
	cfg   Config
	m0    int     // max neighbours on layer 0
	ml    float64 // level multiplier 1/ln(M)
	dist  distance.Func
	store *vectorstore.Store

	levels []uint8    // top layer of each node
	layer0 []uint32   // node r's layer-0 neighbours at [r*m0 : r*m0+count0[r]]
	count0 []uint8    // layer-0 neighbour counts
	upper  [][]uint32 // node r's layer-l neighbours (l >= 1) at upper[r][(l-1)*M : ...]
	countU [][]uint8  // node r's layer-l count at countU[r][l-1]
	locks  []sync.Mutex

	epMu     sync.RWMutex // guards entry, maxLevel, hasEntry
	entry    uint32
	maxLevel int
	hasEntry bool

	rngMu sync.Mutex
	rng   *rand.Rand

	pool sync.Pool // *searchCtx
}

// New returns an empty graph over store's rows.
func New(cfg Config, store *vectorstore.Store, dist distance.Func) *Graph {
	if cfg.M < 2 {
		cfg.M = 2
	}
	if cfg.M > 127 {
		cfg.M = 127 // counts are uint8 and layer 0 holds 2*M
	}
	if cfg.EfConstruction < cfg.M {
		cfg.EfConstruction = cfg.M
	}
	return &Graph{
		cfg:   cfg,
		m0:    2 * cfg.M,
		ml:    1 / math.Log(float64(cfg.M)),
		dist:  dist,
		store: store,
		rng:   rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
	}
}

// Config returns the build parameters.
func (g *Graph) Config() Config { return g.cfg }

// Len returns the number of node slots (rows the graph has been grown to).
func (g *Graph) Len() int { return len(g.levels) }

// Grow makes room for nodes up to row n-1. It must not run concurrently with
// Insert or searches.
func (g *Graph) Grow(n int) {
	old := len(g.levels)
	if n <= old {
		return
	}
	g.levels = append(g.levels, make([]uint8, n-old)...)
	g.count0 = append(g.count0, make([]uint8, n-old)...)
	g.layer0 = append(g.layer0, make([]uint32, (n-old)*g.m0)...)
	g.upper = append(g.upper, make([][]uint32, n-old)...)
	g.countU = append(g.countU, make([][]uint8, n-old)...)
	// A Mutex must not be copied once used, so a larger lock array is fresh
	// rather than appended to (Grow never overlaps with Insert). It grows by
	// at least 25% so small batches do not allocate n mutexes each time.
	if n > len(g.locks) {
		g.locks = make([]sync.Mutex, max(n, len(g.locks)+len(g.locks)/4))
	}
}

func (g *Graph) maxNeighbors(layer int) int {
	if layer == 0 {
		return g.m0
	}
	return g.cfg.M
}

// neighbors returns node's neighbour list on layer (aliasing graph memory).
func (g *Graph) neighbors(node uint32, layer int) []uint32 {
	if layer == 0 {
		off := int(node) * g.m0
		return g.layer0[off : off+int(g.count0[node])]
	}
	off := (layer - 1) * g.cfg.M
	return g.upper[node][off : off+int(g.countU[node][layer-1])]
}

func (g *Graph) setNeighbors(node uint32, layer int, ns []uint32) {
	if layer == 0 {
		off := int(node) * g.m0
		copy(g.layer0[off:off+g.m0], ns)
		g.count0[node] = uint8(len(ns))
		return
	}
	off := (layer - 1) * g.cfg.M
	copy(g.upper[node][off:off+g.cfg.M], ns)
	g.countU[node][layer-1] = uint8(len(ns))
}

func (g *Graph) randomLevel() int {
	g.rngMu.Lock()
	u := 1 - g.rng.Float64() // (0, 1]
	g.rngMu.Unlock()
	return min(int(-math.Log(u)*g.ml), 255)
}

func (g *Graph) vec(node uint32) []float32 { return g.store.Vector(node) }

// Insert adds row to the graph. Grow must have been called to cover row.
// Safe to call from several goroutines at once.
func (g *Graph) Insert(row uint32) {
	level := g.randomLevel()
	g.levels[row] = uint8(level)
	if level > 0 {
		g.upper[row] = make([]uint32, level*g.cfg.M)
		g.countU[row] = make([]uint8, level)
	}
	q := g.vec(row)

	g.epMu.RLock()
	ep, maxLevel, has := g.entry, g.maxLevel, g.hasEntry
	g.epMu.RUnlock()

	// A node that will become the new top level holds the global lock for its
	// whole insert, so no other insert sees a half-linked entry point.
	if !has || level > maxLevel {
		g.epMu.Lock()
		ep, maxLevel, has = g.entry, g.maxLevel, g.hasEntry
		if !has {
			g.entry, g.maxLevel, g.hasEntry = row, level, true
			g.epMu.Unlock()
			return
		}
		if level > maxLevel {
			defer func() {
				g.entry, g.maxLevel = row, level
				g.epMu.Unlock()
			}()
		} else {
			g.epMu.Unlock()
		}
	}

	ctx := g.getCtx()
	defer g.pool.Put(ctx)

	cur := topk.Item{ID: ep, Dist: g.dist(q, g.vec(ep))}
	for l := maxLevel; l > level; l-- {
		cur = g.greedy(ctx, q, cur, l, true)
	}

	eps := []topk.Item{cur}
	for l := min(level, maxLevel); l >= 0; l-- {
		w := g.searchLayer(ctx, q, eps, g.cfg.EfConstruction, l, true, nil)
		cands := w.Sorted()
		// In a parallel build another insert may already have linked to row,
		// so the search can reach row itself; it must not become its own neighbour.
		cands = slices.DeleteFunc(cands, func(it topk.Item) bool { return it.ID == row })
		if len(cands) == 0 {
			continue
		}
		selected := g.selectHeuristic(cands, g.cfg.M)

		g.setOwnNeighbors(row, l, selected)

		for _, s := range selected {
			g.link(s.ID, row, s.Dist, l)
		}
		eps = cands
	}
}

// setOwnNeighbors sets a newly inserted node's list on layer. Another
// concurrent insert may already have found this node (through an upper layer)
// and linked itself in, so existing entries are merged with the selection
// rather than overwritten; overwriting them silently drops edges and, during
// parallel builds, leaves some nodes unreachable.
func (g *Graph) setOwnNeighbors(row uint32, layer int, selected []topk.Item) {
	g.locks[row].Lock()
	defer g.locks[row].Unlock()

	existing := g.neighbors(row, layer)
	limit := g.maxNeighbors(layer)
	cands := make([]topk.Item, 0, len(existing)+len(selected))
	cands = append(cands, selected...)
	base := g.vec(row)
outer:
	for _, e := range existing {
		for _, s := range selected {
			if s.ID == e {
				continue outer
			}
		}
		cands = append(cands, topk.Item{ID: e, Dist: g.dist(base, g.vec(e))})
	}
	if len(cands) > limit {
		sortItems(cands)
		cands = g.selectHeuristic(cands, limit)
	}
	ids := make([]uint32, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	g.setNeighbors(row, layer, ids)
}

// link adds newNode to node's list on layer, shrinking the list with the
// heuristic if it overflows. d is the distance between the two.
func (g *Graph) link(node, newNode uint32, d float32, layer int) {
	g.locks[node].Lock()
	defer g.locks[node].Unlock()

	ns := g.neighbors(node, layer)
	// In a parallel build node may be inserted at the same time as newNode,
	// find it in its own search and list it already: don't add it twice.
	if slices.Contains(ns, newNode) {
		return
	}
	limit := g.maxNeighbors(layer)
	if len(ns) < limit {
		if layer == 0 {
			off := int(node) * g.m0
			g.layer0[off+len(ns)] = newNode
			g.count0[node]++
		} else {
			off := (layer - 1) * g.cfg.M
			g.upper[node][off+len(ns)] = newNode
			g.countU[node][layer-1]++
		}
		return
	}

	// Overflow: re-select among old neighbours plus the new one, by distance
	// from node.
	base := g.vec(node)
	cands := make([]topk.Item, 0, len(ns)+1)
	for _, n := range ns {
		cands = append(cands, topk.Item{ID: n, Dist: g.dist(base, g.vec(n))})
	}
	cands = append(cands, topk.Item{ID: newNode, Dist: d})
	sortItems(cands)
	selected := g.selectHeuristic(cands, limit)
	ids := make([]uint32, len(selected))
	for i, s := range selected {
		ids[i] = s.ID
	}
	g.setNeighbors(node, layer, ids)
}

// selectHeuristic implements the paper's neighbour-selection heuristic
// (Algorithm 4): walk candidates from closest to farthest and keep one only
// if it is closer to the base node than to every neighbour already kept.
// This spreads links in different directions instead of clustering them,
// which keeps the graph navigable between clusters. cands must be sorted by
// distance to the base node.
func (g *Graph) selectHeuristic(cands []topk.Item, m int) []topk.Item {
	if len(cands) <= m {
		return cands
	}
	out := make([]topk.Item, 0, m)
	for _, c := range cands {
		if len(out) >= m {
			break
		}
		cv := g.vec(c.ID)
		good := true
		for _, r := range out {
			if g.dist(cv, g.vec(r.ID)) < c.Dist {
				good = false
				break
			}
		}
		if good {
			out = append(out, c)
		}
	}
	return out
}

func sortItems(items []topk.Item) {
	// insertion sort: lists are at most 2*M+1 long
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && topk.Less(items[j], items[j-1]); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// MemoryBytes estimates the memory held by the graph.
func (g *Graph) MemoryBytes() uint64 {
	b := uint64(len(g.levels)) + uint64(len(g.count0)) + uint64(len(g.layer0))*4 +
		uint64(len(g.upper))*48 + uint64(len(g.locks))*8
	for i, u := range g.upper {
		b += uint64(len(u))*4 + uint64(len(g.countU[i]))
	}
	return b
}
