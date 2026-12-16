package bench

import (
	"math"
	"slices"
	"time"
)

// Metrics summarise a set of queries. See DECISIONS.md for the exact
// definitions of recall and full result.
type Metrics struct {
	Queries        int     `json:"queries"`
	Recall         float64 `json:"recall"`           // mean recall@k
	FullResultRate float64 `json:"full_result_rate"` // fraction of queries with a full result
	InvalidResults int     `json:"invalid_results"`  // returned IDs that were out of range, duplicated or failed the filter
	Errors         int     `json:"errors"`           // queries where Search returned an error
	MeanMs         float64 `json:"mean_ms"`
	P50Ms          float64 `json:"p50_ms"`
	P95Ms          float64 `json:"p95_ms"`
	P99Ms          float64 `json:"p99_ms"`
	QPS            float64 `json:"qps,omitempty"` // only for the whole run
}

// queryScore is the outcome of one query.
type queryScore struct {
	recall  float64
	full    bool
	invalid int
	err     bool
	latency time.Duration
}

// scoreQuery scores the IDs returned for query q against the ground truth.
//
// A returned ID is valid if it is a real row, matches the filter and has not
// been returned already for this query. A valid ID is a hit if its distance is
// no greater than the true k-th neighbour's distance, so an exact tie with the
// k-th neighbour is not counted as a miss. Recall is hits / min(k, matching
// rows). A query has a full result if it returned at least min(k, matching
// rows) valid IDs. Only the first k returned IDs are considered.
func scoreQuery(w *Workload, q int, got []int32) queryScore {
	k := w.K
	query := w.Queries[q*w.Dim : (q+1)*w.Dim]
	n := int32(len(w.Base) / w.Dim)

	// Distance of the true k-th neighbour; +Inf if fewer than k rows match.
	gt := w.GroundTruth[q*k : (q+1)*k]
	kth := float32(math.Inf(1))
	if gt[k-1] >= 0 {
		kth = l2sq(query, w.row(gt[k-1]))
	}

	want := min(k, w.MatchCount[q])
	if len(got) > k {
		got = got[:k]
	}
	seen := make(map[int32]bool, len(got))
	var valid, hits, invalid int
	for _, id := range got {
		if id < 0 || id >= n || seen[id] || !w.Matches(q, id) {
			invalid++
			continue
		}
		seen[id] = true
		valid++
		if l2sq(query, w.row(id)) <= kth {
			hits++
		}
	}

	s := queryScore{invalid: invalid, full: valid >= want}
	if want == 0 {
		s.recall = 1 // nothing matches: an empty answer is perfect
	} else {
		s.recall = float64(hits) / float64(want)
	}
	return s
}

// summarise aggregates query scores.
func summarise(scores []queryScore) Metrics {
	m := Metrics{Queries: len(scores)}
	if len(scores) == 0 {
		return m
	}
	lat := make([]float64, len(scores))
	var sumRecall, sumMs float64
	var full int
	for i, s := range scores {
		sumRecall += s.recall
		if s.full {
			full++
		}
		m.InvalidResults += s.invalid
		if s.err {
			m.Errors++
		}
		lat[i] = float64(s.latency.Nanoseconds()) / 1e6
		sumMs += lat[i]
	}
	slices.Sort(lat)
	m.Recall = sumRecall / float64(len(scores))
	m.FullResultRate = float64(full) / float64(len(scores))
	m.MeanMs = sumMs / float64(len(scores))
	m.P50Ms = percentile(lat, 0.50)
	m.P95Ms = percentile(lat, 0.95)
	m.P99Ms = percentile(lat, 0.99)
	return m
}

// percentile returns the nearest-rank p-th percentile of sorted values.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	return sorted[max(0, min(i, len(sorted)-1))]
}
