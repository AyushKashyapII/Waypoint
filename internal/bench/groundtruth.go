package bench

import (
	"math"
	"runtime"
	"sync"
)

// GroundTruth computes the exact k nearest neighbours of every query by brute
// force, using squared L2 distance, looking only at that query's candidate
// rows.
//
// base holds the base vectors back to back (row i at base[i*dim:]); queries
// likewise. candidates(q) returns the row IDs query q may match (for a tenant
// filter, the tenant's rows; for unfiltered search, every row).
//
// The result has k entries per query, closest first: query q's IDs are
// ids[q*k : (q+1)*k] and their distances dists[q*k : (q+1)*k]. If a query has
// fewer than k candidates, the missing entries are ID -1 and distance +Inf.
// Equal distances are ordered by smaller row ID, so the output is identical
// on every run.
//
// This is deliberately simple and obviously correct, not fast: it is the
// reference every index is scored against. Queries are split across
// GOMAXPROCS goroutines.
func GroundTruth(base []float32, dim int, queries []float32, candidates func(q int) []int32, k int) (ids []int32, dists []float32) {
	nq := len(queries) / dim
	ids = make([]int32, nq*k)
	dists = make([]float32, nq*k)

	workers := runtime.GOMAXPROCS(0)
	next := make(chan int, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			top := newTopK(k)
			for q := range next {
				query := queries[q*dim : (q+1)*dim]
				top.reset()
				for _, id := range candidates(q) {
					row := base[int(id)*dim : (int(id)+1)*dim]
					top.push(id, l2sq(query, row))
				}
				top.fill(ids[q*k:(q+1)*k], dists[q*k:(q+1)*k])
			}
		}()
	}
	for q := range nq {
		next <- q
	}
	close(next)
	wg.Wait()
	return ids, dists
}

// l2sq is the squared Euclidean distance.
// TODO (Phase 1): replace with internal/distance once it exists, and check
// both agree.
func l2sq(a, b []float32) float32 {
	var sum float32
	for i := range a {
		d := a[i] - b[i]
		sum += d * d
	}
	return sum
}

// topK keeps the k smallest (distance, id) pairs seen so far, sorted
// ascending. k is small (10), so insertion into a sorted array is simpler
// than a heap and just as fast.
type topK struct {
	k     int
	ids   []int32
	dists []float32
}

func newTopK(k int) *topK {
	return &topK{k: k, ids: make([]int32, 0, k), dists: make([]float32, 0, k)}
}

func (t *topK) reset() {
	t.ids, t.dists = t.ids[:0], t.dists[:0]
}

// closer reports whether (d1, id1) ranks before (d2, id2).
func closer(d1 float32, id1 int32, d2 float32, id2 int32) bool {
	return d1 < d2 || (d1 == d2 && id1 < id2)
}

func (t *topK) push(id int32, d float32) {
	n := len(t.ids)
	if n == t.k && !closer(d, id, t.dists[n-1], t.ids[n-1]) {
		return // not better than the current worst
	}
	if n < t.k {
		t.ids, t.dists = append(t.ids, 0), append(t.dists, 0)
		n++
	}
	// Shift worse entries right, then insert.
	i := n - 1
	for i > 0 && closer(d, id, t.dists[i-1], t.ids[i-1]) {
		t.ids[i], t.dists[i] = t.ids[i-1], t.dists[i-1]
		i--
	}
	t.ids[i], t.dists[i] = id, d
}

// fill copies the result into ids/dists (length k), padding with -1/+Inf.
func (t *topK) fill(ids []int32, dists []float32) {
	for i := range ids {
		if i < len(t.ids) {
			ids[i], dists[i] = t.ids[i], t.dists[i]
		} else {
			ids[i], dists[i] = -1, float32(math.Inf(1))
		}
	}
}
