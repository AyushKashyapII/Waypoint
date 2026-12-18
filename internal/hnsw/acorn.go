package hnsw

import "github.com/AyushKashyapII/Waypoint/internal/topk"

// SearchFiltered returns the k nearest nodes to q among those f contains,
// using ACORN-1-style traversal (Patel et al., "ACORN: Performant and
// Predicate-Agnostic Search Over Vector Embeddings and Structured Data",
// SIGMOD 2024) on layer 0:
//
//   - only matching nodes get a distance computation and enter the candidate
//     and result queues;
//   - when expanding a node, each non-matching neighbour is looked through:
//     its own neighbours that match are collected instead (two hops). This
//     keeps the matching subgraph connected even though the graph was built
//     without the filter, at the price of cheap bitmap checks rather than
//     expensive distance computations;
//   - each expansion collects at most 2*M matching nodes, as in ACORN.
//
// Upper layers are descended greedily without the filter. maxVisits > 0
// caps distance computations (Stats.Truncated is set if hit).
//
// Must not run concurrently with Insert.
func (g *Graph) SearchFiltered(q []float32, k, ef int, f Filter, maxVisits int) ([]topk.Item, Stats) {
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

	ef = max(ef, k)
	ctx.nextGen()
	ctx.cand.Reset()
	res := ctx.res
	res.Reset(ef)
	ctx.visit[cur.ID] = ctx.gen
	ctx.cand.Push(cur.ID, cur.Dist) // the entry may not match; it is only a starting point
	if f.Contains(cur.ID) {
		res.Push(cur.ID, cur.Dist)
	}

	limit := g.m0
	for ctx.cand.Len() > 0 {
		c := ctx.cand.Pop()
		if c.Dist > res.Worst() {
			break
		}
		if maxVisits > 0 && ctx.stats.Visited >= maxVisits {
			ctx.stats.Truncated = true
			break
		}
		// Pass 1: matching direct neighbours (closest structurally, so they
		// get priority for the 2*M slots). Pass 2: look through the
		// non-matching neighbours to their matching neighbours.
		collect := ctx.buf[:0]
		ns := g.neighbors(c.ID, 0)
		for _, n := range ns {
			if ctx.visit[n] == ctx.gen || !f.Contains(n) {
				continue
			}
			ctx.visit[n] = ctx.gen
			collect = append(collect, n)
		}
	twoHop:
		for _, n := range ns {
			if len(collect) >= limit {
				break
			}
			if ctx.visit[n] == ctx.gen {
				continue
			}
			ctx.visit[n] = ctx.gen // non-matching: expand once
			for _, n2 := range g.neighbors(n, 0) {
				if ctx.visit[n2] != ctx.gen && f.Contains(n2) {
					ctx.visit[n2] = ctx.gen
					collect = append(collect, n2)
					if len(collect) >= limit {
						break twoHop
					}
				}
			}
		}
		ctx.buf = collect
		for _, n := range collect {
			ctx.stats.Visited++
			d := g.dist(q, g.vec(n))
			if d < res.Worst() {
				ctx.cand.Push(n, d)
				res.Push(n, d)
			}
		}
	}
	out := res.Sorted()
	if len(out) > k {
		out = out[:k]
	}
	return out, ctx.stats
}
