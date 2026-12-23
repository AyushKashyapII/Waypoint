# Waypoint

A single-node vector database in Go, built from scratch, for filtered vector
search that stays fast and correct at every selectivity.

**On a 1,000-tenant workload (1M SIFT vectors, every query filtered to one
tenant), Waypoint returned all 10 results for 100% of queries (recall@10
0.9994) at 2,918 QPS with p99 13.5 ms. pgvector with default settings returned
all 10 results for 1.2% of queries. pgvector's best configuration we found
(btree + iterative scan) returned them for 99.99% at 478 QPS with p99 83.6 ms.**

Every number in this file comes from a scripted run saved in [results/](results/);
see [docs/results.md](docs/results.md) for the full tables, each linked to its JSON.

## Demo

The same filtered query (one tenant with 90 rows) on pgvector and on Waypoint:
pgvector's default returns 0 of 10 results, Waypoint returns all 10.

[▶ Watch the demo (38 s)](docs/demo.mp4) · recorded with [bench/demo.sh](bench/demo.sh)

## The problem

A support chatbot stores every customer's documents in one vector table and
asks: *"the 10 documents most similar to this question, for customer 812
only."* Customer 812 owns 58 of the 1,000,000 rows.

An HNSW index answers "the 10 nearest rows" by walking a graph and keeping a
short candidate list (pgvector: 40). Applying `WHERE tenant_id = 812` after
that walk leaves, on average, 0.002 matching candidates. The query "succeeds"
and returns 0 or 1 rows. Nothing errors. The chatbot just answers without
the customer's documents.

The fix is to choose *how* to search based on how many rows match:

| Strategy | How | Good when |
|---|---|---|
| Pre-filter | Find matching rows with bitmap indexes, compute exact distances to just those | few rows match |
| Post-filter | HNSW search with a candidate list sized to the selectivity, then drop non-matches | many rows match |
| In-traversal | Walk the HNSW graph, score only matching nodes (ACORN-1 style) | implemented, but never chosen by default; see below |

Waypoint evaluates the filter into a roaring bitmap first, so it knows the
exact match count before searching, and a planner picks the strategy.

## Architecture

```
HTTP JSON API ──► filter parser ──► filter tree ──► bitmap indexes ──► match bitmap + count
 (server/)        (filter/)                          (bitmapindex/,          │
                                                      metadata/)             ▼
                                                                         planner
                                                           ≤ 30,000 rows │      │ > 30,000 rows
                                                                         ▼      ▼
                                                    pre-filter: exact scan     post-filter: HNSW with
                                                    of matching rows (flat/)   ef = 64 / selectivity (hnsw/)
                                                                         │      │
                                                                         ▼      ▼
                                                                  top-k (topk/) ──► results
```

- Vectors: one contiguous `[]float32` (row-major), tombstones for deletes ([internal/vectorstore](internal/vectorstore)).
- Distances: L2, inner product, cosine, plain Go unrolled by 4 ([internal/distance](internal/distance)).
- HNSW: layer 0 stored as one flat array, neighbour-selection heuristic, parallel build with per-node locks and a reachability repair pass, save/load ([internal/hnsw](internal/hnsw)).
- Metadata: equality bitmaps for ints and strings, binned range index with prefix bitmaps for numbers ([internal/bitmapindex](internal/bitmapindex)).
- Planner thresholds come from measurements (see the selectivity results below).

## Results

Machine: Intel i5-11300H (4 cores / 8 threads), 15 GB RAM, Linux, Go 1.26.5.
pgvector 1.0.0 on PostgreSQL 17.12 in Docker on the same machine, same vectors,
same queries, same ground truth, same HNSW parameters (M = 16,
ef_construction = 64), table and index preloaded into shared_buffers.
All Postgres settings are in [bench/pgvector_setup.sh](bench/pgvector_setup.sh).

**Metrics.** Recall@10 counts a result as correct if it matches the filter and
is at least as close as the true 10th neighbour; the denominator is
min(10, matching rows). *Full-result rate* is the share of queries that
returned min(10, matching rows) valid results.

### Headline: multi-tenant (1,000 Zipf-sized tenants, 10,000 queries, concurrency 8)

Median of three runs for the first three rows; single runs for the rest.

