package dataset

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
)

// Tenant size buckets used for query sampling (see DECISIONS.md,
// 2026-12-16, tenant size distribution).
const (
	SmallTenantMax  = 1_000  // small:  size <  1,000 rows
	MediumTenantMax = 10_000 // medium: 1,000 <= size <= 10,000; large: above
)

// Bucket names a tenant size group.
type Bucket string

const (
	BucketSmall  Bucket = "small"
	BucketMedium Bucket = "medium"
	BucketLarge  Bucket = "large"
)

// buckets is the fixed order queries cycle through.
var buckets = []Bucket{BucketSmall, BucketMedium, BucketLarge}

// BucketOf returns the size bucket of a tenant with the given row count.
func BucketOf(size int) Bucket {
	switch {
	case size < SmallTenantMax:
		return BucketSmall
	case size <= MediumTenantMax:
		return BucketMedium
	default:
		return BucketLarge
	}
}

// MultiTenantConfig holds every input of the generator. Together with the
// Go version, it fully determines the output.
type MultiTenantConfig struct {
	Rows       int     `json:"rows"`       // number of base vectors to label
	Queries    int     `json:"queries"`    // number of query vectors to pair with a tenant
	Tenants    int     `json:"tenants"`    // number of tenants
	ZipfS      float64 `json:"zipf_s"`     // Zipf exponent for tenant sizes
	Categories int     `json:"categories"` // number of distinct category values
	PriceMax   float64 `json:"price_max"`  // price is uniform in [0, PriceMax)
	Seed       uint64  `json:"seed"`       // random seed
}

func (c MultiTenantConfig) validate() error {
	switch {
	case c.Rows <= 0:
		return errors.New("rows must be positive")
	case c.Queries <= 0:
		return errors.New("queries must be positive")
	case c.Tenants <= 0 || c.Tenants > c.Rows:
		return errors.New("tenants must be between 1 and rows")
	case c.ZipfS <= 0:
		return errors.New("zipf-s must be positive")
	case c.Categories <= 0:
		return errors.New("categories must be positive")
	case c.PriceMax <= 0:
		return errors.New("price-max must be positive")
	}
	return nil
}

// Attributes are the metadata of one base vector.
type Attributes struct {
	TenantID int
	Category string
	Price    float64
}

// QueryTenant pairs one query vector with the tenant it is filtered to.
type QueryTenant struct {
	TenantID int
	Bucket   Bucket
}

// MultiTenant is a generated dataset. Row i of Attrs describes base vector i;
// entry i of Queries describes query vector i.
type MultiTenant struct {
	Config      MultiTenantConfig
	TenantSizes []int // TenantSizes[t] = rows owned by tenant t (t = 0 is largest)
	Attrs       []Attributes
	Queries     []QueryTenant
}

// ZipfSizes splits rows among tenants so that tenant r (0-based rank) gets a
// share proportional to 1/(r+1)^s. The sizes sum to exactly rows: each tenant
// gets the floor of its exact share, and the leftover rows go to the tenants
// with the largest fractional parts.
func ZipfSizes(rows, tenants int, s float64) []int {
	weights := make([]float64, tenants)
	var total float64
	for r := range weights {
		weights[r] = 1 / math.Pow(float64(r+1), s)
		total += weights[r]
	}

	sizes := make([]int, tenants)
	frac := make([]float64, tenants)
	assigned := 0
	for r, w := range weights {
		exact := float64(rows) * w / total
		sizes[r] = int(exact)
		frac[r] = exact - float64(sizes[r])
		assigned += sizes[r]
	}

	// Hand out the remaining rows, largest fractional part first.
	order := make([]int, tenants)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return frac[order[a]] > frac[order[b]] })
	for i := 0; i < rows-assigned; i++ {
		sizes[order[i]]++
	}
	return sizes
}

