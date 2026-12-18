package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

// Workload is a fixed set of queries with their filters and exact answers.
type Workload struct {
	Name string

	Base  []float32            // base vectors, row i at Base[i*Dim:]
	Dim   int                  // vector dimension
	Attrs []dataset.Attributes // nil if the workload has no metadata

	Queries []float32 // query vectors, query q at Queries[q*Dim:]
	Filters []string  // Filters[q] is query q's filter ("" = none)
	Buckets []string  // Buckets[q] groups query q in reports ("" = no grouping)

	K           int     // neighbours per query in GroundTruth
	GroundTruth []int32 // query q's true top-K at [q*K:(q+1)*K], -1 = none
	MatchCount  []int   // MatchCount[q] = number of rows matching Filters[q]

	// Matches reports whether row id satisfies query q's filter.
	Matches func(q int, id int32) bool

	// Meta is recorded verbatim in results files (e.g. gendata's meta.json).
	Meta json.RawMessage
}

// NumQueries returns the number of queries.
func (w *Workload) NumQueries() int { return len(w.Queries) / w.Dim }

// Truncate keeps only the first n queries (n <= 0 keeps all).
func (w *Workload) Truncate(n int) {
	if n <= 0 || n >= w.NumQueries() {
		return
	}
	w.Queries = w.Queries[:n*w.Dim]
	w.Filters = w.Filters[:n]
	w.Buckets = w.Buckets[:n]
	w.GroundTruth = w.GroundTruth[:n*w.K]
	w.MatchCount = w.MatchCount[:n]
}

func (w *Workload) row(id int32) []float32 {
	return w.Base[int(id)*w.Dim : (int(id)+1)*w.Dim]
}

// Data is everything loaded from disk once and shared by all workloads of a
// benchmark run.
type Data struct {
	SIFTDir, MTDir string

	Base    []float32
	Dim     int
	Queries []float32 // all SIFT query vectors

	// Multi-tenant labels (nil unless loaded with attributes).
	Attrs        []dataset.Attributes
	QueryTenants []dataset.QueryTenant
	Meta         json.RawMessage
}

// LoadData reads the SIFT vectors and, if withAttrs, the gendata labels.
func LoadData(siftDir, mtDir string, withAttrs bool) (*Data, error) {
	d := &Data{SIFTDir: siftDir, MTDir: mtDir}
	var err error
	var qdim int
	if d.Base, d.Dim, err = dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_base.fvecs")); err != nil {
		return nil, err
	}
	if d.Queries, qdim, err = dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_query.fvecs")); err != nil {
		return nil, err
	}
	if qdim != d.Dim {
		return nil, fmt.Errorf("query dim %d != base dim %d", qdim, d.Dim)
	}
	if !withAttrs {
		return d, nil
	}
	if d.Attrs, err = dataset.ReadAttributesFile(filepath.Join(mtDir, dataset.AttributesFile)); err != nil {
		return nil, err
	}
	if d.QueryTenants, err = dataset.ReadQueriesFile(filepath.Join(mtDir, dataset.QueriesFile)); err != nil {
		return nil, err
	}
	if d.Meta, err = os.ReadFile(filepath.Join(mtDir, dataset.MetaFile)); err != nil {
		return nil, err
	}
	if len(d.Attrs) != len(d.Base)/d.Dim {
		return nil, fmt.Errorf("attributes.csv has %d rows, base has %d vectors", len(d.Attrs), len(d.Base)/d.Dim)
	}
	if len(d.QueryTenants) > len(d.Queries)/d.Dim {
		return nil, fmt.Errorf("queries.csv has %d queries, query file has %d", len(d.QueryTenants), len(d.Queries)/d.Dim)
	}
	return d, nil
}

// SIFTWorkload is unfiltered SIFT1M with its official ground truth.
func SIFTWorkload(d *Data, k int) (*Workload, error) {
	gt, gtDim, err := dataset.ReadIvecsFile(filepath.Join(d.SIFTDir, "sift_groundtruth.ivecs"))
	if err != nil {
		return nil, err
	}
	if k > gtDim {
		return nil, fmt.Errorf("k=%d but SIFT ground truth has only %d neighbours per query", k, gtDim)
	}
	nq, n := len(d.Queries)/d.Dim, len(d.Base)/d.Dim
	w := &Workload{
		Name: "sift-unfiltered", Base: d.Base, Dim: d.Dim, Queries: d.Queries,
		Filters: make([]string, nq), Buckets: make([]string, nq),
		K: k, GroundTruth: make([]int32, nq*k), MatchCount: make([]int, nq),
		Matches: func(int, int32) bool { return true },
	}
	for q := range nq {
		copy(w.GroundTruth[q*k:(q+1)*k], gt[q*gtDim:q*gtDim+k])
		w.MatchCount[q] = n
	}
	return w, nil
}

