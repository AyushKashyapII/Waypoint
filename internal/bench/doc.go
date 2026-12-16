// Package bench is the benchmark harness: it builds an index, runs queries,
// and computes the metrics listed in PROJECT.md section 7.
//
// TODO (Phase 0):
//   - The Index interface the runner calls (see index.go).
//   - Ground-truth generation (exact top-k over matching rows), saved to disk.
//   - Runner: timed build, queries at a fixed concurrency.
//   - Metrics: recall@10, full-result rate, p50/p95/p99, QPS, build time, RSS.
//   - Results writer: CSV/JSON in results/ with commit, machine, Go version, date.
//   - A dummy index that returns random IDs.
package bench
