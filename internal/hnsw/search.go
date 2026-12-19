package hnsw

import "github.com/AyushKashyapII/Waypoint/internal/topk"

type Filter interface {
	Contains(row uint32) bool
}

type Stats struct {
	Visited   int 
	Truncated bool
}

type searchCtx struct {
	visit []uint16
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

func (ctx *searchCtx) nextGen() {
	ctx.gen++
	if ctx.gen == 0 {
		clear(ctx.visit)
		ctx.gen = 1
	}
}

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
			break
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
