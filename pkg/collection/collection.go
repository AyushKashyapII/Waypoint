// Package collection is the public library API. It ties together the vector
// store, metadata, indexes, filter evaluation, planner and executor.
//
// The shapes below follow PROJECT.md section 6. They are placeholders: change
// them freely as the design firms up.
package collection

import "errors"

// ErrNotImplemented is returned by every method until it is built.
var ErrNotImplemented = errors.New("collection: not implemented")

// Config describes a collection. TODO: metric, schema, HNSW params.
type Config struct {
	Name      string
	Dimension int
}

// Row is one stored item. TODO: attributes.
type Row struct {
	ID     uint64
	Vector []float32
}

// Result is one search hit.
type Result struct {
	ID       uint64
	Distance float32
}

// SearchOptions tunes a single search. TODO: efSearch override, forced strategy.
type SearchOptions struct{}

// SearchInfo explains how a search ran. TODO: strategy, matching count,
// selectivity, nodes visited, distance computations, time taken.
type SearchInfo struct{}

// Stats summarises a collection. TODO.
type Stats struct{}

// Collection is an in-memory vector collection.
type Collection struct {
	cfg Config
}

// New creates an empty collection.
func New(cfg Config) (*Collection, error) {
	return nil, ErrNotImplemented
}

// Insert adds rows.
func (c *Collection) Insert(rows []Row) error { return ErrNotImplemented }

// Delete tombstones rows by ID.
func (c *Collection) Delete(ids []uint64) error { return ErrNotImplemented }

// Search returns the k nearest rows that match filter ("" means no filter).
func (c *Collection) Search(query []float32, k int, filter string, opts SearchOptions) ([]Result, SearchInfo, error) {
	return nil, SearchInfo{}, ErrNotImplemented
}

// Stats reports collection statistics.
func (c *Collection) Stats() Stats { return Stats{} }

// Close releases resources.
func (c *Collection) Close() error { return nil }
