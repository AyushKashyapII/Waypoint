package bench

import (
	"encoding/csv"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

// tinyWorkload builds a small multi-tenant workload with exact ground truth:
// 2,000 rows over 4 tenants (one of them with only 5 rows, fewer than k).
func tinyWorkload(t *testing.T) *Workload {
	t.Helper()
	const n, dim, nq, k = 2000, 8, 40, 10
	rng := rand.New(rand.NewPCG(3, 4))

	base := make([]float32, n*dim)
	for i := range base {
		base[i] = rng.Float32()
	}
	queries := make([]float32, nq*dim)
	for i := range queries {
		queries[i] = rng.Float32()
	}
	attrs := make([]dataset.Attributes, n)
	rowsByTenant := make([][]int32, 4)
	for i := range attrs {
		tenant := 1 + i%3 // tenants 1-3 share most rows
		if i < 5 {
			tenant = 0 // tenant 0: 5 rows
		}
		attrs[i].TenantID = tenant
		rowsByTenant[tenant] = append(rowsByTenant[tenant], int32(i))
	}
	tenantOf := make([]int, nq)
	for q := range tenantOf {
		tenantOf[q] = q % 4
	}
	cands := func(q int) []int32 { return rowsByTenant[tenantOf[q]] }
	gt, _ := GroundTruth(base, dim, queries, cands, k)

	w := &Workload{
		Name: "tiny", Base: base, Dim: dim, Attrs: attrs, Queries: queries,
		Filters: make([]string, nq), Buckets: make([]string, nq),
		K: k, GroundTruth: gt, MatchCount: make([]int, nq),
		Matches: func(q int, id int32) bool { return attrs[id].TenantID == tenantOf[q] },
	}
	for q := range nq {
		w.MatchCount[q] = len(cands(q))
		w.Buckets[q] = "large"
		if tenantOf[q] == 0 {
			w.Buckets[q] = "small"
		}
	}
	return w
}

// fakeIndex answers with a function of the query number. The runner sends
// queries by vector, so it finds the query number by matching the vector.
type fakeIndex struct {
	w      *Workload
	answer func(q int) []int32
}

func (f *fakeIndex) Name() string                                     { return "fake" }
func (f *fakeIndex) Params() map[string]any                           { return map[string]any{"x": 1} }
func (f *fakeIndex) Build([]float32, int, []dataset.Attributes) error { return nil }
func (f *fakeIndex) Search(query []float32, k int, filter string) ([]int32, error) {
	for q := range f.w.NumQueries() {
		if &f.w.Queries[q*f.w.Dim] == &query[0] {
			return f.answer(q), nil
		}
	}
	panic("unknown query")
}

func validIDs(w *Workload, q int) []int32 {
	var out []int32
	for _, id := range w.GroundTruth[q*w.K : (q+1)*w.K] {
		if id >= 0 {
			out = append(out, id)
		}
	}
	return out
}

func TestRunOracleScoresPerfect(t *testing.T) {
	w := tinyWorkload(t)
	idx := &fakeIndex{w: w, answer: func(q int) []int32 { return validIDs(w, q) }}
	res, err := Run(idx, w, RunConfig{Concurrency: 4})
	if err != nil {
		t.Fatal(err)
	}
	if res.Overall.Recall != 1 || res.Overall.FullResultRate != 1 || res.Overall.InvalidResults != 0 {
		t.Errorf("oracle: %+v, want recall 1, full 1, invalid 0", res.Overall)
	}
	// The 5-row tenant can only ever return 5: that must still be a full result.
	if res.ByBucket["small"].FullResultRate != 1 {
		t.Errorf("small tenant full-result rate = %v, want 1", res.ByBucket["small"].FullResultRate)
	}
}

func TestRunEmptyScoresZero(t *testing.T) {
	w := tinyWorkload(t)
	idx := &fakeIndex{w: w, answer: func(int) []int32 { return nil }}
	res, err := Run(idx, w, RunConfig{Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if res.Overall.Recall != 0 || res.Overall.FullResultRate != 0 {
		t.Errorf("empty: %+v, want recall 0, full 0", res.Overall)
	}
}

func TestScoreQuery(t *testing.T) {
	w := tinyWorkload(t)
	q := 1 // a large tenant
	truth := validIDs(w, q)

	// Wrong tenant, duplicate and out-of-range IDs are invalid, not hits.
	wrongTenant := int32(0) // row 0 belongs to tenant 0
	got := append([]int32{wrongTenant, truth[0], truth[0], -5}, truth[1:5]...)
	s := scoreQuery(w, q, got)
	if s.invalid != 3 {
		t.Errorf("invalid = %d, want 3", s.invalid)
	}
	if want := 5.0 / 10; math.Abs(s.recall-want) > 1e-9 {
		t.Errorf("recall = %v, want %v", s.recall, want)
	}
	if s.full {
		t.Error("5 valid results out of 10 should not be a full result")
	}
}

func TestPercentile(t *testing.T) {
	v := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	for _, c := range []struct{ p, want float64 }{{0.5, 5}, {0.9, 9}, {0.99, 10}, {1, 10}} {
		if got := percentile(v, c.p); got != c.want {
			t.Errorf("p%v = %v, want %v", c.p, got, c.want)
		}
	}
}

func TestReportWrite(t *testing.T) {
	w := tinyWorkload(t)
	res, err := Run(&DummyIndex{}, w, RunConfig{Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for range 2 { // second write appends rows without a second header
		if _, err := NewReport(res, w).Write(dir); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(filepath.Join(dir, "summary.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// header + 2 runs x (all, large, small)
	if len(rows) != 7 || rows[0][0] != "date" {
		t.Errorf("summary.csv has %d rows (first %v), want 7 with header", len(rows), rows[0])
	}
}
