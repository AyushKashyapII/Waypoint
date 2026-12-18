// Package flat is exact brute-force search: compute the distance from the
// query to every candidate row and keep the k closest in a bounded max-heap.
// It is the Phase 1 baseline and the pre-filter strategy's engine.
//
// Large scans are split across goroutines, one chunk per core, each with its
// own heap; the heaps are merged at the end.
package flat

import (
	"runtime"
	"sync"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
	"github.com/AyushKashyapII/Waypoint/internal/topk"
	"github.com/RoaringBitmap/roaring/v2"
)

// minParallel is the number of candidate rows below which a scan runs on one
// goroutine: under it, starting goroutines costs more than it saves.
const minParallel = 65_536

// Searcher scans a contiguous vector array.
type Searcher struct {
	Data []float32     // rows back to back
	Dim  int           //
	Dist distance.Func //
	// Workers caps goroutines per query (0 = GOMAXPROCS).
	Workers int
}

// SearchAll returns the k closest of rows [0, n), closest first, and the
// number of distances computed.
func (s *Searcher) SearchAll(q []float32, k int) ([]topk.Item, int) {
	n := len(s.Data) / s.Dim
	parts := s.parts(n)
	if parts == 1 {
		c := topk.NewCollector(k)
		s.scanRange(c, q, 0, n)
		return c.Sorted(), n
	}
	return s.merge(k, parts, func(c *topk.Collector, p int) {
		s.scanRange(c, q, p*n/parts, (p+1)*n/parts)
	}), n
}

// SearchBitmap returns the k closest of the rows in cand, closest first, and
// the number of distances computed.
func (s *Searcher) SearchBitmap(q []float32, k int, cand *roaring.Bitmap) ([]topk.Item, int) {
	n := int(cand.GetCardinality())
	parts := s.parts(n)
	if parts == 1 {
		c := topk.NewCollector(k)
		buf := make([]uint32, 256)
		it := cand.ManyIterator()
		for m := it.NextMany(buf); m > 0; m = it.NextMany(buf) {
			s.scanRows(c, q, buf[:m])
		}
		return c.Sorted(), n
	}
	rows := cand.ToArray()
	return s.merge(k, parts, func(c *topk.Collector, p int) {
		s.scanRows(c, q, rows[p*n/parts:(p+1)*n/parts])
	}), n
}

func (s *Searcher) parts(n int) int {
	w := s.Workers
	if w <= 0 {
		w = runtime.GOMAXPROCS(0)
	}
	return max(1, min(w, n/minParallel))
}

// merge runs scan for parts 0..parts-1 in parallel and merges their heaps.
func (s *Searcher) merge(k, parts int, scan func(c *topk.Collector, p int)) []topk.Item {
	heaps := make([]*topk.Collector, parts)
	var wg sync.WaitGroup
	for p := range parts {
		heaps[p] = topk.NewCollector(k)
		wg.Add(1)
		go func() {
			defer wg.Done()
			scan(heaps[p], p)
		}()
	}
	wg.Wait()
	out := heaps[0]
	for _, h := range heaps[1:] {
		for _, it := range h.Items() {
			out.Push(it.ID, it.Dist)
		}
	}
	return out.Sorted()
}

func (s *Searcher) scanRange(c *topk.Collector, q []float32, from, to int) {
	dim := s.Dim
	for r := from; r < to; r++ {
		d := s.Dist(q, s.Data[r*dim:(r+1)*dim])
		if d <= c.Worst() {
			c.Push(uint32(r), d)
		}
	}
}

func (s *Searcher) scanRows(c *topk.Collector, q []float32, rows []uint32) {
	dim := s.Dim
	for _, r := range rows {
		off := int(r) * dim
		d := s.Dist(q, s.Data[off:off+dim])
		if d <= c.Worst() {
			c.Push(r, d)
		}
	}
}
