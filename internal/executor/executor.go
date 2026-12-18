// Package executor runs a planned search strategy against the vector index.
package executor

import (
	"math"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
	"github.com/AyushKashyapII/Waypoint/internal/flat"
	"github.com/AyushKashyapII/Waypoint/internal/hnsw"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/AyushKashyapII/Waypoint/internal/vectorstore"
	"github.com/RoaringBitmap/roaring/v2"
)

// Executor runs strategies over one collection's store and graph.
type Executor struct {
	Store *vectorstore.Store
	Graph *hnsw.Graph // nil for flat collections
	Dist  distance.Func
	// PostFilterMaxEf caps the post-filter candidate list before it falls
	// back to pre-filtering.
	PostFilterMaxEf int
}

// Info describes how a strategy ran.
type Info struct {
	Distances int  // distance computations (graph visits or rows scanned)
	Fallback  bool // the strategy came up short and pre-filtering finished the query
	Rounds    int  // post-filter: searches run (1 = no widening)
}

// Unfiltered runs a plain HNSW search.
func (e *Executor) Unfiltered(q []float32, k, ef int) ([]topk.Item, Info) {
	items, st := e.Graph.Search(q, k, ef, nil, 0)
	return items, Info{Distances: st.Visited, Rounds: 1}
}

// PreFilter computes the exact distance to every row in match.
func (e *Executor) PreFilter(q []float32, k int, match *roaring.Bitmap) ([]topk.Item, Info) {
	fs := flat.Searcher{Data: e.Store.Data(), Dim: e.Store.Dim(), Dist: e.Dist}
	items, n := fs.SearchBitmap(q, k, match)
	return items, Info{Distances: n}
}

// PostFilter searches the graph unfiltered and keeps matching results. The
// filter's exact selectivity is known, so the candidate list is scaled up
// front to ef' = max(ef, 2k) / selectivity: about as many matching
// candidates as an unfiltered search at ef would consider. If fewer than k
// match, ef' doubles until PostFilterMaxEf, then the query falls back to
// PreFilter.
func (e *Executor) PostFilter(q []float32, k, ef int, match *roaring.Bitmap) ([]topk.Item, Info) {
	var info Info
	matching := int(match.GetCardinality())
	want := min(k, matching)
	if want == 0 {
		return nil, info
	}
	sel := float64(matching) / float64(max(1, e.Store.Len()))
	ef = int(math.Ceil(float64(max(ef, 2*k)) / sel))
	limit := max(e.PostFilterMaxEf, k)
	for ef <= limit {
		info.Rounds++
		items, st := e.Graph.Search(q, ef, ef, nil, 0)
		info.Distances += st.Visited
		out := items[:0]
		for _, it := range items {
			if match.Contains(it.ID) {
				out = append(out, it)
				if len(out) == k {
					break
				}
			}
		}
		if len(out) >= want {
			return out, info
		}
		ef *= 2
	}
	items, pre := e.PreFilter(q, k, match)
	info.Distances += pre.Distances
	info.Fallback = true
	return items, info
}

// InTraversal runs the filtered graph search (ACORN-1 style, see
// hnsw.Graph.SearchFiltered): only matching nodes are scored, and the search
// reaches them through non-matching neighbours two hops out. Work is capped
// at the number of distances a pre-filter would need; past that, or if the
// search returns fewer than k matches, pre-filtering finishes the query.
func (e *Executor) InTraversal(q []float32, k, ef int, match *roaring.Bitmap) ([]topk.Item, Info) {
	matching := int(match.GetCardinality())
	want := min(k, matching)
	if want == 0 {
		return nil, Info{}
	}
	items, st := e.Graph.SearchFiltered(q, k, ef, match, matching)
	info := Info{Distances: st.Visited, Rounds: 1}
	if len(items) >= want && !st.Truncated {
		return items, info
	}
	items, pre := e.PreFilter(q, k, match)
	info.Distances += pre.Distances
	info.Fallback = true
	return items, info
}
