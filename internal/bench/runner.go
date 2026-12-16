package bench

import (
	"runtime"
	"sync"
	"time"
)

// RunConfig controls one benchmark run.
type RunConfig struct {
	Concurrency int // goroutines issuing queries at once
	Warmup      int // queries run before measuring, results discarded
}

// Result is everything measured in one run. The report writer adds the
// date, revision, Go version and machine.
type Result struct {
	Workload     string             `json:"workload"`
	Index        string             `json:"index"`
	IndexParams  map[string]any     `json:"index_params"`
	K            int                `json:"k"`
	BaseRows     int                `json:"base_rows"`
	Dim          int                `json:"dim"`
	Concurrency  int                `json:"concurrency"`
	Warmup       int                `json:"warmup"`
	BuildSeconds float64            `json:"build_seconds"`
	RSSBefore    uint64             `json:"rss_before_build_bytes"`
	RSSAfter     uint64             `json:"rss_after_build_bytes"`
	Overall      Metrics            `json:"overall"`
	ByBucket     map[string]Metrics `json:"by_bucket,omitempty"`
}

// Run builds idx on the workload's base vectors (timed), runs every query at
// the configured concurrency, and scores the answers.
func Run(idx Index, w *Workload, cfg RunConfig) (*Result, error) {
	cfg.Concurrency = max(1, cfg.Concurrency)

	runtime.GC()
	rssBefore := residentMemory()
	start := time.Now()
	if err := idx.Build(w.Base, w.Dim, w.Attrs); err != nil {
		return nil, err
	}
	build := time.Since(start)
	runtime.GC()
	rssAfter := residentMemory()

	nq := w.NumQueries()
	for q := range min(cfg.Warmup, nq) {
		_, _ = idx.Search(w.Queries[q*w.Dim:(q+1)*w.Dim], w.K, w.Filters[q]) // warm-up only
	}

	scores := make([]queryScore, nq)
	next := make(chan int, cfg.Concurrency)
	var wg sync.WaitGroup
	runStart := time.Now()
	for range cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for q := range next {
				query := w.Queries[q*w.Dim : (q+1)*w.Dim]
				t0 := time.Now()
				ids, err := idx.Search(query, w.K, w.Filters[q])
				lat := time.Since(t0)
				if err != nil {
					scores[q] = queryScore{err: true, latency: lat}
					continue
				}
				scores[q] = scoreQuery(w, q, ids)
				scores[q].latency = lat
			}
		}()
	}
	for q := range nq {
		next <- q
	}
	close(next)
	wg.Wait()
	wall := time.Since(runStart)

	res := &Result{
		Workload: w.Name, Index: idx.Name(), IndexParams: idx.Params(),
		K: w.K, BaseRows: len(w.Base) / w.Dim, Dim: w.Dim,
		Concurrency: cfg.Concurrency, Warmup: cfg.Warmup,
		BuildSeconds: build.Seconds(), RSSBefore: rssBefore, RSSAfter: rssAfter,
		Overall: summarise(scores),
	}
	// QPS includes scoring time inside the loop. Scoring is a handful of
	// distance computations per query, small next to a real search, but it
	// means QPS is a slight underestimate for very fast indexes.
	res.Overall.QPS = float64(nq) / wall.Seconds()

	groups := map[string][]queryScore{}
	for q, b := range w.Buckets {
		if b != "" {
			groups[b] = append(groups[b], scores[q])
		}
	}
	if len(groups) > 0 {
		res.ByBucket = map[string]Metrics{}
		for b, s := range groups {
			res.ByBucket[b] = summarise(s)
		}
	}
	return res, nil
}
