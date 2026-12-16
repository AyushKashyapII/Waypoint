package dataset

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestZipfSizes(t *testing.T) {
	sizes := ZipfSizes(1_000_000, 1_000, 1.2)

	sum := 0
	for _, n := range sizes {
		sum += n
	}
	if sum != 1_000_000 {
		t.Errorf("sizes sum to %d, want exactly 1000000", sum)
	}
	if !slices.IsSortedFunc(sizes, func(a, b int) int { return b - a }) {
		t.Error("sizes are not in non-increasing order")
	}
	// Expected values from DECISIONS.md (2026-12-16); allow rounding.
	if sizes[0] < 230_000 || sizes[0] > 231_000 {
		t.Errorf("largest tenant = %d, want ~230640", sizes[0])
	}
	if sizes[999] < 55 || sizes[999] > 60 {
		t.Errorf("smallest tenant = %d, want ~58", sizes[999])
	}
}

func smallConfig() MultiTenantConfig {
	return MultiTenantConfig{
		Rows: 50_000, Queries: 300, Tenants: 200, ZipfS: 1.2,
		Categories: 20, PriceMax: 1000, Seed: 7,
	}
}

func TestGenerateMultiTenant(t *testing.T) {
	cfg := smallConfig()
	m, err := GenerateMultiTenant(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Attrs) != cfg.Rows || len(m.Queries) != cfg.Queries {
		t.Fatalf("got %d attrs, %d queries", len(m.Attrs), len(m.Queries))
	}

	// The tenant column must contain exactly TenantSizes[t] rows of tenant t.
	counted := make([]int, cfg.Tenants)
	for _, a := range m.Attrs {
		counted[a.TenantID]++
		if a.Price < 0 || a.Price > cfg.PriceMax {
			t.Fatalf("price %v out of range", a.Price)
		}
	}
	if !slices.Equal(counted, m.TenantSizes) {
		t.Error("tenant column does not match TenantSizes")
	}

	// Every query's bucket must match its tenant's size, and buckets are
	// used in equal turns.
	perBucket := map[Bucket]int{}
	for _, q := range m.Queries {
		if got := BucketOf(m.TenantSizes[q.TenantID]); got != q.Bucket {
			t.Fatalf("query tenant %d is %s, labelled %s", q.TenantID, got, q.Bucket)
		}
		perBucket[q.Bucket]++
	}
	for _, b := range buckets {
		if perBucket[b] != cfg.Queries/3 {
			t.Errorf("bucket %s has %d queries, want %d", b, perBucket[b], cfg.Queries/3)
		}
	}
}

// Same config and seed must give byte-identical files; a different seed
// must not.
func TestGenerateMultiTenantDeterministic(t *testing.T) {
	write := func(cfg MultiTenantConfig) []byte {
		m, err := GenerateMultiTenant(cfg)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := m.WriteDir(dir); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, AttributesFile))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	cfg := smallConfig()
	a, b := write(cfg), write(cfg)
	if !slices.Equal(a, b) {
		t.Error("same seed produced different attributes.csv")
	}
	cfg.Seed++
	if slices.Equal(a, write(cfg)) {
		t.Error("different seed produced identical attributes.csv")
	}
}

func TestGenerateMultiTenantEmptyBucket(t *testing.T) {
	cfg := smallConfig()
	cfg.Rows, cfg.Tenants = 1_000, 10 // no tenant can be large
	if _, err := GenerateMultiTenant(cfg); err == nil {
		t.Error("expected an error when a bucket has no tenants")
	}
}