// GenerateMultiTenant builds the synthetic multi-tenant dataset.
//
// Tenant assignment is random and independent of the vectors: tenant t's
// rows are scattered uniformly over the base set. Queries cycle through the
// small, medium and large buckets in turn, and within a bucket pick a tenant
// uniformly at random, so every bucket gets about a third of the queries.
func GenerateMultiTenant(cfg MultiTenantConfig) (*MultiTenant, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed))
	sizes := ZipfSizes(cfg.Rows, cfg.Tenants, cfg.ZipfS)

	// Tenant column: each tenant ID repeated by its size, then shuffled.
	tenantOf := make([]int, 0, cfg.Rows)
	for t, n := range sizes {
		for range n {
			tenantOf = append(tenantOf, t)
		}
	}
	rng.Shuffle(len(tenantOf), func(i, j int) { tenantOf[i], tenantOf[j] = tenantOf[j], tenantOf[i] })

	categoryNames := make([]string, cfg.Categories)
	for i := range categoryNames {
		categoryNames[i] = fmt.Sprintf("cat_%02d", i)
	}

	attrs := make([]Attributes, cfg.Rows)
	for i := range attrs {
		attrs[i] = Attributes{
			TenantID: tenantOf[i],
			Category: categoryNames[rng.IntN(cfg.Categories)],
			// Rounded to cents so the CSV value is exactly what everyone reads back.
			Price: math.Round(rng.Float64()*cfg.PriceMax*100) / 100,
		}
	}

	byBucket := map[Bucket][]int{}
	for t, n := range sizes {
		if n == 0 {
			continue // a tenant with no rows cannot be queried
		}
		b := BucketOf(n)
		byBucket[b] = append(byBucket[b], t)
	}
	for _, b := range buckets {
		if len(byBucket[b]) == 0 {
			return nil, fmt.Errorf("no tenants in bucket %q: adjust rows, tenants or zipf-s", b)
		}
	}

	queries := make([]QueryTenant, cfg.Queries)
	for i := range queries {
		b := buckets[i%len(buckets)]
		candidates := byBucket[b]
		queries[i] = QueryTenant{TenantID: candidates[rng.IntN(len(candidates))], Bucket: b}
	}

	return &MultiTenant{Config: cfg, TenantSizes: sizes, Attrs: attrs, Queries: queries}, nil
}

// Output file names inside the directory passed to WriteDir.
const (
	AttributesFile = "attributes.csv"
	QueriesFile    = "queries.csv"
	MetaFile       = "meta.json"
)

// multiTenantMeta is the content of meta.json.
type multiTenantMeta struct {
	Config       MultiTenantConfig `json:"config"`
	GoVersion    string            `json:"go_version"`
	SmallMax     int               `json:"bucket_small_max_exclusive"`
	MediumMax    int               `json:"bucket_medium_max_inclusive"`
	BucketCounts map[Bucket]int    `json:"tenants_per_bucket"`
	TenantSizes  []int             `json:"tenant_sizes"`
}

// WriteDir writes attributes.csv, queries.csv and meta.json into dir,
// creating it if needed.
func (m *MultiTenant) WriteDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	err := writeCSV(filepath.Join(dir, AttributesFile),
		[]string{"row_id", "tenant_id", "category", "price"}, len(m.Attrs),
		func(i int) []string {
			a := m.Attrs[i]
			return []string{
				strconv.Itoa(i),
				strconv.Itoa(a.TenantID),
				a.Category,
				strconv.FormatFloat(a.Price, 'f', 2, 64),
			}
		})
	if err != nil {
		return err
	}

	err = writeCSV(filepath.Join(dir, QueriesFile),
		[]string{"query_id", "tenant_id", "bucket"}, len(m.Queries),
		func(i int) []string {
			q := m.Queries[i]
			return []string{strconv.Itoa(i), strconv.Itoa(q.TenantID), string(q.Bucket)}
		})
	if err != nil {
		return err
	}

	counts := map[Bucket]int{}
	for _, n := range m.TenantSizes {
		if n > 0 {
			counts[BucketOf(n)]++
		}
	}
	meta, err := json.MarshalIndent(multiTenantMeta{
		Config:       m.Config,
		GoVersion:    runtime.Version(),
		SmallMax:     SmallTenantMax,
		MediumMax:    MediumTenantMax,
		BucketCounts: counts,
		TenantSizes:  m.TenantSizes,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, MetaFile), append(meta, '\n'), 0o644)
}

// writeCSV writes a header and n records produced by record(i).
func writeCSV(path string, header []string, n int, record func(i int) []string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(f)
	w := csv.NewWriter(bw)

	if err := w.Write(header); err != nil {
		f.Close()
		return err
	}
	for i := range n {
		if err := w.Write(record(i)); err != nil {
			f.Close()
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