// MultiTenantWorkload filters every query to one tenant (from queries.csv)
// and groups queries by tenant size bucket. The ground truth is the file
// written by cmd/groundtruth.
func MultiTenantWorkload(d *Data, k int) (*Workload, error) {
	if d.Attrs == nil {
		return nil, fmt.Errorf("multitenant workload needs attributes")
	}
	gtPath := filepath.Join(d.MTDir, fmt.Sprintf("groundtruth_k%d.ivecs", k))
	gt, gtK, err := dataset.ReadIvecsFile(gtPath)
	if err != nil {
		return nil, fmt.Errorf("%w (run: go run ./cmd/groundtruth -k %d)", err, k)
	}
	nq := len(d.QueryTenants)
	if gtK != k || len(gt)/gtK != nq {
		return nil, fmt.Errorf("%s: %d rows of %d, want %d rows of %d", gtPath, len(gt)/gtK, gtK, nq, k)
	}
	tenantSize := map[int]int{}
	for _, a := range d.Attrs {
		tenantSize[a.TenantID]++
	}
	w := &Workload{
		Name: "multitenant", Base: d.Base, Dim: d.Dim, Attrs: d.Attrs,
		Queries: d.Queries[:nq*d.Dim],
		Filters: make([]string, nq), Buckets: make([]string, nq),
		K: k, GroundTruth: gt, MatchCount: make([]int, nq), Meta: d.Meta,
	}
	qts, attrs := d.QueryTenants, d.Attrs
	for q, qt := range qts {
		w.Filters[q] = fmt.Sprintf("tenant_id = %d", qt.TenantID)
		w.Buckets[q] = string(qt.Bucket)
		w.MatchCount[q] = tenantSize[qt.TenantID]
	}
	w.Matches = func(q int, id int32) bool { return attrs[id].TenantID == qts[q].TenantID }
	return w, nil
}

// Selectivities are the fixed filter selectivities of PROJECT.md phase 3.5
// (50%, 10%, 1%, 0.1%, 0.01%) plus intermediate points used to locate the
// planner's crossovers. They are realised as ranges on the uniform price
// column (price is uniform in [0, 1000) and rounded to cents, so price < x
// matches about x/1000 of rows).
var Selectivities = []struct {
	Name     string
	PriceMax float64
}{
	{"50%", 500}, {"25%", 250}, {"10%", 100}, {"5%", 50}, {"2%", 20},
	{"1%", 10}, {"0.5%", 5}, {"0.1%", 1}, {"0.01%", 0.1},
}

// SelectivityWorkload runs the first nq query vectors once per selectivity
// in Selectivities, with filter "price < x", grouped by selectivity. Exact
// ground truth is computed on first use and cached in MTDir.
func SelectivityWorkload(d *Data, k, nq int) (*Workload, error) {
	if d.Attrs == nil {
		return nil, fmt.Errorf("selectivity workload needs attributes")
	}
	nq = min(nq, len(d.Queries)/d.Dim)
	ns := len(Selectivities)
	total := nq * ns

	matching := make([][]int32, ns)
	for i, a := range d.Attrs {
		for s, sel := range Selectivities {
			if a.Price < sel.PriceMax {
				matching[s] = append(matching[s], int32(i))
			}
		}
	}

	w := &Workload{
		Name: "selectivity", Base: d.Base, Dim: d.Dim, Attrs: d.Attrs,
		Queries: make([]float32, 0, total*d.Dim),
		Filters: make([]string, total), Buckets: make([]string, total),
		K: k, MatchCount: make([]int, total), Meta: d.Meta,
	}
	limit := make([]float64, total)
	for s, sel := range Selectivities {
		for q := range nq {
			i := s*nq + q
			w.Queries = append(w.Queries, d.Queries[q*d.Dim:(q+1)*d.Dim]...)
			w.Filters[i] = "price < " + strconv.FormatFloat(sel.PriceMax, 'f', -1, 64)
			w.Buckets[i] = sel.Name
			w.MatchCount[i] = len(matching[s])
			limit[i] = sel.PriceMax
		}
	}
	attrs := d.Attrs
	w.Matches = func(q int, id int32) bool { return attrs[id].Price < limit[q] }

	gtPath := filepath.Join(d.MTDir, fmt.Sprintf("groundtruth_sel%d_k%d_n%d.ivecs", ns, k, nq))
	if gt, gtK, err := dataset.ReadIvecsFile(gtPath); err == nil && gtK == k && len(gt) == total*k {
		w.GroundTruth = gt
		return w, nil
	}
	fmt.Printf("computing selectivity ground truth (%d queries)...\n", total)
	w.GroundTruth, _ = GroundTruth(d.Base, d.Dim, w.Queries, func(i int) []int32 { return matching[i/nq] }, k)
	if err := dataset.WriteIvecsFile(gtPath, w.GroundTruth, k); err != nil {
		return nil, err
	}
	return w, nil
}
