// Package dataset reads benchmark datasets from disk.
//
// TODO (Phase 0):
//   - Read .fvecs files (each record: int32 dimension, then that many float32).
//   - Read .ivecs files (same layout, int32 values; used for ground truth).
//   - Read and write the synthetic multi-tenant dataset produced by cmd/gendata.
//
// Before writing the reader: work out the expected size of sift_base.fvecs
// from the layout above and compare it with the real file.
package dataset
