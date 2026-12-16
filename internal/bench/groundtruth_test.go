package bench

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"
)

// naiveTopK sorts every candidate by (distance, id) and takes the first k.
func naiveTopK(base []float32, dim int, query []float32, cands []int32, k int) []int32 {
	type pair struct {
		id int32
		d  float32
	}
	ps := make([]pair, len(cands))
	for i, id := range cands {
		ps[i] = pair{id, l2sq(query, base[int(id)*dim:(int(id)+1)*dim])}
	}
	sort.Slice(ps, func(a, b int) bool { return closer(ps[a].d, ps[a].id, ps[b].d, ps[b].id) })
	out := make([]int32, k)
	for i := range out {
		out[i] = -1
		if i < len(ps) {
			out[i] = ps[i].id
		}
	}
	return out
}

func TestGroundTruthMatchesNaive(t *testing.T) {
	const n, dim, nq, k = 2000, 16, 50, 10
	rng := rand.New(rand.NewPCG(1, 2))
	base := make([]float32, n*dim)
	queries := make([]float32, nq*dim)
	for i := range base {
		base[i] = float32(rng.IntN(8)) // small integers: many exact ties
	}
	for i := range queries {
		queries[i] = float32(rng.IntN(8))
	}
	// Each query gets a random subset; some smaller than k.
	cands := make([][]int32, nq)
	for q := range cands {
		size := rng.IntN(300)
		if q%10 == 0 {
			size = rng.IntN(k) // fewer candidates than k
		}
		for _, id := range rng.Perm(n)[:size] {
			cands[q] = append(cands[q], int32(id))
		}
	}

	ids, dists := GroundTruth(base, dim, queries, func(q int) []int32 { return cands[q] }, k)

	for q := range nq {
		want := naiveTopK(base, dim, queries[q*dim:(q+1)*dim], cands[q], k)
		got := ids[q*k : (q+1)*k]
		if !slices.Equal(got, want) {
			t.Fatalf("query %d: got %v, want %v", q, got, want)
		}
		for i, id := range got {
			if id == -1 && !math.IsInf(float64(dists[q*k+i]), 1) {
				t.Fatalf("query %d: padding entry has distance %v, want +Inf", q, dists[q*k+i])
			}
		}
	}
}

func TestTopKTieBreak(t *testing.T) {
	top := newTopK(2)
	top.push(9, 1.0)
	top.push(3, 1.0) // same distance, smaller ID: ranks first
	top.push(5, 1.0) // same distance, ID between: pushes 9 out
	if !slices.Equal(top.ids, []int32{3, 5}) {
		t.Errorf("ids = %v, want [3 5]", top.ids)
	}
}
