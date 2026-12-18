package bitmapindex

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
)

func TestRangeMatchesScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	const n = 120_000 // > 48 bins, so the prefix-bitmap path runs
	values := make([]float64, 0, n)
	live := roaring.New()
	r := NewRange()
	for i := range n {
		v := math.Round(rng.Float64()*1000*100) / 100
		if i%50 == 0 {
			v = 42 // a heavy duplicate
		}
		values = append(values, v)
		live.Add(uint32(i))
		r.Add(uint32(i), values, live)
	}
	// Delete some rows.
	for i := 0; i < n; i += 7 {
		live.Remove(uint32(i))
		r.Remove(uint32(i), values[i])
	}
	inf := math.Inf(1)
	cases := []struct {
		lo, hi       float64
		loInc, hiInc bool
	}{
		{-inf, 500, false, false}, {-inf, 0.1, false, false}, {42, 42, true, true},
		{42, inf, false, false}, {10, 20, true, false}, {999.99, inf, true, false},
		{-inf, inf, false, false}, {300, 300.5, false, true},
	}
	for _, c := range cases {
		got := r.Query(c.lo, c.hi, c.loInc, c.hiInc, values)
		want := roaring.New()
		for i, v := range values {
			ok := (v > c.lo || (c.loInc && v == c.lo)) && (v < c.hi || (c.hiInc && v == c.hi))
			if ok && live.Contains(uint32(i)) {
				want.Add(uint32(i))
			}
		}
		if !got.Equals(want) {
			t.Errorf("range %+v: got %d rows, want %d", c, got.GetCardinality(), want.GetCardinality())
		}
	}
}

func TestEquality(t *testing.T) {
	e := NewEquality()
	for i := range 100 {
		e.Add(int64(i%10), uint32(i))
	}
	e.Remove(3, 13)
	if got := e.Get(3).GetCardinality(); got != 9 {
		t.Errorf("key 3: %d rows, want 9", got)
	}
	if got := e.Union([]int64{1, 2, 99}).GetCardinality(); got != 20 {
		t.Errorf("union: %d rows, want 20", got)
	}
	if got := e.Range(2, 4).GetCardinality(); got != 29 {
		t.Errorf("range: %d rows, want 29", got)
	}
}
