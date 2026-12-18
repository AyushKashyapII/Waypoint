package collection

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/AyushKashyapII/Waypoint/internal/distance"
)

const dim = 16

func testCollection(t *testing.T, index, metric string, n int) (*Collection, []Row) {
	t.Helper()
	c, err := New(Config{
		Name: "t", Dimension: dim, Metric: metric, Index: index,
		Schema: []Column{
			{Name: "tenant_id", Type: "int", Indexed: true},
			{Name: "category", Type: "string", Indexed: true},
			{Name: "price", Type: "float", Indexed: true},
		},
		HNSW: HNSWConfig{M: 12, EfConstruction: 100, EfSearch: 64},
	})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(8, 8))
	rows := make([]Row, n)
	for i := range rows {
		v := make([]float32, dim)
		for j := range v {
			v[j] = rng.Float32()
		}
		tenant := 0
		switch {
		case i%100 == 0:
			tenant = 1 // 1%
		case i%10 == 0:
			tenant = 2 // ~9%
		default:
			tenant = 3 + i%2
		}
		rows[i] = Row{ID: uint64(1000 + i), Vector: v, Attributes: map[string]any{
			"tenant_id": tenant, "category": fmt.Sprintf("c%d", i%5), "price": float64(i % 1000),
		}}
	}
	if err := c.Insert(rows); err != nil {
		t.Fatal(err)
	}
	return c, rows
}

// exact computes the true top k among rows passing keep.
func exact(rows []Row, metric distance.Metric, q []float32, k int, keep func(Row) bool) []uint64 {
	type hit struct {
		id uint64
		d  float32
	}
	f := metric.Func()
	qq := slices.Clone(q)
	if metric.Normalizes() {
		distance.Normalize(qq)
	}
	var hits []hit
	for _, r := range rows {
		if !keep(r) {
			continue
		}
		v := slices.Clone(r.Vector)
		if metric.Normalizes() {
			distance.Normalize(v)
		}
		hits = append(hits, hit{r.ID, f(qq, v)})
	}
	sort.Slice(hits, func(i, j int) bool {
		return hits[i].d < hits[j].d || (hits[i].d == hits[j].d && hits[i].id < hits[j].id)
	})
	out := []uint64{}
	for _, h := range hits[:min(k, len(hits))] {
		out = append(out, h.id)
	}
	return out
}

func recallOf(got []Result, want []uint64) float64 {
	if len(want) == 0 {
		return 1
	}
	set := map[uint64]bool{}
	for _, w := range want {
		set[w] = true
	}
	hits := 0
	for _, r := range got {
		if set[r.ID] {
			hits++
		}
	}
	return float64(hits) / float64(len(want))
}

func TestFilteredStrategies(t *testing.T) {
	c, rows := testCollection(t, "hnsw", "l2", 5000)
	rng := rand.New(rand.NewPCG(9, 9))
	filters := map[string]func(Row) bool{
		"tenant_id = 1": func(r Row) bool { return r.Attributes["tenant_id"] == 1 },
		"tenant_id = 2": func(r Row) bool { return r.Attributes["tenant_id"] == 2 },
		"tenant_id IN (3, 4) AND category != \"c0\"": func(r Row) bool { return r.Attributes["tenant_id"].(int) >= 3 && r.Attributes["category"] != "c0" },
		"price < 50": func(r Row) bool { return r.Attributes["price"].(float64) < 50 },
		"":           func(Row) bool { return true },
	}
	for expr, keep := range filters {
		for _, strategy := range []string{"auto", "pre", "post", "in"} {
			var total float64
			const nq = 30
			for range nq {
				q := make([]float32, dim)
				for i := range q {
					q[i] = rng.Float32()
				}
				got, info, err := c.Search(q, 10, expr, SearchOptions{Strategy: strategy})
				if err != nil {
					t.Fatalf("%q/%s: %v", expr, strategy, err)
				}
				for _, r := range got {
					if !keep(rows[r.ID-1000]) {
						t.Fatalf("%q/%s: result %d does not match", expr, strategy, r.ID)
					}
				}
				want := exact(rows, distance.L2, q, 10, keep)
				if len(got) != len(want) {
					t.Fatalf("%q/%s (%s): %d results, want %d", expr, strategy, info.Strategy, len(got), len(want))
				}
				total += recallOf(got, want)
			}
			if r := total / nq; r < 0.9 || (strategy == "pre" && r != 1) {
				t.Errorf("%q/%s: recall %.3f", expr, strategy, r)
			}
		}
	}
}

