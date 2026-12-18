// Command groundtruth computes the exact filtered top-k for the multi-tenant
// workload: for every query, the k nearest base vectors among the rows of
// that query's tenant only. Run it once after gendata; the benchmark runner
// scores every index against its output.
//
// Output (in -data):
//
//	groundtruth_k<k>.ivecs       row q = IDs of query q's true neighbours, closest first
//	groundtruth_k<k>_dist.fvecs  row q = their squared L2 distances
//
// Missing entries (tenant smaller than k) are ID -1 and distance +Inf.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/bench"
	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

func main() {
	basePath := flag.String("base", "data/sift/sift_base.fvecs", "base vectors (.fvecs)")
	queryPath := flag.String("queries", "data/sift/sift_query.fvecs", "query vectors (.fvecs)")
	dataDir := flag.String("data", "data/multitenant", "gendata output directory (read and written)")
	k := flag.Int("k", 10, "neighbours per query")
	flag.Parse()

	if err := run(*basePath, *queryPath, *dataDir, *k); err != nil {
		fmt.Fprintln(os.Stderr, "groundtruth:", err)
		os.Exit(1)
	}
}

func run(basePath, queryPath, dataDir string, k int) error {
	start := time.Now()
	base, dim, err := dataset.ReadFvecsFile(basePath)
	if err != nil {
		return err
	}
	queryVecs, qdim, err := dataset.ReadFvecsFile(queryPath)
	if err != nil {
		return err
	}
	if qdim != dim {
		return fmt.Errorf("query dim %d != base dim %d", qdim, dim)
	}
	attrs, err := dataset.ReadAttributesFile(filepath.Join(dataDir, dataset.AttributesFile))
	if err != nil {
		return err
	}
	queries, err := dataset.ReadQueriesFile(filepath.Join(dataDir, dataset.QueriesFile))
	if err != nil {
		return err
	}
	nBase := len(base) / dim
	if len(attrs) != nBase {
		return fmt.Errorf("attributes.csv has %d rows, base file has %d vectors", len(attrs), nBase)
	}
	if len(queries) > len(queryVecs)/dim {
		return fmt.Errorf("queries.csv has %d queries, query file has only %d vectors", len(queries), len(queryVecs)/dim)
	}
	fmt.Printf("loaded %d base vectors, %d queries (dim %d) in %v\n",
		nBase, len(queries), dim, time.Since(start).Round(time.Millisecond))

	// Group row IDs by tenant once; each query then scans only its tenant.
	var rowsByTenant [][]int32
	for i, a := range attrs {
		for a.TenantID >= len(rowsByTenant) {
			rowsByTenant = append(rowsByTenant, nil)
		}
		rowsByTenant[a.TenantID] = append(rowsByTenant[a.TenantID], int32(i))
	}
	var work, short int
	for _, q := range queries {
		if q.TenantID >= len(rowsByTenant) {
			return fmt.Errorf("query tenant %d has no rows", q.TenantID)
		}
		n := len(rowsByTenant[q.TenantID])
		work += n
		if n < k {
			short++
		}
	}

	computeStart := time.Now()
	ids, dists := bench.GroundTruth(base, dim, queryVecs[:len(queries)*dim],
		func(q int) []int32 { return rowsByTenant[queries[q].TenantID] }, k)
	elapsed := time.Since(computeStart)

	idsPath := filepath.Join(dataDir, fmt.Sprintf("groundtruth_k%d.ivecs", k))
	distPath := filepath.Join(dataDir, fmt.Sprintf("groundtruth_k%d_dist.fvecs", k))
	if err := dataset.WriteIvecsFile(idsPath, ids, k); err != nil {
		return err
	}
	if err := dataset.WriteFvecsFile(distPath, dists, k); err != nil {
		return err
	}

	fmt.Printf("computed top-%d for %d queries in %v (%d distance computations, %.0f ns each)\n",
		k, len(queries), elapsed.Round(time.Millisecond), work, float64(elapsed.Nanoseconds())/float64(work))
	fmt.Printf("queries whose tenant has fewer than %d rows: %d\n", k, short)
	fmt.Printf("wrote %s and %s\n", idsPath, distPath)
	return nil
}
