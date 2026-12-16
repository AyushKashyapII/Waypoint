# Project Brief: A Vector Database with Filter-Aware Search (Go)

This file is the single source of truth for this project. Read it fully before
starting any task. It explains what we are building, why, how it is structured,
every phase with its tasks and "done when" checks, and the rules for working on it.


====================================================================
1. PURPOSE
====================================================================

We are building a small, single-node vector database in Go, from scratch.

Its headline feature is FILTERED VECTOR SEARCH THAT STAYS FAST AND CORRECT:
"find the 10 vectors most similar to this query, but only among rows that match
this filter" (for example, only one customer's documents).

The project ends with a fair, reproducible benchmark against pgvector on exactly
the workloads where filtered search is known to fail.

This is a learning and portfolio project, not a product. The goal is to:
  - understand vector search and database internals deeply by building them;
  - solve one real, documented problem well;
  - prove the result with honest numbers that anyone can rerun.

One-sentence pitch (numbers filled in only after Phase 6 measures them):
  "I built a vector database from scratch in Go, with HNSW and a query planner
   that picks the right filtering strategy per query. On multi-tenant filtered
   search it returns full results at [X] ms p99, where default pgvector returns
   [Y] of 10 results."

Never put a number in the README or write-up that was not measured by the
benchmark harness.


====================================================================
2. THE PROBLEM WE ARE SOLVING
====================================================================

Many AI products (RAG chatbots, agent memory, internal search) store many
customers' data in ONE table and search it per customer.

Example:
  - A support chatbot used by 1,000 companies stores 5 million help articles.
  - Each row has: an embedding vector, company_id, language, and other fields.
  - A user at Company 42 (only 800 articles) asks "How do I reset my password?"
  - The app needs the 10 most similar articles AMONG COMPANY 42's ARTICLES ONLY.

Why approximate search breaks here:
  - An HNSW index finds the nearest neighbours across ALL 5 million rows first.
  - With default pgvector settings, HNSW returns about 40 candidates
    (hnsw.ef_search = 40), and only then applies the WHERE filter.
  - Most of those 40 belong to other companies, so after filtering, the query may
    return 0-3 rows instead of 10. No error is raised. The chatbot just answers
    badly.
  - pgvector 0.8+ has "iterative index scans" that keep searching, but they are
    off by default and their cost grows as the filter gets narrower, up to a cap
    (hnsw.max_scan_tuples).

Our solution:
  1. Evaluate the filter into an exact set of matching row IDs (a bitmap).
  2. Count how many rows match (selectivity).
  3. A planner picks the best search strategy for that selectivity:
       - very few matches  -> compare only those vectors directly (exact, fast);
       - most rows match   -> normal HNSW, drop the few non-matches;
       - in between        -> walk the HNSW graph but only collect matching rows.
  4. Every query returns a complete, correct top-k, quickly.

Real systems do similar things (Qdrant's planner chooses between full scan,
payload-index retrieval, filterable HNSW and ACORN; Milvus mixes exact and
approximate execution). We are building our own version to learn it deeply and
measure it honestly.


====================================================================
3. SCOPE
====================================================================

IN SCOPE
  - Single node, single process.
  - Go library first (package API), then a thin HTTP or gRPC server on top.
  - Float32 vectors, fixed dimension per collection.
  - Distance metrics: L2, inner product, cosine.
  - Indexes: flat (brute force) and HNSW.
  - Metadata columns: int, string, float. Filters with =, IN, <, <=, >, >=,
    AND, OR, NOT.
  - Filtering strategies: pre-filter, post-filter, in-traversal; a planner.
  - Durability: write-ahead log, snapshots, crash recovery, deletes, compaction.
  - A benchmark harness and a fair comparison with pgvector.

