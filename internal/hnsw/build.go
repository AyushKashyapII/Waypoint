package hnsw

import (
	"runtime"
	"sync"
	"sync/atomic"
)

func (g *Graph) InsertRange(from, to, workers int, progress func(done int)) {
	if to <= from {
		return
	}
	g.Grow(to)
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}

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
	// Repair walks the whole graph, so only batches of at least 10% of it pay
	// for one (chosen, not benchmarked; see DECISIONS.md).
	if to-from >= max(1, to/10) {
		g.Repair()
	}
}