| System | Recall@10 | Full-result rate | p50 ms | p99 ms | QPS |
|---|---|---|---|---|---|
| **Waypoint (planner, ef 64)** | **0.9994** | **100%** | **0.90** | **13.5** | **2,918** |
| pgvector default (ef_search 40) | 0.061 | 1.2% | 1.66 | 4.8 | 4,219 |
| pgvector relaxed_order (ef 64, max_scan_tuples 20k) | 0.742 | 70.2% | 43.6 | 132.5 | 178 |
| pgvector strict_order (ef 64, max_scan_tuples 20k) | 0.723 | 70.2% | 50.9 | 144.5 | 154 |
| pgvector relaxed_order, max_scan_tuples 100k | 0.932 | 88.6% | 81.9 | 735.6 | 44 |
| pgvector + btree, default | 0.472 | 42.5% | 1.39 | 3.6 | 5,692 |
| pgvector + btree, relaxed_order | 0.981 | 99.99% | 6.73 | 83.6 | 478 |
| Brute force (scan all rows, check filter) | 1.000 | 100% | 140.7 | 280.6 | 53 |

By tenant size (small < 1,000 rows, medium 1,000-10,000, large > 10,000), full-result rate:

| System | small | medium | large |
|---|---|---|---|
| Waypoint | 100% | 100% | 100% |
| pgvector default | 0% | 0% | 3.6% |
| pgvector relaxed_order | 10.6% | 99.97% | 100% |
| pgvector + btree, relaxed_order | 100% | 99.97% | 100% |

Why, one line each:
- **pgvector default** is fast because it stops after 40 candidates, which almost never include the tenant's rows.
- **relaxed / strict** keep scanning, which fixes large tenants, but give up after 20,000 tuples, before reaching enough rows of a small tenant.
- **More max_scan_tuples** helps small tenants (65.8% full) at a p50 of 429 ms for them.
- **btree + default** fixes small tenants (Postgres picks the btree: an exact scan) but medium and large tenants still use the 40-candidate HNSW scan.
- **btree + relaxed** is the real competitor: exact for small tenants, iterative for the rest. Waypoint is still about 6x faster in QPS and p99 because medium tenants (1,000-10,000 rows) are too big for Postgres to pick the btree, and the iterative scan wades through non-matching tuples (medium p50 39 ms vs 0.9 ms).
- **Brute force** costs the same for every query (all 1M distances).

### Fixed selectivity (`price < x`, 1,000 queries per point, concurrency 1)

![p99 latency by selectivity](docs/charts/selectivity_p99.svg)
![full-result rate by selectivity](docs/charts/selectivity_full.svg)
![recall by selectivity](docs/charts/selectivity_recall.svg)

(pgvector relaxed and strict lie on top of each other in the full-result chart.)

Waypoint's planner keeps a 100% full-result rate and recall ≥ 0.968 at every
point from 50% to 0.01%, with p99 at most 10.4 ms. pgvector default returns
all 10 results reliably only at 50% (58% of queries at 25%, almost none at 10%
and below; 17.7% over the whole workload).
Relaxed/strict iterative scan reach 88.9%: they fail completely at 0.01%
(100 matching rows), where the 20,000-tuple scan limit runs out first.
Pre-filter alone is exact but slow when many rows match (p99 46.8 ms at 50%);
post-filter alone is fast when many rows match. The planner switches at
30,000 matching rows, where the measured curves cross.

### Unfiltered SIFT1M (sanity check that the HNSW is sound)

![recall vs QPS](docs/charts/sift_recall_qps.svg)

| ef | Waypoint recall | Waypoint QPS | pgvector recall | pgvector QPS |
|---|---|---|---|---|
| 40 | 0.901 | 9,117 | 0.937 | 3,694 |
| 64 | 0.944 | 6,603 | 0.967 | 2,809 |
| 128 | 0.979 | 5,384 | 0.989 | 1,700 |
| 256 | 0.994 | 3,269 | 0.997 | 996 |

pgvector gets **higher recall at the same ef**; we have not established why.
At equal recall Waypoint is 2-3x faster: an in-process call instead of a SQL
round trip, tuple fetch and buffer manager.
Brute force: recall 1.0, p50 29.9 ms single-threaded (45 QPS at concurrency 8,
memory-bandwidth bound).

### Mixed read/write (HTTP server, 10 minutes)

8 search clients (70% tenant filter, 20% price range, 10% unfiltered) while
inserting 50-row batches at a target of 500 rows/s, for 10 minutes
([results/loadtest_20261218-222216.json](results/loadtest_20261218-222216.json)):

