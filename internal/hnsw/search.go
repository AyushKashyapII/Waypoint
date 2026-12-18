package hnsw

import "github.com/AyushKashyapII/Waypoint/internal/topk"

// Filter reports whether a row may appear in results.
type Filter interface {
	Contains(row uint32) bool
}

// Stats describes the work done by one search.
type Stats struct {
	Visited   int // nodes whose distance was computed
	Truncated bool
}

// searchCtx holds per-search scratch memory, pooled so searches do not
// allocate.
type searchCtx struct {
	visit []uint16 // visit[r] == gen means r was visited in this search
	gen   uint16
	cand  topk.MinQueue
	res   *topk.Collector
	buf   []uint32
	stats Stats
}

func (g *Graph) getCtx() *searchCtx {
	ctx, _ := g.pool.Get().(*searchCtx)
	if ctx == nil {
		ctx = &searchCtx{res: topk.NewCollector(0)}
	}
	if len(ctx.visit) < len(g.levels) {
		ctx.visit = make([]uint16, len(g.levels))
		ctx.gen = 0
	}
	ctx.stats = Stats{}
	return ctx
}

// nextGen starts a new visited set in O(1); the array is cleared only when
// the 16-bit generation counter wraps.
func (ctx *searchCtx) nextGen() {
	ctx.gen++
	if ctx.gen == 0 {
		clear(ctx.visit)
		ctx.gen = 1
	}
}

// copyNeighbors copies node's list into the ctx buffer, under the node lock
// when inserts may be running.
func (g *Graph) copyNeighbors(ctx *searchCtx, node uint32, layer int, lock bool) []uint32 {
	if lock {
		g.locks[node].Lock()
	}
	ctx.buf = append(ctx.buf[:0], g.neighbors(node, layer)...)
	if lock {
		g.locks[node].Unlock()
	}
	return ctx.buf
}

// greedy walks layer from cur, always moving to a closer neighbour, until no
// neighbour is closer (search with ef = 1).
func (g *Graph) greedy(ctx *searchCtx, q []float32, cur topk.Item, layer int, lock bool) topk.Item {
	for changed := true; changed; {
		changed = false
		for _, n := range g.copyNeighbors(ctx, cur.ID, layer, lock) {
			ctx.stats.Visited++
			if d := g.dist(q, g.vec(n)); d < cur.Dist {
				cur, changed = topk.Item{ID: n, Dist: d}, true
			}
		}
	}
	return cur
}

// searchLayer is the paper's SEARCH-LAYER (Algorithm 2): a beam search that
// keeps the ef closest nodes found (res, a max-heap) and expands candidates
// (cand, a min-heap) closest first, stopping when the closest unexpanded
// candidate is farther than the worst kept result.
//
// With a filter, traversal still goes through every node (so the search can
// cross regions where nothing matches), but only matching nodes enter res.
// When matches are rare, res fills slowly, the stopping bound stays loose,
// and the search automatically widens. maxVisits > 0 caps the work; Stats
// then reports Truncated.
func (g *Graph) searchLayerFiltered(ctx *searchCtx, q []float32, eps []topk.Item, ef, layer int, lock bool, f Filter, maxVisits int) *topk.Collector {
	ctx.nextGen()
	ctx.cand.Reset()
	res := ctx.res
	res.Reset(ef)

	for _, ep := range eps {
		if ctx.visit[ep.ID] == ctx.gen {
			continue
		}
		ctx.visit[ep.ID] = ctx.gen
		ctx.cand.Push(ep.ID, ep.Dist)
		if f == nil || f.Contains(ep.ID) {
			res.Push(ep.ID, ep.Dist)
		}
	}

	for ctx.cand.Len() > 0 {
		c := ctx.cand.Pop()
		if c.Dist > res.Worst() {
			break // res is full and nothing left can improve it
		}
		if maxVisits > 0 && ctx.stats.Visited >= maxVisits {
			ctx.stats.Truncated = true
			break
		}
		for _, n := range g.copyNeighbors(ctx, c.ID, layer, lock) {
			if ctx.visit[n] == ctx.gen {
				continue
			}
			ctx.visit[n] = ctx.gen
			ctx.stats.Visited++
			d := g.dist(q, g.vec(n))
			if d < res.Worst() {
				ctx.cand.Push(n, d)
				if f == nil || f.Contains(n) {
					res.Push(n, d)
				}
			}
		}
	}
	return res
}

func (g *Graph) searchLayer(ctx *searchCtx, q []float32, eps []topk.Item, ef, layer int, lock bool, f Filter) *topk.Collector {
	return g.searchLayerFiltered(ctx, q, eps, ef, layer, lock, f, 0)
}

// Search returns the k nearest nodes to q (closest first) using a candidate
// list of size max(ef, k). If f is non-nil, only nodes it contains are
// returned (in-traversal filtering), and maxVisits > 0 caps the number of
// distance computations.
func (g *Graph) Search(q []float32, k, ef int, f Filter, maxVisits int) ([]topk.Item, Stats) {
	g.epMu.RLock()
	ep, maxLevel, has := g.entry, g.maxLevel, g.hasEntry
	g.epMu.RUnlock()
	if !has || k <= 0 {
		return nil, Stats{}
	}

	ctx := g.getCtx()
	defer g.pool.Put(ctx)

	cur := topk.Item{ID: ep, Dist: g.dist(q, g.vec(ep))}
	ctx.stats.Visited++
	for l := maxLevel; l > 0; l-- {
		cur = g.greedy(ctx, q, cur, l, false)
	}
	res := g.searchLayerFiltered(ctx, q, []topk.Item{cur}, max(ef, k), 0, false, f, maxVisits)
	out := res.Sorted()
	if len(out) > k {
		out = out[:k]
	}
	return out, ctx.stats
}
