package topk

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestCollectorMatchesSort(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	for _, k := range []int{0, 1, 3, 10, 100} {
		var all []Item
		c := NewCollector(k)
		for i := range 1000 {
			it := Item{uint32(i), float32(rng.IntN(50))} // many ties
			all = append(all, it)
			c.Push(it.ID, it.Dist)
		}
		slices.SortFunc(all, func(a, b Item) int {
			if Less(a, b) {
				return -1
			}
			return 1
		})
		want := all[:min(k, len(all))]
		if got := c.Sorted(); !slices.Equal(got, want) {
			t.Fatalf("k=%d: got %v, want %v", k, got, want)
		}
	}
}

func TestMinQueue(t *testing.T) {
	rng := rand.New(rand.NewPCG(6, 6))
	var q MinQueue
	var want []Item
	for i := range 500 {
		it := Item{uint32(i), rng.Float32()}
		q.Push(it.ID, it.Dist)
		want = append(want, it)
	}
	slices.SortFunc(want, func(a, b Item) int {
		if Less(a, b) {
			return -1
		}
		return 1
	})
	for i := range want {
		if got := q.Pop(); got != want[i] {
			t.Fatalf("pop %d: got %v, want %v", i, got, want[i])
		}
	}
}
