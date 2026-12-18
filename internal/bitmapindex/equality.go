// Package bitmapindex provides the metadata indexes that turn filter
// predicates into roaring bitmaps of row IDs:
//
//   - Equality: one bitmap per distinct value (for low-cardinality int and
//     string columns such as tenant_id or category). = and IN are a lookup
//     (and a union); int ranges are a union over the sorted keys in range.
//   - Range: equal-frequency value bins, one bitmap per bin (for numeric
//     columns such as price). A range predicate is the union of the bins it
//     fully covers, plus a value check of the rows in the two boundary bins.
//
// Bitmaps returned by Get are shared with the index: callers must not modify
// them. Indexes are not safe for concurrent writes; the collection's lock
// serialises them.
package bitmapindex

import (
	"slices"

	"github.com/RoaringBitmap/roaring/v2"
)

// Equality maps each distinct key to the bitmap of rows holding it.
type Equality struct {
	m    map[int64]*roaring.Bitmap
	keys []int64 // sorted distinct keys, for range queries
}

// NewEquality returns an empty equality index.
func NewEquality() *Equality { return &Equality{m: map[int64]*roaring.Bitmap{}} }

// Add records that row holds key.
func (e *Equality) Add(key int64, row uint32) {
	bm, ok := e.m[key]
	if !ok {
		bm = roaring.New()
		e.m[key] = bm
		i, _ := slices.BinarySearch(e.keys, key)
		e.keys = slices.Insert(e.keys, i, key)
	}
	bm.Add(row)
}

// Remove forgets that row holds key.
func (e *Equality) Remove(key int64, row uint32) {
	if bm, ok := e.m[key]; ok {
		bm.Remove(row)
	}
}

// Get returns the rows holding key (shared; do not modify), or nil.
func (e *Equality) Get(key int64) *roaring.Bitmap { return e.m[key] }

// Union returns a new bitmap of rows holding any of keys.
func (e *Equality) Union(keys []int64) *roaring.Bitmap {
	bms := make([]*roaring.Bitmap, 0, len(keys))
	for _, k := range keys {
		if bm := e.m[k]; bm != nil {
			bms = append(bms, bm)
		}
	}
	return roaring.FastOr(bms...)
}

// Range returns a new bitmap of rows whose key is in [lo, hi].
func (e *Equality) Range(lo, hi int64) *roaring.Bitmap {
	from, _ := slices.BinarySearch(e.keys, lo)
	var bms []*roaring.Bitmap
	for _, k := range e.keys[from:] {
		if k > hi {
			break
		}
		bms = append(bms, e.m[k])
	}
	return roaring.FastOr(bms...)
}

// Cardinality returns the number of distinct keys.
func (e *Equality) Cardinality() int { return len(e.keys) }

// SizeBytes estimates the index memory.
func (e *Equality) SizeBytes() uint64 {
	var b uint64
	for _, bm := range e.m {
		b += bm.GetSizeInBytes() + 48
	}
	return b
}
