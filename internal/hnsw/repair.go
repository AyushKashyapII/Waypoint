package hnsw

// Repair makes every node reachable from the entry point on layer 0.
//
// The neighbour heuristic can prune all of a node's incoming edges (each of
// its neighbours later found better-spread neighbours), leaving the node in
// the index but unreachable by search. This is rare (well under 1% of nodes
// with parallel builds) but it caps recall below 1.0 at any ef. Repair walks
// the graph from the entry point and, for each unreached node, adds an edge
// to it from its closest reached node, replacing that node's farthest
// neighbour among those that have other incoming edges.
//
// It returns the number of edges added. It must not run concurrently with
// Insert or searches.
func (g *Graph) Repair() int {
	n := len(g.levels)
	if !g.hasEntry || n == 0 {
		return 0
	}
	inbound := make([]int32, n)
	for r := range n {
		for _, x := range g.neighbors(uint32(r), 0) {
			inbound[x]++
		}
	}
	reached := make([]bool, n)
	var stack []uint32
	visit := func(from uint32) {
		if reached[from] {
			return
		}
		reached[from] = true
		stack = append(stack[:0], from)
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, y := range g.neighbors(x, 0) {
				if !reached[y] {
					reached[y] = true
					stack = append(stack, y)
				}
			}
		}
	}
	visit(g.entry)

	added := 0
	for r := range n {
		u := uint32(r)
		if reached[u] {
			continue
		}
		// Closest reached node: one of u's own neighbours if possible,
		// otherwise a graph search for u's vector.
		var from uint32
		found := false
		for _, x := range g.neighbors(u, 0) {
			if reached[x] {
				from, found = x, true
				break
			}
		}
		if !found {
			res, _ := g.Search(g.vec(u), 1, 64, reachedFilter(reached), 0)
			if len(res) == 0 {
				continue
			}
			from = res[0].ID
		}
		g.forceLink(from, u, inbound)
		added++
		visit(u)
	}
	return added
}

type reachedFilter []bool

func (f reachedFilter) Contains(r uint32) bool { return f[r] }

// forceLink adds an edge from -> to on layer 0. If from's list is full, the
// farthest neighbour that has another incoming edge is replaced.
func (g *Graph) forceLink(from, to uint32, inbound []int32) {
	ns := g.neighbors(from, 0)
	if len(ns) < g.m0 {
		g.layer0[int(from)*g.m0+len(ns)] = to
		g.count0[from]++
		inbound[to]++
		return
	}
	base := g.vec(from)
	worst, worstDist := -1, float32(-1)
	for i, x := range ns {
		if inbound[x] <= 1 {
			continue // removing this edge could orphan x
		}
		if d := g.dist(base, g.vec(x)); d > worstDist {
			worst, worstDist = i, d
		}
	}
	if worst < 0 {
		worst = len(ns) - 1
	}
	inbound[ns[worst]]--
	ns[worst] = to
	inbound[to]++
}
