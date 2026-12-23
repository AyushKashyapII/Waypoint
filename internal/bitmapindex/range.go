package bitmapindex

import (
	"math"
	"slices"
	"sort"

	"github.com/RoaringBitmap/roaring/v2"
)

// rowsPerBin is the target bin size. Smaller bins mean fewer rows to check
// in the two boundary bins of a range, but more bitmaps to union.
const rowsPerBin = 1024

// Range is a binned range index over a float64 column. Bin i holds the rows
// whose value v satisfies splits[i-1] <= v < splits[i] (open-ended at both
// ends). Splits are equal-frequency quantiles chosen at the last rebuild.
// Rows added since then sit in pending and are checked by value; once pending
// grows past an eighth of the binned rows, the bins are rebuilt.
//
// To make wide ranges cheap, every prefixStride-th bin boundary also has a
// cumulative bitmap (prefix[j] = rows of bins [0, j*prefixStride)). A run of
// covered bins is then one AndNot of two prefixes plus at most
// 2*prefixStride single bins, instead of a union of hundreds of bitmaps.
type Range struct {
	splits  []float64
	bins    []*roaring.Bitmap
	prefix  []*roaring.Bitmap
	pending *roaring.Bitmap
	binned  int
}

const prefixStride = 16

// NewRange returns an empty range index.
func NewRange() *Range { return &Range{pending: roaring.New()} }

func (r *Range) binOf(v float64) int {
	return sort.Search(len(r.splits), func(i int) bool { return r.splits[i] > v })
}

// Add records row with value values[row]. values is the whole column; live
// is the set of live rows (used when Add triggers a rebuild).
func (r *Range) Add(row uint32, values []float64, live *roaring.Bitmap) {
	r.pending.Add(row)
	// Rebuilding sorts every value, so it waits until pending is large
	// (chosen, not benchmarked; see DECISIONS.md).
	if p := int(r.pending.GetCardinality()); p > max(4096, r.binned/8) {
		r.Rebuild(values, live)
	}
}

// Remove forgets row, whose value is v.
func (r *Range) Remove(row uint32, v float64) {
	if r.pending.CheckedRemove(row) {
		return
	}
	if len(r.bins) > 0 {
		b := r.binOf(v)
		r.bins[b].Remove(row)
		for j := b/prefixStride + 1; j < len(r.prefix); j++ {
			r.prefix[j].Remove(row)
		}
	}
}

// Rebuild recomputes bins from scratch for the live rows.
func (r *Range) Rebuild(values []float64, live *roaring.Bitmap) {
	rows := live.ToArray()
	n := len(rows)
	r.pending = roaring.New()
	r.binned = n
	if n == 0 {
		r.splits, r.bins = nil, nil
		return
	}
	sorted := make([]float64, n)
	for i, row := range rows {
		sorted[i] = values[row]
	}
	slices.Sort(sorted)
	nbins := min(max(1, n/rowsPerBin), 4096)
	r.splits = r.splits[:0]
	for b := 1; b < nbins; b++ {
		s := sorted[b*n/nbins]
		if len(r.splits) == 0 || s > r.splits[len(r.splits)-1] {
			r.splits = append(r.splits, s)
		}
	}
	members := make([][]uint32, len(r.splits)+1)
	for _, row := range rows { // ascending, so each bin's rows are sorted
		b := r.binOf(values[row])
		members[b] = append(members[b], row)
	}
	r.bins = make([]*roaring.Bitmap, len(members))
	for b, m := range members {
		r.bins[b] = roaring.BitmapOf(m...)
	}
	r.prefix = []*roaring.Bitmap{roaring.New()}
	for j := 1; j*prefixStride <= len(r.bins); j++ {
		p := r.prefix[j-1].Clone()
		for _, bm := range r.bins[(j-1)*prefixStride : j*prefixStride] {
			p.Or(bm)
		}
		r.prefix = append(r.prefix, p)
	}
}

// coveredUnion returns the rows of bins [from, to).
func (r *Range) coveredUnion(from, to int) *roaring.Bitmap {
	jLo := (from + prefixStride - 1) / prefixStride // first prefix boundary >= from
	jHi := to / prefixStride                        // last prefix boundary <= to
	if jHi-jLo < 2 || jHi >= len(r.prefix) {
		return roaring.FastOr(r.bins[from:to]...)
	}
	out := roaring.AndNot(r.prefix[jHi], r.prefix[jLo])
	for _, bm := range r.bins[from : jLo*prefixStride] {
		out.Or(bm)
	}
	for _, bm := range r.bins[jHi*prefixStride : to] {
		out.Or(bm)
	}
	return out
}

// Query returns a new bitmap of rows whose value lies in the interval from lo
// to hi; loInc/hiInc say whether each end is included. Use ±Inf for an open
// end.
func (r *Range) Query(lo, hi float64, loInc, hiInc bool, values []float64) *roaring.Bitmap {
	in := func(v float64) bool {
		if v < lo || (v == lo && !loInc) {
			return false
		}
		return v < hi || (v == hi && hiInc)
	}
	coverFrom, coverTo := -1, -1 // covered bins form one contiguous run
	partial := roaring.New()
	for b, bm := range r.bins {
		binLo, binHi := math.Inf(-1), math.Inf(1) // bin covers [binLo, binHi)
		if b > 0 {
			binLo = r.splits[b-1]
		}
		if b < len(r.splits) {
			binHi = r.splits[b]
		}
		if binHi <= lo || binLo > hi || (binLo == hi && !hiInc) {
			continue // disjoint
		}
		loIn := binLo > lo || (binLo == lo && loInc)
		if loIn && ((binHi <= hi && !math.IsInf(binHi, 1)) || (math.IsInf(binHi, 1) && math.IsInf(hi, 1))) {
			if coverFrom < 0 {
				coverFrom = b
			}
			coverTo = b + 1 // [binLo, binHi) inside the query
			continue
		}
		checkRows(bm, values, in, partial)
	}
	checkRows(r.pending, values, in, partial)
	if coverFrom < 0 {
		return partial
	}
	out := r.coveredUnion(coverFrom, coverTo)
	out.Or(partial)
	return out
}

func checkRows(bm *roaring.Bitmap, values []float64, in func(float64) bool, out *roaring.Bitmap) {
	buf := make([]uint32, 256)
	it := bm.ManyIterator()
	for n := it.NextMany(buf); n > 0; n = it.NextMany(buf) {
		for _, row := range buf[:n] {
			if in(values[row]) {
				out.Add(row)
			}
		}
	}
}

// SizeBytes estimates the index memory.
func (r *Range) SizeBytes() uint64 {
	b := r.pending.GetSizeInBytes() + uint64(len(r.splits))*8
	for _, bm := range r.bins {
		b += bm.GetSizeInBytes() + 48
	}
	return b
}
