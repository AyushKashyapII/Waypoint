package dataset

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadIvecs(t *testing.T) {
	buf := makeVecs(t, [][]int32{
		{7, 3, 9},
		{0, 1, 2},
	})

	data, dim, err := ReadIvecs(buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dim != 3 {
		t.Errorf("dim = %d, want 3", dim)
	}
	if want := []int32{7, 3, 9, 0, 1, 2}; !slices.Equal(data, want) {
		t.Errorf("data = %v, want %v", data, want)
	}
}

func TestReadIvecsTruncated(t *testing.T) {
	buf := makeVecs(t, [][]int32{{1, 2, 3}})
	buf.Truncate(buf.Len() - 2)

	if _, _, err := ReadIvecs(buf); err == nil {
		t.Fatal("expected an error for a truncated file, got nil")
	}
}

func TestReadIvecsFile(t *testing.T) {
	buf := makeVecs(t, [][]int32{{7, 3, 9}, {0, 1, 2}})
	path := filepath.Join(t.TempDir(), "tiny.ivecs")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	data, dim, err := ReadIvecsFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dim != 3 || !slices.Equal(data, []int32{7, 3, 9, 0, 1, 2}) {
		t.Errorf("got dim=%d data=%v", dim, data)
	}
	if cap(data) != len(data) {
		t.Errorf("cap = %d, len = %d: slice was not preallocated exactly", cap(data), len(data))
	}
}
