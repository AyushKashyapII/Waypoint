package bench

import "github.com/AyushKashyapII/Waypoint/internal/dataset"

// Index is what the runner benchmarks. Every system under test (dummy, flat,
// HNSW, the full collection, pgvector) gets an adapter that satisfies it.
//
// Row IDs are positions in the base vector file (0 .. n-1), the same IDs the
// ground truth uses.
type Index interface {
	// Name identifies the system in results files.
	Name() string

	// Params returns the settings that affect results (e.g. M, efSearch).
	// They are recorded in every results file.
	Params() map[string]any

	// Build loads all base vectors (row i at vectors[i*dim:]) and their
	// attributes. attrs is nil for workloads without metadata. Build is timed.
	Build(vectors []float32, dim int, attrs []dataset.Attributes) error

	// Search returns the IDs of up to k rows nearest to query among the rows
	// matching filter, closest first. filter uses the expression syntax in
	// README.md ("Filter syntax"); "" means no filter. The index evaluates the filter
	// itself, so that cost is part of the measured latency.
	//
	// Search must be safe for concurrent use.
	Search(query []float32, k int, filter string) ([]int32, error)
}
