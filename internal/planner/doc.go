// Package planner computes selectivity from the filter bitmap and chooses a
// search strategy: pre-filter, post-filter or in-traversal.
//
// TODO (Phase 3.4): thresholds come from measurements, recorded in DECISIONS.md.
package planner
