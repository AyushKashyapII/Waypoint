package hnsw

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// InsertRange inserts rows [from, to) using workers goroutines (0 =
// GOMAXPROCS). It grows the graph first, and after large batches (at least
// 10% of the graph) runs Repair so every node stays reachable. progress, if non-nil, is called with
// the number of rows inserted so far, roughly every 1% of the range.
func (g *Graph) InsertRange(from, to, workers int, progress func(done int)) {
	if to <= from {
		return
	}
	g.Grow(to)
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}

	// Insert the first row alone so the graph has an entry point before the
	// parallel phase; this keeps early inserts from racing on an empty graph.
	start := from
	if !g.hasEntry {
		g.Insert(uint32(from))
		start++
	}

	var next, done atomic.Int64
	next.Store(int64(start))
	step := int64(max(1, (to-from)/100))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				r := next.Add(1) - 1
				if r >= int64(to) {
					return
				}
				g.Insert(uint32(r))
				if d := done.Add(1); progress != nil && d%step == 0 {
					progress(int(d) + start - from)
				}
			}
		}()
	}
	wg.Wait()
	if to-from >= max(1, to/10) {
		g.Repair()
	}
}
