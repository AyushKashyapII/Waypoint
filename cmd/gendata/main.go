// Command gendata generates the synthetic multi-tenant dataset: a tenant,
// category and price for every base vector, and a tenant for every query
// vector. The vectors themselves come from SIFT1M (or another dataset) and
// are not read here: tenant assignment is independent of them.
//
// Output (in -out): attributes.csv, queries.csv, meta.json.
// The same flags and seed always produce the same files.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

func main() {
	var cfg dataset.MultiTenantConfig
	flag.IntVar(&cfg.Rows, "rows", 1_000_000, "number of base vectors to label (must match the base .fvecs file)")
	flag.IntVar(&cfg.Queries, "queries", 10_000, "number of query vectors to pair with a tenant")
	flag.IntVar(&cfg.Tenants, "tenants", 1_000, "number of tenants")
	flag.Float64Var(&cfg.ZipfS, "zipf-s", 1.2, "Zipf exponent for tenant sizes (see DECISIONS.md)")
	flag.IntVar(&cfg.Categories, "categories", 20, "number of distinct category values")
	flag.Float64Var(&cfg.PriceMax, "price-max", 1000, "price is uniform in [0, price-max)")
	flag.Uint64Var(&cfg.Seed, "seed", 42, "random seed")
	out := flag.String("out", "data/multitenant", "output directory")
	flag.Parse()

	if err := run(cfg, *out); err != nil {
		fmt.Fprintln(os.Stderr, "gendata:", err)
		os.Exit(1)
	}
}

func run(cfg dataset.MultiTenantConfig, out string) error {
	start := time.Now()
	m, err := dataset.GenerateMultiTenant(cfg)
	if err != nil {
		return err
	}
	if err := m.WriteDir(out); err != nil {
		return err
	}

	sizes := m.TenantSizes
	counts := map[dataset.Bucket]int{}
	for _, n := range sizes {
		counts[dataset.BucketOf(n)]++
	}
	fmt.Printf("wrote %s in %v\n", out, time.Since(start).Round(time.Millisecond))
	fmt.Printf("  rows %d, queries %d, tenants %d, zipf-s %g, seed %d\n",
		cfg.Rows, cfg.Queries, cfg.Tenants, cfg.ZipfS, cfg.Seed)
	fmt.Printf("  largest tenant %d rows (%.1f%%), smallest %d rows\n",
		sizes[0], 100*float64(sizes[0])/float64(cfg.Rows), sizes[len(sizes)-1])
	fmt.Printf("  tenants per bucket: small %d, medium %d, large %d\n",
		counts[dataset.BucketSmall], counts[dataset.BucketMedium], counts[dataset.BucketLarge])
	return nil
}