func TestDeleteAndReinsert(t *testing.T) {
	c, rows := testCollection(t, "hnsw", "l2", 2000)
	q := rows[5].Vector
	got, _, _ := c.Search(q, 1, "", SearchOptions{})
	if got[0].ID != rows[5].ID {
		t.Fatalf("nearest to row 5's own vector is %d", got[0].ID)
	}
	if n, _ := c.Delete([]uint64{rows[5].ID, 999999}); n != 1 {
		t.Fatalf("deleted %d rows, want 1", n)
	}
	for _, strategy := range []string{"auto", "pre", "post", "in"} {
		got, _, _ = c.Search(q, 10, "", SearchOptions{Strategy: strategy})
		for _, r := range got {
			if r.ID == rows[5].ID {
				t.Fatalf("%s: deleted row returned", strategy)
			}
		}
		got, _, _ = c.Search(q, 10, "tenant_id >= 0", SearchOptions{Strategy: strategy})
		for _, r := range got {
			if r.ID == rows[5].ID {
				t.Fatalf("%s: deleted row returned by filtered search", strategy)
			}
		}
	}
	if s := c.Stats(); s.Live != 1999 || s.Deleted != 1 {
		t.Errorf("stats: %+v", s)
	}
	// Re-insert under the same ID.
	if err := c.Insert([]Row{{ID: rows[5].ID, Vector: q, Attributes: map[string]any{"tenant_id": 9}}}); err != nil {
		t.Fatal(err)
	}
	got, info, _ := c.Search(q, 1, "tenant_id = 9", SearchOptions{IncludeAttributes: true})
	if len(got) != 1 || got[0].ID != rows[5].ID || info.MatchingCount != 1 || got[0].Attributes["tenant_id"] != int64(9) {
		t.Fatalf("re-inserted row: %+v %+v", got, info)
	}
}

func TestCosineAndFlat(t *testing.T) {
	for _, index := range []string{"hnsw", "flat"} {
		c, rows := testCollection(t, index, "cosine", 1000)
		q := rows[3].Vector
		got, _, err := c.Search(q, 10, "category = \"c1\"", SearchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		want := exact(rows, distance.Cosine, q, 10, func(r Row) bool { return r.Attributes["category"] == "c1" })
		if r := recallOf(got, want); r < 0.9 {
			t.Errorf("%s cosine recall %.2f", index, r)
		}
	}
}

func TestErrors(t *testing.T) {
	c, rows := testCollection(t, "hnsw", "l2", 10)
	if err := c.Insert([]Row{{ID: rows[0].ID, Vector: rows[0].Vector}}); err == nil {
		t.Error("duplicate id accepted")
	}
	if err := c.Insert([]Row{{ID: 1, Vector: []float32{1}}}); err == nil {
		t.Error("wrong dimension accepted")
	}
	if err := c.Insert([]Row{{ID: 2, Vector: rows[0].Vector, Attributes: map[string]any{"tenant_id": "x"}}}); err == nil {
		t.Error("wrong attribute type accepted")
	}
	if s := c.Stats(); s.Rows != 10 {
		t.Errorf("rejected inserts changed the collection: %d rows", s.Rows)
	}
	for _, f := range []string{"nope = 1", "tenant_id = ", "category < \"a\""} {
		if _, _, err := c.Search(rows[0].Vector, 5, f, SearchOptions{}); err == nil {
			t.Errorf("filter %q accepted", f)
		}
	}
	if _, _, err := c.Search(rows[0].Vector, 5, "", SearchOptions{Strategy: "bogus"}); err == nil {
		t.Error("bad strategy accepted")
	}
	c.Close()
	if _, _, err := c.Search(rows[0].Vector, 5, "", SearchOptions{}); err != ErrClosed {
		t.Errorf("search after close: %v", err)
	}
}
