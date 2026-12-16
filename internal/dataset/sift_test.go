package dataset

import (
	"os"
	"path/filepath"
	"testing"
)

// siftDir is where bench/download instructions put SIFT1M, relative to this
// package. The test is skipped when the files are not there (e.g. in CI).
var siftDir = filepath.Join("..", "..", "data", "sift")

func requireFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(siftDir, name)
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not found; download SIFT1M into data/sift to run this test", path)
	}
	return path
}

// TestSIFT1M loads the real dataset and checks the documented shapes:
// 1,000,000 base vectors and 10,000 queries of dimension 128, and 100 true
// neighbours per query whose IDs all point at real base vectors.
func TestSIFT1M(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 500 MB load in -short mode")
	}
	cases := []struct {
		file    string
		wantN   int
		wantDim int
	}{
		{"sift_base.fvecs", 1_000_000, 128},
		{"sift_query.fvecs", 10_000, 128},
	}
	for _, c := range cases {
		data, dim, err := ReadFvecsFile(requireFile(t, c.file))
		if err != nil {
			t.Fatal(err)
		}
		if dim != c.wantDim || len(data)/dim != c.wantN {
			t.Errorf("%s: got %d vectors of dim %d, want %d of dim %d",
				c.file, len(data)/dim, dim, c.wantN, c.wantDim)
		}
	}

	gt, k, err := ReadIvecsFile(requireFile(t, "sift_groundtruth.ivecs"))
	if err != nil {
		t.Fatal(err)
	}
	if k != 100 || len(gt)/k != 10_000 {
		t.Errorf("groundtruth: got %d rows of %d, want 10000 rows of 100", len(gt)/k, k)
	}
	for i, id := range gt {
		if id < 0 || id >= 1_000_000 {
			t.Fatalf("groundtruth[%d] = %d: not a valid base vector ID", i, id)
		}
	}
}