| | Requests | Errors | Rate | p50 ms | p95 ms | p99 ms | max ms |
|---|---|---|---|---|---|---|---|
| Search | 813,384 | 0 | 1,356 /s | 3.4 | 18.5 | 27.5 | 3,519 |
| Insert (50 rows) | 5,961 | 0 | 497 rows/s | 20.1 | 31.3 | 39.3 | 3,515 |

The first version of this test found a bug: every insert batch copied the
whole 512 MB vector array while holding the write lock (search p99 223 ms,
177 searches/s). The 3.5 s maximum is the one time the array still has to
grow during the run.

## Running it

Requirements: Go 1.26+, ~4 GB RAM for SIFT1M; Docker for pgvector.

```sh
# Server (empty, in-memory)
go run ./cmd/server                       # or: docker build -t waypoint . && docker run -p 8080:8080 waypoint

# Create a collection, insert, search
curl -X POST localhost:8080/collections -d '{"name":"docs","dimension":3,"metric":"cosine",
  "schema":[{"name":"tenant_id","type":"int","indexed":true},{"name":"lang","type":"string","indexed":true}]}'
curl -X POST localhost:8080/collections/docs/rows -d '{"rows":[
  {"vector":[0.1,0.2,0.3],"attributes":{"tenant_id":42,"lang":"en"}}]}'
curl -X POST localhost:8080/collections/docs/search -d '{"vector":[0.1,0.2,0.3],"k":10,
  "filter":"tenant_id = 42 AND lang IN (\"en\", \"hi\")"}'
```

Other endpoints: `GET /collections`, `GET /collections/{name}` (stats),
`DELETE /collections/{name}`, `POST /collections/{name}/delete` (`{"ids":[...]}`),
`GET /healthz`. Search accepts `"ef_search"` and `"strategy"`
(`auto` | `pre` | `post` | `in`) and reports the strategy used.

**Returned `distance` values** are ranking scores (smaller = closer), not always the
textbook distance: `l2` returns the *squared* distance (take the square root for the real one),
`ip` returns the *negative* inner product, and `cosine` returns 1 − cosine similarity.
So a radius check like "within L2 distance 5" must compare against 25.

**Filter syntax:** comparisons `= != < <= > >=`, `IN (...)`, `AND`, `OR`,
`NOT`, parentheses. Strings in double quotes.
`price < 50 AND NOT category = "archived"`.

### Reproducing the benchmark

```sh
# 1. SIFT1M from http://corpus-texmex.irisa.fr/ into data/sift/
# 2. Synthetic tenants, categories and prices, plus filtered ground truth
go run ./cmd/gendata && go run ./cmd/groundtruth
# 3. pgvector in Docker, loaded and indexed (~5 minutes)
bench/pgvector_setup.sh
# 4. Everything (~2 hours); appends to results/summary.csv, one JSON per run
bench/run_all.sh
# 5. Charts and tables
go run ./cmd/charts
# Mixed load test
go run ./cmd/server -addr :18080 -preload-sift data/sift -preload-mt data/multitenant &
go run ./cmd/loadtest -addr http://localhost:18080 -duration 10m
```

## Limits

Deliberate choices:
- **Single node.** No distribution, replication or sharding.
- **In memory, no durability.** No WAL or snapshots. The HNSW graph can be saved and
  loaded (`WriteGraph`/`ReadGraph`), but a collection is rebuilt from its source data on start.
- **No SQL.** Filters are a small expression language over typed columns; no joins,
  aggregates or transactions.

Where pgvector is better:
- Everything Postgres gives you: durability, transactions, joins, SQL, backups, an ecosystem.
- Higher recall at equal ef_search on unfiltered search (see above).
- Default pgvector has the lowest p99 in the multi-tenant table (4.8 ms vs 13.5 ms), though only
  because it stops early and returns mostly empty results.
- Writes do not block reads. Waypoint uses one read-write lock per collection, so an
  insert batch pauses searches: p99 under writes is 27.5 ms vs ~13 ms read-only, and
  the one array growth in a 10-minute run stalled requests for 3.5 s.

Known weaknesses in Waypoint:
- In-traversal (ACORN-1 on an M = 16 graph) loses recall below ~5% selectivity
  (0.67 at 0.5%) because matching nodes form islands. ACORN-gamma's denser
  graph would fix this but makes the comparison with pgvector unequal, so the
  planner never picks it.
- Planner thresholds are tuned on SIFT1M on one machine.
- Distance kernels are plain Go (no SIMD); brute force is memory-bandwidth bound anyway.
