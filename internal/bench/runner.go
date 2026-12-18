package bench

import (
	"runtime"
	"sync"
	"time"
)

// RunConfig controls one query run.
type RunConfig struct {
	Concurrency int // goroutines issuing queries at once
	Warmup      int // queries run before measuring, results discarded
}

// BuildStats describes an index build.
type BuildStats struct {
	Seconds   float64 // build time (for a cached graph, the original build time)
	Cached    bool    // graph was loaded from a cache file
	RSSBefore uint64  // resident memory before Build
	RSSAfter  uint64  // resident memory after Build
}

// BuildReporter is implemented by indexes that know their build time better
// than the wall time of Build (e.g. when a graph was loaded from a cache).
type BuildReporter interface {
	BuildSeconds() (seconds float64, cached bool)
}

// StrategyReporter is implemented by indexes that choose a search strategy
// per query; the runner records the distribution.
type StrategyReporter interface {
	// TakeStrategyCounts returns and resets per-strategy query counts.
	TakeStrategyCounts() map[string]int
}

// Result is everything measured in one query run. The report writer adds the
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
	BuildCached  bool               `json:"build_cached,omitempty"`
	RSSBefore    uint64             `json:"rss_before_build_bytes"`
	RSSAfter     uint64             `json:"rss_after_build_bytes"`
	Overall      Metrics            `json:"overall"`
	ByBucket     map[string]Metrics `json:"by_bucket,omitempty"`
	Strategies   map[string]int     `json:"strategies,omitempty"`
}

// Build builds idx on the workload's base vectors and measures it.
func Build(idx Index, w *Workload) (BuildStats, error) {
	runtime.GC()
	bs := BuildStats{RSSBefore: residentMemory()}
	start := time.Now()
	if err := idx.Build(w.Base, w.Dim, w.Attrs); err != nil {
		return bs, err
	}
	bs.Seconds = time.Since(start).Seconds()
	if br, ok := idx.(BuildReporter); ok {
		bs.Seconds, bs.Cached = br.BuildSeconds()
	}
	runtime.GC()
	bs.RSSAfter = residentMemory()
	return bs, nil
}

// Run builds idx and runs the workload once.
func Run(idx Index, w *Workload, cfg RunConfig) (*Result, error) {
	bs, err := Build(idx, w)
	if err != nil {
		return nil, err
	}
	return Query(idx, w, cfg, bs), nil
}

// Query runs every query of w against an already built idx at the configured
// concurrency and scores the answers.
func Query(idx Index, w *Workload, cfg RunConfig, bs BuildStats) *Result {
	cfg.Concurrency = max(1, cfg.Concurrency)
	nq := w.NumQueries()

	for i := range min(cfg.Warmup, nq) {
		q := i * nq / max(1, min(cfg.Warmup, nq)) // spread warm-up over all buckets
		_, _ = idx.Search(w.Queries[q*w.Dim:(q+1)*w.Dim], w.K, w.Filters[q])
	}
	sr, hasStrategies := idx.(StrategyReporter)
	if hasStrategies {
		sr.TakeStrategyCounts() // discard warm-up counts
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
		BuildSeconds: bs.Seconds, BuildCached: bs.Cached,
		RSSBefore: bs.RSSBefore, RSSAfter: bs.RSSAfter,
		Overall: summarise(scores),
	}
	// QPS includes scoring time inside the loop. Scoring is a handful of
	// distance computations per query, small next to a real search, but it
	// means QPS is a slight underestimate for very fast indexes.
	res.Overall.QPS = float64(nq) / wall.Seconds()
	if hasStrategies {
		res.Strategies = sr.TakeStrategyCounts()
	}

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
	return res
}
