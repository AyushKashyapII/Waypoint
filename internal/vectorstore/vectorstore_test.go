package vectorstore

import (
	"slices"
	"testing"
)

func TestStore(t *testing.T) {
	s := New(2)
	s.Reserve(3)
	for i, id := range []uint64{100, 200, 300} {
		row, err := s.Add(id, []float32{float32(i), float32(i) + 0.5})
		if err != nil || row != uint32(i) {
			t.Fatalf("Add(%d) = %d, %v", id, row, err)
		}
	}
	if _, err := s.Add(200, []float32{1, 2}); err == nil {
		t.Error("duplicate id accepted")
	}
	if _, err := s.Add(400, []float32{1}); err == nil {
		t.Error("wrong dimension accepted")
	}
	if got := s.Vector(1); !slices.Equal(got, []float32{1, 1.5}) {
		t.Errorf("Vector(1) = %v", got)
	}

	row, ok := s.Delete(200)
	if !ok || row != 1 || s.IsLive(1) || s.LiveCount() != 2 || s.Len() != 3 {
		t.Fatalf("after delete: row=%d ok=%v live=%d len=%d", row, ok, s.LiveCount(), s.Len())
	}
	if _, ok := s.Delete(200); ok {
		t.Error("second delete reported success")
	}
	// Re-inserting a deleted ID creates a new row.
	row, err := s.Add(200, []float32{9, 9})
	if err != nil || row != 3 || s.ID(3) != 200 {
		t.Fatalf("re-insert: row=%d err=%v", row, err)
	}
}

// Small batches must not reallocate (and copy) the vector array every time:
// that made each 50-row insert into a 1M-row store copy 512 MB.
func TestReserveAmortised(t *testing.T) {
	s := New(4)
	reallocs, lastCap := 0, -1
	for i := range 10_000 {
		s.Reserve(1)
		if c := cap(s.Data()); c != lastCap {
			reallocs++
			lastCap = c
		}
		if _, err := s.Add(uint64(i), []float32{1, 2, 3, 4}); err != nil {
			t.Fatal(err)
		}
	}
	if reallocs > 50 {
		t.Fatalf("%d reallocations for 10,000 single-row inserts, want amortised growth", reallocs)
	}
}
