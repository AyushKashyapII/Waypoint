// Package dataset reads benchmark datasets from disk and generates the
// synthetic multi-tenant dataset.
//
//   - vecs.go, fvecs.go, ivecs.go: readers for .fvecs (float32) and .ivecs
//     (int32) files, as used by SIFT1M.
//   - multitenant.go: tenant/category/price labels for base vectors and a
//     tenant per query vector (see cmd/gendata and DECISIONS.md).
//
// TODO (Phase 0): loaders for attributes.csv and queries.csv, for the runner.
package dataset
