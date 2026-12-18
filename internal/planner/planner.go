// Package planner chooses a search strategy for each query from the exact
// number of rows matching its filter.
package planner

import "fmt"

// Strategy is how a query is executed.
type Strategy uint8

const (
	// Unfiltered: plain HNSW search (no filter, no deleted rows).
	Unfiltered Strategy = iota
	// PreFilter: exact distances to every matching row. Exact; cost grows
	// with the number of matches.
	PreFilter
	// PostFilter: HNSW search with a candidate list large enough to expect k
	// matches, then drop non-matching rows; widen and retry if short, and
	// fall back to PreFilter at the cap.
	PostFilter
	// InTraversal: HNSW beam search that walks through every node but only
	// collects matching ones.
	InTraversal
)

var names = [...]string{"hnsw", "pre", "post", "in"}

func (s Strategy) String() string { return names[s] }

// Parse converts "pre", "post" or "in" to a Strategy. "auto" and "" return
// ok=false, meaning "let the planner choose".
func Parse(s string) (st Strategy, forced bool, err error) {
	switch s {
	case "", "auto":
		return 0, false, nil
	case "pre":
		return PreFilter, true, nil
	case "post":
		return PostFilter, true, nil
	case "in":
		return InTraversal, true, nil
	}
	return 0, false, fmt.Errorf("unknown strategy %q (want auto, pre, post or in)", s)
}

// Thresholds are the planner's decision boundaries. The defaults come from
// the measurements recorded in DECISIONS.md (Phase 3.4).
type Thresholds struct {
	// PreFilterMaxRows: at or below this many matching rows, scan them
	// exactly, whatever the selectivity.
	PreFilterMaxRows int
	// PostFilterMinSelectivity: above PreFilterMaxRows, use post-filtering
	// if at least this fraction of live rows match, otherwise in-traversal.
	// 0 means post-filter everything above PreFilterMaxRows.
	PostFilterMinSelectivity float64
}

// DefaultThresholds are the tuned decision boundaries for SIFT1M-scale
// collections on the reference machine: pre-filter up to 30,000 matching
// rows (the measured pre/post crossover lies between 2% and 5% of 1M rows),
// post-filter above. In-traversal (ACORN-1 on a graph built with M = 16) was
// never clearly faster at equal recall, so it is not chosen by default; see
// DECISIONS.md.
var DefaultThresholds = Thresholds{
	PreFilterMaxRows:         30_000,
	PostFilterMinSelectivity: 0,
}

// Choose picks a strategy for a filter matching `matching` of `live` rows.
// hasGraph is false for collections without an HNSW index (always
// pre-filter).
func (t Thresholds) Choose(matching, live int, hasGraph bool) Strategy {
	if !hasGraph || matching <= t.PreFilterMaxRows {
		return PreFilter
	}
	if float64(matching) >= t.PostFilterMinSelectivity*float64(live) {
		return PostFilter
	}
	return InTraversal
}