OUT OF SCOPE (state these in the README as deliberate choices)
  - Distribution, replication, sharding.
  - SQL or any query language beyond a simple filter expression.
  - Quantization (PQ, binary) and GPU search. (Possible later extensions.)
  - Transactions across multiple operations.
  - Authentication and multi-user access control.
  - Claiming to beat pgvector at everything. pgvector has SQL, transactions,
    joins and the Postgres ecosystem. We win on one specific workload and say so.


====================================================================
4. (MISSING IN SOURCE BRIEF: TO BE FILLED IN)
====================================================================


====================================================================
5. ARCHITECTURE OVERVIEW
====================================================================

Request flow for a search:

  API (HTTP/gRPC or Go call)
    -> parse filter expression into an expression tree (AST)
    -> evaluate the tree into a bitmap of matching row IDs
         (leaf = index lookup -> bitmap; AND/OR/NOT = bitmap operations)
    -> planner: selectivity = matching_count / live_row_count
         choose PRE-FILTER, POST-FILTER, or IN-TRAVERSAL
    -> executor runs the chosen strategy against the vector index
    -> return top-k (id, distance, optional metadata) + which strategy was used

Write flow:

  API insert/delete
    -> append record to the WAL, fsync
    -> apply to in-memory structures (vector store, metadata, bitmaps, HNSW)
    -> acknowledge to the caller
  Periodically: write a snapshot, then truncate the WAL.
  On start: load latest snapshot, replay WAL records after it.

Main components:

  vectorstore  : contiguous float32 storage, ID mapping, tombstones
  distance     : L2, inner product, cosine (with normalisation at insert)
  flat         : brute-force exact search (also the ground-truth engine)
  hnsw         : the HNSW graph index
  metadata     : column storage for int/string/float attributes
  bitmapindex  : roaring bitmaps per value (low-cardinality columns),
                 sorted structure for range filters
  filter       : expression parser, AST, evaluator -> bitmap
  planner      : selectivity estimate and strategy choice
  executor     : pre-filter, post-filter, in-traversal implementations
  wal          : write-ahead log (append, fsync, read, replay)
  snapshot     : write/read full state to/from disk
  collection   : ties everything together; public library API
  server       : HTTP/gRPC layer
  bench        : dataset loaders, ground truth, runner, metrics, reports


====================================================================
6. SUGGESTED REPOSITORY LAYOUT
====================================================================

  /cmd/server            main for the HTTP/gRPC server
  /cmd/bench             main for the benchmark runner
  /cmd/gendata           generator for the synthetic multi-tenant dataset
  /internal/vectorstore
  /internal/distance
  /internal/flat
  /internal/hnsw
  /internal/metadata
  /internal/bitmapindex
  /internal/filter
  /internal/planner
  /internal/executor
  /internal/wal
  /internal/snapshot
  /pkg/collection        public library API
  /bench                 benchmark configs, scripts, pgvector setup
  /results               saved benchmark outputs (CSV/JSON) with commit hashes
  /docs                  design notes, diagrams, the write-up draft
  PROJECT.md             this file
  DECISIONS.md           dated design decisions
  README.md

Use Go modules. Use the standard library where possible. Allowed dependencies:
  - github.com/RoaringBitmap/roaring (bitmaps)
  - a gRPC library if gRPC is chosen
  - a Postgres driver (e.g. pgx) for the pgvector benchmark only
Ask before adding any other dependency.


====================================================================
7. DATA MODEL AND PUBLIC API (LIBRARY)
====================================================================

Collection config:
  - name
  - dimension (int)
  - metric: "l2" | "ip" | "cosine"
  - schema: list of metadata columns, each {name, type: int|string|float,
    indexed: bool}
  - hnsw params: M, efConstruction, default efSearch

Row:
  - id (uint64, assigned by the database or given by the user)
  - vector ([]float32, length = dimension)
  - attributes (map of column -> value)

