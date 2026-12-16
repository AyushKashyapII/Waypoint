// Package bitmapindex keeps one roaring bitmap per distinct value for
// low-cardinality columns, and a sorted structure that answers range
// predicates (<, <=, >, >=) as bitmaps.
//
// TODO (Phase 3.1). Dependency: github.com/RoaringBitmap/roaring (add when needed).
package bitmapindex
