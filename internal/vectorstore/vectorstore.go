// Package vectorstore holds all vectors of a collection in one contiguous
// []float32 (row r at data[r*dim:(r+1)*dim]), maps external uint64 IDs to
// internal row numbers, and tracks deleted rows with a tombstone bitmap.
//
// Rows are append-only: a deleted row keeps its slot (and its place in the
// HNSW graph) and is only marked dead. Re-inserting a deleted ID creates a
// new row.
//
// A Store is not safe for concurrent writes; the collection serialises them.
// Concurrent reads are safe while no write is in progress.
package vectorstore

import (
	"fmt"

	"github.com/RoaringBitmap/roaring/v2"
)

// Store is the vector storage of one collection.
type Store struct {
	dim  int
	data []float32
	ids  []uint64          // row -> external ID
	rows map[uint64]uint32 // external ID -> live row
	live *roaring.Bitmap   // rows that are not deleted
}

// New returns an empty store for vectors of length dim.
func New(dim int) *Store {
	return &Store{dim: dim, rows: map[uint64]uint32{}, live: roaring.New()}
}

// Dim returns the vector length.
func (s *Store) Dim() int { return s.dim }

// Reserve grows capacity for n more rows, so bulk loads copy the data once.
func (s *Store) Reserve(n int) {
	// Grow by at least 25% so that many small batches cost amortised O(1)
	// per row. Growing to exactly the needed size made every insert batch
	// copy the whole vector array (512 MB for SIFT1M).
	if need := (len(s.ids) + n) * s.dim; need > cap(s.data) {
		data := make([]float32, len(s.data), max(need, cap(s.data)+cap(s.data)/4))
		copy(data, s.data)
		s.data = data
	}
	if need := len(s.ids) + n; need > cap(s.ids) {
		ids := make([]uint64, len(s.ids), max(need, cap(s.ids)+cap(s.ids)/4))
		copy(ids, s.ids)
		s.ids = ids
	}
}

// Add appends a vector under external ID id and returns its row. It fails if
// id is already live or the vector has the wrong length.
func (s *Store) Add(id uint64, v []float32) (uint32, error) {
	if len(v) != s.dim {
		return 0, fmt.Errorf("vector has %d dimensions, collection has %d", len(v), s.dim)
	}
	if _, ok := s.rows[id]; ok {
		return 0, fmt.Errorf("id %d already exists", id)
	}
	if len(s.ids) >= 1<<32-1 {
		return 0, fmt.Errorf("collection is full")
	}
	row := uint32(len(s.ids))
	s.data = append(s.data, v...)
	s.ids = append(s.ids, id)
	s.rows[id] = row
	s.live.Add(row)
	return row, nil
}

// Delete marks id's row as deleted. It returns the row and whether id was live.
func (s *Store) Delete(id uint64) (uint32, bool) {
	row, ok := s.rows[id]
	if !ok {
		return 0, false
	}
	delete(s.rows, id)
	s.live.Remove(row)
	return row, true
}

// Row returns the live row of external ID id.
func (s *Store) Row(id uint64) (uint32, bool) {
	row, ok := s.rows[id]
	return row, ok
}

// ID returns the external ID stored in row.
func (s *Store) ID(row uint32) uint64 { return s.ids[row] }

// Vector returns row's vector. The slice aliases the store; do not modify it.
func (s *Store) Vector(row uint32) []float32 {
	off := int(row) * s.dim
	return s.data[off : off+s.dim : off+s.dim]
}

// Data returns all vectors back to back, deleted rows included.
func (s *Store) Data() []float32 { return s.data }

// Len returns the number of rows, deleted rows included.
func (s *Store) Len() int { return len(s.ids) }

// LiveCount returns the number of rows that are not deleted.
func (s *Store) LiveCount() int { return int(s.live.GetCardinality()) }

// Live returns the bitmap of live rows. The caller must not modify it.
func (s *Store) Live() *roaring.Bitmap { return s.live }

// IsLive reports whether row is not deleted.
func (s *Store) IsLive(row uint32) bool { return s.live.Contains(row) }

// HasDeletes reports whether any row has been deleted.
func (s *Store) HasDeletes() bool { return s.LiveCount() != s.Len() }

// MemoryBytes estimates the memory held by the store.
func (s *Store) MemoryBytes() uint64 {
	return uint64(cap(s.data))*4 + uint64(cap(s.ids))*8 +
		uint64(len(s.rows))*24 + s.live.GetSizeInBytes()
}