Library API (shape, not final signatures):
  Open(path, config) (*Collection, error)
  (c) Insert(rows []Row) error
  (c) Delete(ids []uint64) error
  (c) Search(query []float32, k int, filter string, opts SearchOptions)
        (results []Result, info SearchInfo, error)
        - Result: id, distance, attributes (optional)
        - SearchInfo: strategy used, matching_count, selectivity,
          nodes visited, distance computations, time taken
        - SearchOptions: efSearch override, force strategy (for benchmarks)
  (c) Snapshot() error
  (c) Compact() error
  (c) Stats() Stats
  (c) Close() error

Filter expression syntax (simple, documented in README):
  tenant_id = 42
  tenant_id = 42 AND language IN ("en", "hi")
  price < 50 AND NOT category = "archived"
  (a = 1 OR b = 2) AND c >= 3.5


====================================================================
8. DATASETS AND METRICS (DECIDE ON DAY ONE, NEVER CHANGE SILENTLY)
====================================================================

DATASETS
  1. SIFT1M (from the ANN-benchmarks / TEXMEX corpus)
       - 1,000,000 base vectors, 128 dimensions, 10,000 queries.
       - Files: .fvecs (each vector = int32 dimension, then that many float32)
                .ivecs (same layout with int32 values, used for ground truth).
       - Used for: unfiltered correctness and speed; comparing our HNSW with
         published HNSW results.
  2. A modern embedding sample, 1536 dimensions, 100K to 1M vectors
       (embeddings of a public text dataset).
       - Used for: realistic modern sizes.
  3. Synthetic multi-tenant set (generated by cmd/gendata, with a fixed seed)
       - Reuse SIFT or the embedding vectors.
       - Add columns:
           tenant_id : about 1,000 tenants with a HEAVILY SKEWED size
                       distribution (a few tenants own a large share, most own
                       very few rows). This skew is essential: it is where
                       post-filtering fails.
           category  : string, about 20 values
           price     : float, uniform 0-1000
       - Queries: each query vector paired with a filter; tenants sampled so
         that small, medium and large tenants are all represented.

GROUND TRUTH
  - For every (query, filter) pair, compute the exact top-k by brute force over
    the matching rows only. Save to disk once; reuse.

METRICS (every benchmark run reports all of them)
  - Recall@10: fraction of the true 10 nearest (among matching rows) returned.
  - Full-result rate: fraction of queries that returned all k results.
  - Latency p50, p95, p99 (milliseconds, per query).
  - QPS at a fixed concurrency (record the concurrency).
  - Index build time (seconds).
  - Resident memory with the index loaded.
  - For filtered runs: strategy chosen per query (distribution).

Every results file records: commit hash, dataset, parameters, machine
(CPU, cores, RAM), Go version, date.


====================================================================
9. PHASES
====================================================================

Each phase lists: Goal, Tasks, What you learn, Done when.
Do not start a phase until the previous phase's "Done when" checks pass.


--------------------------------------------------------------------
PHASE 0: BENCHMARK HARNESS (week 1)
--------------------------------------------------------------------
Goal: be able to measure anything before building anything.

Tasks:
  [ ] Loader for .fvecs and .ivecs files.
  [ ] Synthetic multi-tenant generator (cmd/gendata) with a fixed random seed.
  [ ] Ground-truth generator (brute force over matching rows), saved to disk.
  [ ] An Index interface the runner can call (Insert, Search with optional
      filter bitmap or filter string).
  [ ] Runner: loads dataset, builds the index (timed), runs queries at a given
      concurrency, computes every metric in section 8, writes CSV/JSON to
      results/ with metadata.
  [ ] A dummy index that returns random IDs, to test the harness end to end.

What you learn: how vector search is evaluated; recall vs latency trade-off;
building trustworthy measurement.

Done when:
  - One command produces a full results row for the dummy index.
  - Recall for the dummy index is about 0 (sanity check).


--------------------------------------------------------------------
PHASE 1: BRUTE-FORCE (FLAT) SEARCH (weeks 1-2)
--------------------------------------------------------------------
Goal: an exact baseline that every later index is compared with.

