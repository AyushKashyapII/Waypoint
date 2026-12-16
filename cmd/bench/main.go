// Command bench builds an index on a workload, runs its queries, scores them
// against the ground truth and writes the results to results/.
//
// Example:
//
//	go run ./cmd/bench -workload multitenant -index dummy
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/L1ric/waypoint/internal/bench"
)

func main() {
	workload := flag.String("workload", "multitenant", "workload: multitenant | sift")
	index := flag.String("index", "dummy", "index to benchmark: dummy")
	siftDir := flag.String("sift-dir", "data/sift", "SIFT1M directory")
	mtDir := flag.String("mt-dir", "data/multitenant", "gendata/groundtruth output directory")
	k := flag.Int("k", 10, "neighbours per query")
	concurrency := flag.Int("concurrency", runtime.NumCPU(), "queries in flight at once")
	warmup := flag.Int("warmup", 100, "warm-up queries before measuring")
	limit := flag.Int("queries", 0, "use only the first N queries (0 = all)")
	out := flag.String("out", "results", "results directory")
	flag.Parse()

	if err := run(*workload, *index, *siftDir, *mtDir, *k, *concurrency, *warmup, *limit, *out); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func newIndex(name string) (bench.Index, error) {
	switch name {
	case "dummy":
		return &bench.DummyIndex{}, nil
	}
	return nil, fmt.Errorf("unknown index %q", name)
}

func run(workload, index, siftDir, mtDir string, k, concurrency, warmup, limit int, out string) error {
	idx, err := newIndex(index)
	if err != nil {
		return err
	}

	start := time.Now()
	var w *bench.Workload
	switch workload {
	case "multitenant":
		w, err = bench.LoadMultiTenant(siftDir, mtDir, k)
	case "sift":
		w, err = bench.LoadSIFT(siftDir, k)
	default:
		err = fmt.Errorf("unknown workload %q", workload)
	}
	if err != nil {
		return err
	}
	w.Truncate(limit)
	fmt.Printf("loaded %s: %d base vectors, %d queries in %v\n",
		w.Name, len(w.Base)/w.Dim, w.NumQueries(), time.Since(start).Round(time.Millisecond))

	res, err := bench.Run(idx, w, bench.RunConfig{Concurrency: concurrency, Warmup: warmup})
	if err != nil {
		return err
	}
	path, err := bench.NewReport(res, w).Write(out)
	if err != nil {
		return err
	}

	fmt.Printf("index %s, build %.2fs, concurrency %d\n", res.Index, res.BuildSeconds, res.Concurrency)
	fmt.Printf("%-8s %8s %8s %8s %8s %8s %10s\n", "bucket", "queries", "recall", "full", "p50 ms", "p99 ms", "qps")
	print := func(name string, m bench.Metrics) {
		fmt.Printf("%-8s %8d %8.4f %8.4f %8.3f %8.3f %10.0f\n",
			name, m.Queries, m.Recall, m.FullResultRate, m.P50Ms, m.P99Ms, m.QPS)
	}
	print("all", res.Overall)
	names := make([]string, 0, len(res.ByBucket))
	for b := range res.ByBucket {
		names = append(names, b)
	}
	sort.Strings(names)
	for _, b := range names {
		print(b, res.ByBucket[b])
	}
	if res.Overall.InvalidResults > 0 || res.Overall.Errors > 0 {
		fmt.Printf("invalid results: %d, errors: %d\n", res.Overall.InvalidResults, res.Overall.Errors)
	}
	fmt.Println("wrote", path)
	return nil
}
