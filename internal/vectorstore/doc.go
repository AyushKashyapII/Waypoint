// Package vectorstore holds all vectors in one contiguous []float32
// (row i at offset i*dim), maps external IDs to internal row numbers, and
// tracks deleted rows with tombstones.
//
// TODO (Phase 1).
package vectorstore