Tasks:
  [ ] Vector store: ONE contiguous []float32 slice (row i at offset i*dim),
      not a slice of slices. Map external IDs to internal offsets.
  [ ] Distance functions: L2 (squared), inner product, cosine (normalise
      vectors once at insert, then cosine = inner product).
  [ ] Top-k with a bounded max-heap of size k.
  [ ] Parallel search: split rows across goroutines (one per core), merge heaps.
  [ ] Unit tests for distances and top-k against a naive implementation.
  [ ] Profile with pprof; record where time goes.

What you learn: memory layout and CPU caches, heaps, Go parallelism, profiling.

Done when:
  - Recall@10 = 1.0 on SIFT1M (exact search).
  - QPS and latency recorded in results/ as the baseline.
  - A short note in docs/ on what the profile showed.


--------------------------------------------------------------------
PHASE 2: HNSW (weeks 2-4)
--------------------------------------------------------------------
Goal: a correct, reasonably fast HNSW index.

Background (read the HNSW paper by Malkov and Yashunin first):
  - Multi-layer graph. Each node gets a random top level:
      level = floor(-ln(uniform(0,1)) * mL), with mL = 1 / ln(M).
  - Upper layers are sparse "express lanes"; layer 0 contains every node.
  - Each node keeps up to M neighbours per layer (commonly 2*M on layer 0).

Tasks:
  [ ] Data structures: node -> level, neighbour lists per layer; entry point;
      max level.
  [ ] SEARCH-LAYER: beam search on one layer with a candidate min-heap and a
      result max-heap of size ef; visited set (reusable, e.g. a generation-
      counter array, to avoid allocating per query).
  [ ] INSERT:
        - pick level;
        - greedy descent from the top layer to level+1 with ef = 1;
        - on each layer from min(level, maxLevel) down to 0: search with
          efConstruction, select neighbours with the paper's HEURISTIC
          (not simply the closest M), connect both directions, shrink
          neighbours' lists that exceed the limit (again with the heuristic);
        - update entry point if the new node's level is the highest.
  [ ] SEARCH: greedy descent with ef = 1 to layer 1, then SEARCH-LAYER on
      layer 0 with efSearch; return top k.
  [ ] Parameters exposed: M, efConstruction, efSearch.
  [ ] Parameter sweep in the runner: efSearch in {16, 32, 64, 128, 256, 512},
      output a recall-vs-QPS table/curve.
  [ ] Tests: small datasets where recall must be 1.0 with large ef; graph
      invariants (no self-links, neighbour counts within limits, all nodes
      reachable on layer 0).
  [ ] Concurrent inserts (optional in this phase): per-node locks or a
      single-writer design. Decide and record in DECISIONS.md.

What you learn: graph-based approximate search; why the heuristic matters;
how M, efConstruction and efSearch move the recall/speed curve.

Done when:
  - Recall@10 >= 0.95 on SIFT1M at a QPS many times higher than brute force.
  - The recall/QPS curve is in the same range as published HNSW results on
    SIFT1M (note any gap and its suspected cause).
  - Results saved; short public post optional: "My HNSW from scratch".


--------------------------------------------------------------------
PHASE 3: METADATA AND FILTERED SEARCH (weeks 4-7) - THE CORE OF THE PROJECT
--------------------------------------------------------------------
Goal: every filtered query returns a complete, correct top-k quickly, across
all selectivities.

Step 3.1: metadata storage and indexes
  [ ] Column storage for int, string, float attributes (by internal row ID).
  [ ] Bitmap index for low-cardinality columns: one roaring bitmap of row IDs
      per distinct value (e.g. one per tenant_id, one per category).
  [ ] Range index for numeric columns (sorted (value, rowID) array or similar)
      that can produce a bitmap for <, <=, >, >=.
  [ ] Keep indexes updated on insert and delete.

