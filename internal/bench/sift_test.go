package bench

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

// TestGroundTruthAgainstSIFT runs GroundTruth without a filter (every row is
// a candidate) and checks it against the official SIFT1M ground truth. If our
// brute force is right, the top 10 must match. Skipped if the data is absent.
func TestGroundTruthAgainstSIFT(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping SIFT1M check in -short mode")
	}
	dir := filepath.Join("..", "..", "data", "sift")
	if _, err := os.Stat(filepath.Join(dir, "sift_base.fvecs")); err != nil {
		t.Skip("SIFT1M not found in data/sift")
	}
	base, dim, err := dataset.ReadFvecsFile(filepath.Join(dir, "sift_base.fvecs"))
	if err != nil {
		t.Fatal(err)
	}
	queries, _, err := dataset.ReadFvecsFile(filepath.Join(dir, "sift_query.fvecs"))
	if err != nil {
		t.Fatal(err)
	}
	official, gtDim, err := dataset.ReadIvecsFile(filepath.Join(dir, "sift_groundtruth.ivecs"))
	if err != nil {
		t.Fatal(err)
	}

	const nq, k = 100, 10 // 100 queries x 1M rows: a few seconds
	all := make([]int32, len(base)/dim)
	for i := range all {
		all[i] = int32(i)
	}
	ids, dists := GroundTruth(base, dim, queries[:nq*dim], func(int) []int32 { return all }, k)

	mismatches := 0
	for q := range nq {
		got := ids[q*k : (q+1)*k]
		want := official[q*gtDim : q*gtDim+k]
		if slices.Equal(got, want) {
			continue
		}
		// A different order is acceptable only where distances tie.
		for i := range k {
			if got[i] != want[i] {
				dWant := l2sq(queries[q*dim:(q+1)*dim], base[int(want[i])*dim:(int(want[i])+1)*dim])
				if dWant != dists[q*k+i] {
					mismatches++
					t.Errorf("query %d rank %d: got id %d (d=%v), official %d (d=%v)",
						q, i, got[i], dists[q*k+i], want[i], dWant)
				}
			}
		}
	}
	if mismatches == 0 {
		t.Logf("all %d queries match the official ground truth (up to ties)", nq)
	}
}
