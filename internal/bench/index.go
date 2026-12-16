package bench

// Index is what the runner benchmarks. Every system under test (dummy, flat,
// HNSW, the full collection, pgvector) gets an adapter that satisfies it.
//
// TODO (Phase 0): this is a placeholder shape, not a decision. Before you
// fill it in, settle the open question: should Search take a precomputed
// filter bitmap, a filter string, or both? Think about how the pgvector
// adapter and the dummy index would each use it, and record the choice in
// DECISIONS.md.
type Index interface {
	// Name identifies the system in results files.
	Name() string
}