Step 3.2: filter expressions
  [ ] Lexer and parser for the syntax in section 7 -> AST.
  [ ] Evaluator: leaf predicates -> bitmaps via indexes; AND -> intersection,
      OR -> union, NOT -> difference from the live-rows bitmap.
  [ ] Remove deleted rows (tombstones) from the result bitmap.
  [ ] Tests: random expressions checked against a naive row-by-row evaluator.

Step 3.3: the three strategies
  [ ] PRE-FILTER: iterate the matching bitmap, compute exact distances, top-k
      heap. Exact (recall 1.0). Cost grows with the number of matches.
  [ ] POST-FILTER: run HNSW search; drop non-matching results; if fewer than k
      remain, retry with a larger ef (e.g. double it) up to a cap; if still
      short, fall back to PRE-FILTER. Record when fallback happens.
  [ ] IN-TRAVERSAL: during the HNSW layer-0 beam search, traverse through ALL
      neighbours (matching or not) to keep the graph connected, but only add
      MATCHING nodes to the result set; widen the candidate list when matches
      are rare. Read the ACORN paper for why plain HNSW loses connectivity
      under filters and how to compensate (e.g. checking neighbours of
      neighbours when direct neighbours fail the filter).
  [ ] A "force strategy" option so benchmarks can run each strategy alone.

Step 3.4: the planner
  [ ] selectivity = matching_count / live_row_count (exact, from the bitmap).
  [ ] Rules (initial thresholds, to be TUNED from measurements, not guessed):
        selectivity <  ~1%   -> PRE-FILTER
        selectivity >  ~30%  -> POST-FILTER
        otherwise            -> IN-TRAVERSAL
      Consider also an absolute rule: if matching_count is below a few thousand
      rows, PRE-FILTER is usually fastest regardless of percentage.
  [ ] Return the chosen strategy and selectivity in SearchInfo.
  [ ] Record final thresholds and the measurements behind them in DECISIONS.md.

Step 3.5: filtered benchmarks
  [ ] Fixed-selectivity workloads: 50%, 10%, 1%, 0.1%, 0.01%.
  [ ] Multi-tenant workload (skewed tenants).
  [ ] For each: run each strategy forced, then the planner.
  [ ] Produce the CENTRAL CHART: x = selectivity (log scale), y = p99 latency,
      one line per strategy plus the planner. Also a recall chart and a
      full-result-rate chart. The planner line should follow the best
      strategy at every point.

Stretch goal (after the above works):
  [ ] Filterable-HNSW-style extra edges for the tenant_id field (extra links
      between nodes sharing a tenant), built at index time. Measure whether it
      beats IN-TRAVERSAL for small and mid-sized tenants, and at what memory
      and build-time cost.

What you learn: query planning by selectivity (like database planners and the
Milvus filter engine), bitmap indexes, graph connectivity under filters, and
why no single strategy fits every query.

Done when:
  - For every selectivity from 50% down to 0.01%: full-result rate = 100% and
    recall@10 >= 0.95, with p99 latency far below brute force over all rows.
  - The central chart exists and is explained in docs/.
  - Planner thresholds are justified by data in DECISIONS.md.


--------------------------------------------------------------------
PHASE 4: PERSISTENCE AND CRASH RECOVERY (weeks 7-8)
--------------------------------------------------------------------
Goal: acknowledged writes survive crashes.

