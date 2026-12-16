package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/L1ric/waypoint/internal/dataset"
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

// LoadSIFT loads unfiltered SIFT1M with its official ground truth, keeping
// the first k neighbours of each query.
func LoadSIFT(siftDir string, k int) (*Workload, error) {
	base, dim, err := dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_base.fvecs"))
	if err != nil {
		return nil, err
	}
	queries, qdim, err := dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_query.fvecs"))
	if err != nil {
		return nil, err
	}
	gt, gtDim, err := dataset.ReadIvecsFile(filepath.Join(siftDir, "sift_groundtruth.ivecs"))
	if err != nil {
		return nil, err
	}
	if qdim != dim {
		return nil, fmt.Errorf("query dim %d != base dim %d", qdim, dim)
	}
	if k > gtDim {
		return nil, fmt.Errorf("k=%d but SIFT ground truth has only %d neighbours per query", k, gtDim)
	}
	nq, n := len(queries)/dim, len(base)/dim

	w := &Workload{
		Name: "sift-unfiltered", Base: base, Dim: dim, Queries: queries,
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

// LoadMultiTenant loads SIFT1M vectors with the gendata labels in mtDir and
// the ground truth written by cmd/groundtruth. Every query is filtered to
// one tenant and grouped by its tenant's size bucket.
func LoadMultiTenant(siftDir, mtDir string, k int) (*Workload, error) {
	base, dim, err := dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_base.fvecs"))
	if err != nil {
		return nil, err
	}
	queryVecs, qdim, err := dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_query.fvecs"))
	if err != nil {
		return nil, err
	}
	attrs, err := dataset.ReadAttributesFile(filepath.Join(mtDir, dataset.AttributesFile))
	if err != nil {
		return nil, err
	}
	qts, err := dataset.ReadQueriesFile(filepath.Join(mtDir, dataset.QueriesFile))
	if err != nil {
		return nil, err
	}
	gtPath := filepath.Join(mtDir, fmt.Sprintf("groundtruth_k%d.ivecs", k))
	gt, gtK, err := dataset.ReadIvecsFile(gtPath)
	if err != nil {
		return nil, fmt.Errorf("%w (run: go run ./cmd/groundtruth -k %d)", err, k)
	}
	meta, err := os.ReadFile(filepath.Join(mtDir, dataset.MetaFile))
	if err != nil {
		return nil, err
	}

	n, nq := len(base)/dim, len(qts)
	switch {
	case qdim != dim:
		return nil, fmt.Errorf("query dim %d != base dim %d", qdim, dim)
	case len(attrs) != n:
		return nil, fmt.Errorf("attributes.csv has %d rows, base has %d vectors", len(attrs), n)
	case nq > len(queryVecs)/dim:
		return nil, fmt.Errorf("queries.csv has %d queries, query file has %d", nq, len(queryVecs)/dim)
	case gtK != k || len(gt)/gtK != nq:
		return nil, fmt.Errorf("%s: %d rows of %d, want %d rows of %d", gtPath, len(gt)/gtK, gtK, nq, k)
	}

	tenantSize := map[int]int{}
	for _, a := range attrs {
		tenantSize[a.TenantID]++
	}

	w := &Workload{
		Name: "multitenant", Base: base, Dim: dim, Attrs: attrs,
		Queries: queryVecs[:nq*dim],
		Filters: make([]string, nq), Buckets: make([]string, nq),
		K: k, GroundTruth: gt, MatchCount: make([]int, nq),
		Meta: json.RawMessage(meta),
	}
	for q, qt := range qts {
		w.Filters[q] = fmt.Sprintf("tenant_id = %d", qt.TenantID)
		w.Buckets[q] = string(qt.Bucket)
		w.MatchCount[q] = tenantSize[qt.TenantID]
	}
	w.Matches = func(q int, id int32) bool { return attrs[id].TenantID == qts[q].TenantID }
	return w, nil
}
