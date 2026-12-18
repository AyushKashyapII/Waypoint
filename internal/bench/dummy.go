package bench

import (
	"math/rand/v2"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

// DummyIndex returns k random distinct row IDs and ignores the query and the
// filter. It exists to test the harness end to end: its recall must be about
// 0 (about k/n for unfiltered search).
type DummyIndex struct {
	n int
}

func (d *DummyIndex) Name() string           { return "dummy" }
func (d *DummyIndex) Params() map[string]any { return map[string]any{} }

func (d *DummyIndex) Build(vectors []float32, dim int, attrs []dataset.Attributes) error {
	d.n = len(vectors) / dim
	return nil
}

func (d *DummyIndex) Search(query []float32, k int, filter string) ([]int32, error) {
	k = min(k, d.n)
	seen := make(map[int32]bool, k)
	ids := make([]int32, 0, k)
	for len(ids) < k {
		id := int32(rand.IntN(d.n)) // top-level rand functions are safe for concurrent use
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}