Tasks:
  [ ] WAL format: length-prefixed records with a type (insert/delete), payload,
      and a checksum (e.g. CRC32) per record.
  [ ] Append + fsync before acknowledging a write. Support batched writes with
      one fsync per batch (group commit); measure the cost of fsync.
  [ ] Snapshot: write vectors, metadata, bitmap indexes and the HNSW graph to
      files (write to temp files, fsync, then atomic rename). Record the WAL
      position the snapshot covers. Then truncate/rotate the WAL.
  [ ] Recovery on open: load the latest complete snapshot; replay WAL records
      after its position; stop cleanly at a torn/corrupt final record
      (checksum mismatch) without failing the whole recovery.
  [ ] Deletes: tombstone bitmap; search skips tombstoned rows; compaction
      rebuilds structures without them (HNSW: rebuild or repair neighbours,
      decide and record in DECISIONS.md).
  [ ] Optional: load the vector file with mmap for fast start-up.
  [ ] Crash test: a separate process inserts/deletes continuously and records
      every acknowledged operation; the test kills it with SIGKILL at random
      times, reopens the database, and verifies every acknowledged operation
      is present and nothing unacknowledged is half-applied. Run in a loop
      hundreds of times.

What you learn: durability, fsync and its cost, WAL design, atomic file
replacement, recovery, why deletes are hard in graph indexes.

Done when:
  - The crash test passes hundreds of iterations with zero lost acknowledged
    writes.
  - Recovery time for 1M vectors is measured and recorded.


--------------------------------------------------------------------
PHASE 5: SERVER API AND CONCURRENCY (weeks 8-9)
--------------------------------------------------------------------
Goal: other programs can use the database under concurrent load.

Tasks:
  [ ] HTTP (JSON) or gRPC API: create collection, insert (batched), delete,
      search (vector, k, filter, options), stats, snapshot.
  [ ] Concurrency model: start with a read-write lock (many concurrent
      searches, exclusive writes); measure p99 under mixed load; improve only
      if measurements show contention (record the decision).
  [ ] Limits: max request size, per-request timeout, max concurrent searches.
  [ ] Graceful shutdown (finish in-flight requests, flush WAL).
  [ ] One-command start: a single binary and/or a Dockerfile.
  [ ] Load test: simultaneous inserts and filtered searches for 10 minutes.

What you learn: Go concurrency under real load, API design, how locking shows
up in tail latency.

Done when:
  - The 10-minute mixed load test runs with zero errors.
  - p50/p99 under mixed load are recorded.


--------------------------------------------------------------------
PHASE 6: THE BENCHMARK AGAINST PGVECTOR (weeks 9-10)
--------------------------------------------------------------------
Goal: answer honestly "how does this compare with pgvector on filtered search,
and why?"

Systems compared:
  1. Our database, planner on.
  2. pgvector, DEFAULT settings: HNSW index, iterative scan off,
     hnsw.ef_search = 40.
  3. pgvector, TUNED: HNSW, hnsw.iterative_scan = relaxed_order (and also try
     strict_order), higher hnsw.ef_search, appropriate hnsw.max_scan_tuples.
     Including this is what makes the comparison fair.
  4. Brute force (our Phase 1): exact baseline for recall.
  Optional: pgvector with a btree on tenant_id and exact scan for small
  tenants, or per-tenant partial indexes, since those are common real-world
  workarounds.

Workloads:
  1. Unfiltered search on SIFT1M (should be roughly comparable; shows our HNSW
     is sound).
  2. Filtered at fixed selectivities: 50%, 10%, 1%, 0.1%, 0.01%.
  3. Multi-tenant: ~1,000 skewed tenants, every query filtered to one tenant.
     THIS IS THE HEADLINE WORKLOAD.
  4. Mixed read/write: searches while inserts continue.

Fairness rules:
  - Same machine, same vectors, same queries, same ground truth.
  - Same HNSW parameters (M, ef_construction) on both sides.
  - Warm caches for both; several runs; report the median run.
  - pgvector given adequate memory settings (shared_buffers, maintenance_work_mem
    for index builds); record all Postgres settings used.
  - Scripts to set up pgvector and run everything are committed in /bench.
  - Report where pgvector wins as clearly as where we win.

