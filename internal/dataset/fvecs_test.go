package dataset

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// makeVecs builds a small .fvecs (float32) or .ivecs (int32) file in memory.
// Each vector is written as: int32 dimension, then dimension 4-byte values,
// all little-endian (the byte order the SIFT files use).
func makeVecs[T value](t *testing.T, vecs [][]T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	for _, v := range vecs {
		if err := binary.Write(&buf, binary.LittleEndian, int32(len(v))); err != nil {
			t.Fatal(err)
		}
		if err := binary.Write(&buf, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

// Happy path: two vectors of three numbers each.
func TestReadFvecs(t *testing.T) {
	buf := makeVecs(t, [][]float32{
		{1, 2, 3},
		{4, 5, 6},
	})

	data, dim, err := ReadFvecs(buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dim != 3 {
		t.Errorf("dim = %d, want 3", dim)
	}
	want := []float32{1, 2, 3, 4, 5, 6} // one long slice: row i starts at i*dim
	if !slices.Equal(data, want) {
		t.Errorf("data = %v, want %v", data, want)
	}
}

// A file that stops in the middle of a vector must be an error,
// not a silently shorter dataset.
func TestReadFvecsTruncated(t *testing.T) {
	buf := makeVecs(t, [][]float32{{1, 2, 3}})
	buf.Truncate(buf.Len() - 2) // cut off half of the last float

	if _, _, err := ReadFvecs(buf); err == nil {
		t.Fatal("expected an error for a truncated file, got nil")
	}
}

// Every vector in a file must have the same dimension.
func TestReadFvecsMixedDimensions(t *testing.T) {
	buf := makeVecs(t, [][]float32{
		{1, 2, 3},
		{4, 5}, // wrong length
	})

	if _, _, err := ReadFvecs(buf); err == nil {
		t.Fatal("expected an error for mixed dimensions, got nil")
	}
}

// ReadFvecsFile should return the same data as ReadFvecs, with the slice
// allocated exactly once (capacity == length).
func TestReadFvecsFile(t *testing.T) {
	buf := makeVecs(t, [][]float32{
		{1, 2, 3},
		{4, 5, 6},
	})
	path := filepath.Join(t.TempDir(), "tiny.fvecs")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	data, dim, err := ReadFvecsFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dim != 3 {
		t.Errorf("dim = %d, want 3", dim)
	}
	want := []float32{1, 2, 3, 4, 5, 6}
	if !slices.Equal(data, want) {
		t.Errorf("data = %v, want %v", data, want)
	}
	if cap(data) != len(data) {
		t.Errorf("cap = %d, len = %d: slice was not preallocated exactly", cap(data), len(data))
	}
}
