package flat

import (
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/RoaringBitmap/roaring/v2"
)

func naive(data []float32, dim int, q []float32, k int, keep func(int) bool) []topk.Item {
	var all []topk.Item
	for r := range len(data) / dim {
		if keep(r) {
			all = append(all, topk.Item{ID: uint32(r), Dist: distance.L2Sq(q, data[r*dim:(r+1)*dim])})
		}
	}
	sort.Slice(all, func(a, b int) bool { return topk.Less(all[a], all[b]) })
	return all[:min(k, len(all))]
}

func TestSearchMatchesNaive(t *testing.T) {
	const dim = 8
	rng := rand.New(rand.NewPCG(9, 9))
	for _, n := range []int{5, 1000, 200_000} { // 200k crosses the parallel threshold
		data := make([]float32, n*dim)
		for i := range data {
			data[i] = float32(rng.IntN(16)) // ties
		}
		s := &Searcher{Data: data, Dim: dim, Dist: distance.L2Sq}
		cand := roaring.New()
		for r := range n {
			if r%3 == 0 {
				cand.Add(uint32(r))
			}
		}
		for range 5 {
			q := make([]float32, dim)
			for i := range q {
				q[i] = float32(rng.IntN(16))
			}
			got, _ := s.SearchAll(q, 10)
			if want := naive(data, dim, q, 10, func(int) bool { return true }); !slices.Equal(got, want) {
				t.Fatalf("n=%d SearchAll: got %v, want %v", n, got, want)
			}
			got, _ = s.SearchBitmap(q, 10, cand)
			if want := naive(data, dim, q, 10, func(r int) bool { return r%3 == 0 }); !slices.Equal(got, want) {
				t.Fatalf("n=%d SearchBitmap: got %v, want %v", n, got, want)
			}
		}
	}
}