Results table to fill (one block per workload):

  Workload     | System             | Recall@10 | Full-result rate | p50 ms | p99 ms | QPS
  Multi-tenant | Our DB             |           |                  |        |        |
  Multi-tenant | pgvector default   |           |                  |        |        |
  Multi-tenant | pgvector tuned     |           |                  |        |        |
  Multi-tenant | Brute force        |   1.0     |      100%        |        |        |

Plus the selectivity charts from Phase 3 with pgvector lines added.

Done when:
  - Every cell is filled from scripted runs saved in results/.
  - Every result, including losses, has a one-line explanation.


====================================================================
10. DELIVERABLES AT THE END
====================================================================

  1. README.md
       - one-line pitch with the headline measured number;
       - the problem in a short example (the support-chatbot story);
       - architecture diagram (API -> filter tree -> bitmap -> planner ->
         strategies -> HNSW/flat -> WAL/snapshots);
       - results table and charts;
       - how to run it in one command, and how to rerun the benchmark;
       - "Limits" section (single node, no SQL, where pgvector is better).
  2. A write-up (blog post), e.g.:
       "Why filtered vector search returns 4 of 10 results, and how I fixed it
        in my own database."
       Structure: the problem with a real example; why it happens; the three
       strategies; how the planner chooses; results; what surprised me.
  3. A 60-second demo video: the same multi-tenant query on pgvector (default)
     and on our database, side by side, with result counts and timings.
  4. A 2-minute spoken explanation for interviews:
       problem -> what was built -> hardest part and solution -> results with
       numbers (including losses) -> what would come next.


====================================================================
11. TIMELINE (about 1-2 hours on most days)
====================================================================

  Week 1      Phase 0 (harness), start Phase 1
  Weeks 1-2   Phase 1 (brute force)
  Weeks 2-4   Phase 2 (HNSW)                 -> optional short post
  Weeks 4-7   Phase 3 (filtered search)      -> post with the selectivity chart
  Weeks 7-8   Phase 4 (persistence)
  Weeks 8-9   Phase 5 (server)
  Weeks 9-10  Phase 6 (benchmark)            -> final write-up and demo

If a phase runs more than 2 weeks over its estimate, cut scope rather than
stall. A finished, honest project beats a perfect unfinished one.


====================================================================
12. READING LIST BY PHASE
====================================================================

  Phase 0  ANN-benchmarks project (how vector indexes are evaluated)
  Phase 1  Go pprof documentation; material on CPU caches and memory layout
  Phase 2  "Efficient and robust approximate nearest neighbor search using
           Hierarchical Navigable Small World graphs" (Malkov and Yashunin)
  Phase 3  The ACORN paper on predicate-agnostic filtered vector search;
           pgvector documentation on iterative index scans;
           Qdrant's articles on filterable HNSW and its query planner;
           the owner's own notes on the Milvus filter/expression engine
  Phase 4  "Designing Data-Intensive Applications", chapter 3
           (storage and retrieval); material on fsync and atomic renames
  Phase 5  Go concurrency patterns (worker pools, context cancellation)
  Phase 6  pgvector source for its HNSW scan; pgvector tuning documentation


====================================================================
13. GLOSSARY
====================================================================

  ANN            Approximate nearest neighbour search.
  Recall@k       Fraction of the true k nearest neighbours that were returned.
  Selectivity    Fraction of rows that match the filter.
  Pre-filter     Filter first, then exact search over matching rows only.
  Post-filter    Approximate search first, then drop non-matching rows.
  In-traversal   Filter applied while walking the graph; traversal continues
                 through non-matching nodes, results only include matching ones.
  HNSW           Hierarchical Navigable Small World graph index.
  M              Max neighbours per node per layer in HNSW.
  efConstruction Candidate list size while building HNSW.
  efSearch       Candidate list size while searching HNSW.
  WAL            Write-ahead log: changes are logged durably before applying.
  Tombstone      A marker that a row is deleted, before compaction removes it.
  Full-result    A query that returned all k requested results.
