// Command bench builds one index, then runs one or more workloads against it
// for every combination of the -ef and -strategy values, scoring each run
// against the ground truth and writing it to results/.
//
// Examples:
//
//	go run ./cmd/bench -workload sift -index flat
//	go run ./cmd/bench -workload sift -index hnsw -ef 16,32,64,128,256,512
//	go run ./cmd/bench -workload multitenant,selectivity -index collection -strategy auto,pre,post,in
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/bench"
)

// Configurable is implemented by indexes whose search settings can change
// between runs without rebuilding.
type Configurable interface {
	Configure(ef int, strategy string) error
}

type options struct {
	workloads   []string
	index       string
	efs         []int
	strategies  []string
	siftDir     string
	mtDir       string
	graphCache  string
	m, efc      int
	k           int
	concurrency int
	warmup      int
	limit       int
	selQueries  int
	out         string
	pgDSN       string
	pgMaxScan   int
}

func main() {
	var o options
	workloads := flag.String("workload", "multitenant", "comma-separated workloads: sift, multitenant, selectivity")
	flag.StringVar(&o.index, "index", "dummy", "index: dummy | flat | hnsw | collection | pgvector")
	efs := flag.String("ef", "64", "comma-separated efSearch values (hnsw, collection, pgvector)")
	strategies := flag.String("strategy", "auto", "comma-separated strategies (collection: auto, pre, post, in; pgvector: default, relaxed, strict)")
	flag.StringVar(&o.siftDir, "sift-dir", "data/sift", "SIFT1M directory")
	flag.StringVar(&o.mtDir, "mt-dir", "data/multitenant", "gendata/groundtruth output directory")
	flag.StringVar(&o.graphCache, "graph-cache", "data/graphs", "directory for cached HNSW graphs (\"\" disables)")
	flag.IntVar(&o.m, "m", 16, "HNSW M")
	flag.IntVar(&o.efc, "efc", 64, "HNSW efConstruction")
	flag.IntVar(&o.k, "k", 10, "neighbours per query")
	flag.IntVar(&o.concurrency, "concurrency", runtime.NumCPU(), "queries in flight at once")
	flag.IntVar(&o.warmup, "warmup", 200, "warm-up queries before each measured run")
	flag.IntVar(&o.limit, "queries", 0, "use only the first N queries of each workload (0 = all)")
	flag.IntVar(&o.selQueries, "sel-queries", 1000, "query vectors per selectivity in the selectivity workload")
	flag.StringVar(&o.out, "out", "results", "results directory")
	flag.StringVar(&o.pgDSN, "pg-dsn", "postgres://postgres:bench@localhost:5433/bench", "pgvector connection string")
	flag.IntVar(&o.pgMaxScan, "pg-max-scan-tuples", 20000, "pgvector hnsw.max_scan_tuples for iterative scans (pgvector default 20000)")
	cpuProfile := flag.String("cpuprofile", "", "write a CPU profile to this file")
	flag.Parse()

	o.workloads = strings.Split(*workloads, ",")
	o.strategies = strings.Split(*strategies, ",")
	for _, s := range strings.Split(*efs, ",") {
		ef, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			fail(fmt.Errorf("bad -ef value %q", s))
		}
		o.efs = append(o.efs, ef)
	}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fail(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fail(err)
		}
		defer func() { pprof.StopCPUProfile(); f.Close() }()
	}
	if err := run(o); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "bench:", err)
	os.Exit(1)
}

func run(o options) error {
	idx, err := newIndex(o)
	if err != nil {
		return err
	}

	needAttrs := false
	for _, w := range o.workloads {
		if w != "sift" {
			needAttrs = true
		}
	}
	// Indexes that support filters are always built with attributes, so one
	// build serves every workload.
	if o.index == "collection" || o.index == "pgvector" {
		needAttrs = true
	}

	start := time.Now()
	data, err := bench.LoadData(o.siftDir, o.mtDir, needAttrs)
	if err != nil {
		return err
	}
	var wls []*bench.Workload
	for _, name := range o.workloads {
		var w *bench.Workload
		switch strings.TrimSpace(name) {
		case "sift":
			w, err = bench.SIFTWorkload(data, o.k)
		case "multitenant":
			w, err = bench.MultiTenantWorkload(data, o.k)
		case "selectivity":
			w, err = bench.SelectivityWorkload(data, o.k, o.selQueries)
		default:
			err = fmt.Errorf("unknown workload %q", name)
		}
		if err != nil {
			return err
		}
		w.Truncate(o.limit)
		wls = append(wls, w)
	}
	fmt.Printf("loaded data in %v\n", time.Since(start).Round(time.Millisecond))

	// Build once, with attributes if any workload has them.
	buildW := wls[0]
	for _, w := range wls {
		if w.Attrs != nil {
			buildW = w
			break
		}
	}
	if needAttrs && buildW.Attrs == nil {
		buildW = &bench.Workload{Base: data.Base, Dim: data.Dim, Attrs: data.Attrs}
	}
	fmt.Printf("building %s...\n", idx.Name())
	bs, err := bench.Build(idx, buildW)
	if err != nil {
		return err
	}
	cached := ""
	if bs.Cached {
		cached = " (graph loaded from cache)"
	}
	fmt.Printf("build %.1fs%s, RSS %d MB\n", bs.Seconds, cached, bs.RSSAfter>>20)

	cfg := bench.RunConfig{Concurrency: o.concurrency, Warmup: o.warmup}
	conf, configurable := idx.(Configurable)
	for _, w := range wls {
		for _, strategy := range o.strategies {
			for _, ef := range o.efs {
				if configurable {
					if err := conf.Configure(ef, strategy); err != nil {
						return err
					}
				} else if len(o.efs) > 1 || len(o.strategies) > 1 {
					return fmt.Errorf("index %s does not take -ef or -strategy", idx.Name())
				}
				res := bench.Query(idx, w, cfg, bs)
				path, err := bench.NewReport(res, w).Write(o.out)
				if err != nil {
					return err
				}
				printResult(res, path)
			}
		}
	}
	return nil
}

func printResult(res *bench.Result, path string) {
	fmt.Printf("\n%s | %s %v | concurrency %d\n", res.Workload, res.Index, res.IndexParams, res.Concurrency)
	fmt.Printf("  %-8s %7s %8s %8s %9s %9s %9s\n", "bucket", "queries", "recall", "full", "p50 ms", "p99 ms", "qps")
	line := func(name string, m bench.Metrics) {
		qps := ""
		if m.QPS > 0 {
			qps = strconv.FormatFloat(m.QPS, 'f', 0, 64)
		}
		fmt.Printf("  %-8s %7d %8.4f %8.4f %9.3f %9.3f %9s\n",
			name, m.Queries, m.Recall, m.FullResultRate, m.P50Ms, m.P99Ms, qps)
	}
	line("all", res.Overall)
	names := make([]string, 0, len(res.ByBucket))
	for b := range res.ByBucket {
		names = append(names, b)
	}
	sort.Strings(names)
	for _, b := range names {
		line(b, res.ByBucket[b])
	}
	if res.Overall.InvalidResults > 0 || res.Overall.Errors > 0 {
		fmt.Printf("  invalid results: %d, errors: %d\n", res.Overall.InvalidResults, res.Overall.Errors)
	}
	if len(res.Strategies) > 0 {
		fmt.Printf("  strategies: %v\n", res.Strategies)
	}
	fmt.Println("  wrote", path)
}
