# Decisions

One entry per design decision, newest at the bottom. Each entry: date, the
decision, the alternatives considered, and why (with measurements when there
are any).

<!--
## YYYY-MM-DD: Title
Decision:
Alternatives:
Why:
-->

## 2026-12-16: Tenant size distribution for the synthetic multi-tenant dataset

Decision:
  Assign rows to ~1,000 tenants with a Zipf distribution, exponent s = 1.2
  (tenant of rank r gets a share proportional to 1 / r^1.2). The exponent is a
  gendata flag (-zipf-s) and the generator uses a fixed random seed. Tenant
  assignment is random and independent of the vectors.

  Expected sizes for 1,000,000 rows:
    rank 1: ~230,640 rows (23%)    rank 10: ~14,552
    rank 100: ~918                 rank 1000: ~58
    366 tenants under 100 rows, none under 10.

  Queries are sampled by tenant size bucket (small < 1,000 rows,
  medium 1,000-10,000, large > 10,000) so each bucket is represented, rather
  than distorting the data to get more small-tenant queries.

Alternatives:
  - Zipf s = 1.0: standard, but the largest tenant is only 13% and the
    smallest is 134 rows (0.013%), so neither the post-filter region nor the
    very small tenants where post-filtering fails worst are covered.
  - Zipf plus a forced group of tiny tenants (e.g. 100 tenants with 5-50 rows):
    covers the tail, but it is a hand-made rule that is hard to defend in a
    benchmark against another system, and it creates tenants smaller than
    k = 10, which complicates scoring.

Why:
  s = 1.2 covers selectivities from ~23% down to ~0.006% with one standard,
  easy-to-explain parameter, includes hundreds of small tenants (the headline
  failure case), and avoids tenants smaller than k. Rerunning with s = 1.0 is a
  planned sensitivity check, so results do not hinge on this choice.

Prediction (to check in Phase 5):
  Because tenants are independent of vector position, default pgvector
  (ef_search = 40) should return about 40 x (tenant share) matching rows, so it
  should fail to return 10 results for nearly every tenant except the largest.

## 2026-12-16: Benchmark Index interface and metric definitions

Decision (interface):
  bench.Index.Search takes the filter as an expression string
  (e.g. "tenant_id = 42"), and each system evaluates it itself. Row IDs are
  positions in the base vector file, the same IDs as the ground truth.

Alternatives (interface):
  - Pass a precomputed bitmap of matching rows: would hide the cost of
    filter evaluation from our latency numbers, and pgvector cannot use it
    (it evaluates its own WHERE clause), so the comparison would be unfair.
  - Pass both: more surface area with no current user.

Decision (metrics), per query, k = 10:
  - A returned ID is VALID if it is a real row, matches the query's filter,
    and was not already returned for this query. Only the first k IDs count.
  - A valid ID is a HIT if its distance is no greater than the true k-th
    neighbour's distance (so an exact tie with the k-th neighbour is not a
    miss; SIFT vectors are integer-valued, so exact ties do occur).
  - recall@k = hits / min(k, number of rows matching the filter).
  - FULL RESULT = at least min(k, matching rows) valid IDs returned. A tenant
    with 5 rows that gets all 5 back is a full result.
  - Invalid IDs are counted and reported separately; they indicate a bug.
  - Latency is measured around each Search call; p50/p95/p99 use the
    nearest-rank method. QPS = queries / wall time at the recorded
    concurrency (it includes the small cost of scoring each answer).
  - Multi-tenant results are reported per size bucket as well as overall.

Why:
  The brief defines recall as "fraction of the true 10 returned" but does not
  say what happens with ties or with filters matching fewer than k rows.
  Dividing by k would make a perfect answer for a 5-row tenant score 0.5, and
  counting by ID only would penalise a correct row at a tied distance.

## 2026-12-17: Distance kernels: plain Go, unrolled by 4, no SIMD

Decision:
  Distance functions are plain Go loops unrolled by four with four
  independent accumulators. No assembly, no SIMD.

Alternatives:
  - Unroll by 8: measured 48 ns vs 49 ns per 128-d L2 (cache hot): no gain.
  - AVX2 assembly: would speed cache-hot distances several times (this is
    most of the gap to hnswlib, see Phase 2 below) but adds an assembly
    maintenance burden, and brute force is memory-bandwidth bound anyway
    (docs/phase1-profile.md).

## 2026-12-17: HNSW parameters, concurrent build, reachability repair

Decision:
  - M = 16, efConstruction = 64, the same as pgvector's defaults, so the
    pgvector comparison uses identical build parameters on both sides.
  - Layer 0 is one flat []uint32 with 2*M slots per node (one allocation,
    neighbour lists contiguous); upper layers are per node.
  - Concurrent inserts with per-node mutexes plus a global lock for the entry
    point (held for the whole insert only by a node that becomes the new top
    level). Searches never run concurrently with inserts; the collection's
    RWMutex guarantees it, so search reads neighbour lists without locks.
  - A new node's own neighbour list is merged with, not overwritten by, its
    selection: another concurrent insert may already have linked to it.
    Overwriting dropped those edges and left ~1.6% of nodes unreachable in a
    3,000-node parallel build. The node is also excluded from its own
    candidates (it can be reached through those edges).
  - After any batch of at least 10% of the graph, Repair() makes every node
    reachable from the entry point on layer 0 (adds an edge from the nearest
    reached node). The heuristic can prune all of a node's in-edges; repair
    restores the "every node reachable" invariant the tests check.

Alternatives:
  - Single-writer build: simpler, ~8x slower to build 1M nodes here.
  - Lock the new node for its entire insert (hnswlib's approach): risks lock
    ordering problems between two nodes inserting each other.

Measured (SIFT1M, 8 threads): build 81 s; efSearch 128 gives recall 0.979 at
5,755 QPS, vs 45 QPS for brute force (128x). Per-core throughput is roughly
5x below published hnswlib numbers; suspected causes: no SIMD, Go bounds
checks, efConstruction 64 instead of the 200 commonly used in published runs.

## 2026-12-17: Metadata indexes

Decision:
  - int and string columns marked indexed get an equality index: one roaring
    bitmap per distinct value (strings are dictionary-encoded). Int ranges are
    a union over the sorted keys in range.
  - float columns marked indexed get a binned range index: equal-frequency
    bins of ~1,024 rows, one bitmap per bin, plus cumulative prefix bitmaps
    every 16 bins. A range is (prefix difference) + (<= 32 edge bins) +
    (value check of the rows in the two partially covered bins).
  - Unindexed columns are evaluated by scanning live rows.
  - Every leaf bitmap contains live rows only (indexes drop rows on delete).

Why the prefix bitmaps: without them, "price < 500" (50% of rows) needed a
union of ~490 bin bitmaps, which took ~5 ms and made post-filtering at 50%
selectivity cost 5.7 ms p50. With them it costs 1.0 ms.

## 2026-12-17: Filtering strategies and planner thresholds (Phase 3.4)

Strategies as implemented:
  - PRE-FILTER: exact distances over the matching bitmap (parallel above
    65,536 rows). Recall 1.0.
  - POST-FILTER: the filter's exact selectivity s is known before searching,
    so the first HNSW search already uses ef' = max(efSearch, 2k) / s, about
    as many matching candidates as an unfiltered search at efSearch would see.
    If fewer than k match, ef' doubles up to 4,096, then pre-filter finishes
    the query (recorded as "fallback").
  - IN-TRAVERSAL: ACORN-1 style on layer 0: only matching nodes are scored;
    non-matching neighbours are looked through to their matching neighbours
    (two hops); at most 2*M nodes are collected per expansion, direct matches
    first. Work is capped at the number of distances pre-filter would need.
    An earlier "traverse every node, collect only matches" version computed
    distances for non-matching nodes too and was 3-4x slower.

Measured (selectivity workload, 1,000 queries per point, concurrency 1,
efSearch 64; in-traversal at efSearch 128), p99 ms / recall@10:

  selectivity   pre            post           in (ACORN-1)
  0.5%          2.9  / 1.000   4.5  / 1.000   11.1 / 0.672
  1%            7.6  / 1.000   6.4  / 1.000   14.7 / 0.764
  2%            13.8 / 1.000   20.2 / 0.999   18.8 / 0.889
  5%            27.8 / 1.000   11.6 / 0.997   20.1 / 0.965
  10%           39.2 / 1.000   8.3  / 0.993   6.7  / 0.982
  25%           46.7 / 1.000   3.9  / 0.983   7.5  / 0.985
  50%           48.7 / 1.000   3.1  / 0.968   6.4  / 0.979

Decision:
  - PRE-FILTER when at most 30,000 rows match (the pre/post crossover lies
    between 2% and 5% of 1M rows).
  - POST-FILTER above that.
  - IN-TRAVERSAL is implemented and can be forced, but the default planner
    never chooses it: it was not clearly better than post-filter anywhere
    (only marginally faster at 10%, with lower recall), and below ~5% its
    recall collapses. At 1%, recall was exactly 0.764 at expansion limits of
    32, 64 and 128: the search finishes inside a small "island" of matching
    nodes reachable within two hops. The ACORN paper addresses this by
    building a denser graph (ACORN-gamma); we keep M = 16 so the pgvector
    comparison uses identical graphs.

Why post-filter beats the brief's expectation: the brief assumed post-filter
uses a fixed ef. Because our filter evaluation yields the exact match count
first, post-filter can size its candidate list correctly up front, which
removes most of its failure mode down to a few percent selectivity.

Result (planner on, efSearch 64, concurrency 1): every selectivity from 50%
to 0.01% has full-result rate 100% and recall >= 0.968; worst p99 at the
brief's five points is 10.9 ms (brute force p99: 47 ms).

## 2026-12-17: pgvector comparison setup (Phase 5)

Decision:
  - pgvector 1.0.0 on PostgreSQL 17.12 in Docker on the same machine, same
    vectors, same queries, same ground truth, same HNSW parameters
    (M = 16, ef_construction = 64).
  - Postgres settings (all in bench/pgvector_setup.sh): shared_buffers=3GB,
    maintenance_work_mem=3GB, max_parallel_maintenance_workers=7,
    max_parallel_workers=8, effective_cache_size=8GB, work_mem=64MB,
    random_page_cost=1.1, synchronous_commit=off, --shm-size=4g.
  - Before every suite, pg_prewarm loads the table and the HNSW index into
    shared_buffers. Found the hard way: after a container restart, the first
    run did random 8 KB disk reads per graph hop and took over a second a
    query. Prewarming takes 26 s and makes the "warm caches" rule true.
  - Filters are inlined into the SQL text (WHERE tenant_id = 42 ORDER BY
    embedding <-> $1 LIMIT 10), the way an application would write them.
    Each benchmark connection runs its SET statements once on connect.
  - Systems compared:
      1. Waypoint, planner on, efSearch 64.
      2. pgvector default: iterative scan off, hnsw.ef_search = 40.
      3. pgvector tuned: iterative_scan = relaxed_order and strict_order,
         ef_search = 64, max_scan_tuples = 20,000 (the documented default),
         plus one run at 100,000.
      4. pgvector + btree indexes on tenant_id and price, default and relaxed
         (the common real-world workaround: Postgres can then choose an exact
         scan for small tenants).
      5. Brute force: scans every row, checks the filter row by row.
  - Concurrency 8 (one client per hardware thread) for the headline numbers,
    concurrency 1 for the per-query latency charts.
  - Headline numbers are the median (by QPS) of three back-to-back runs,
    because single runs on this laptop vary by up to 25% (thermal).

Alternatives:
  - Per-tenant partial indexes on pgvector: 1,000 indexes, impractical to
    build and not something most applications do. Not run.
  - Tuning pgvector's ef_search higher than 64: it raises the candidate count
    per iteration but iterative scan already keeps going; the tuned runs'
    misses come from max_scan_tuples, which is why the 100,000 run exists.

Why the results come out as they do (multi-tenant, concurrency 8, medians):
  - pgvector default returns 10 results for 1.2% of queries (recall 0.061):
    the HNSW scan produces ef_search = 40 candidates, then the WHERE clause
    removes almost all of them. A tenant with 0.1% of the rows has ~0.04
    expected rows among 40 candidates. It is also the fastest system (p99
    4.8 ms, 4,219 QPS) precisely because it stops early with almost nothing.
  - pgvector relaxed fixes large tenants (recall 0.975) but small tenants
    still get full results only 10.6% of the time: the scan visits 20,000
    tuples and gives up before reaching enough rows of a 58-row tenant.
    Raising max_scan_tuples to 100,000 lifts small tenants to 65.8% full but
    p50 for them becomes 429 ms. relaxed and strict give the same full-result
    rate; strict only re-sorts.
  - pgvector + btree + relaxed is the strong competitor (recall 0.9805,
    99.99% full): the planner picks the btree for small tenants (an exact
    scan, like our pre-filter). Waypoint is still ~6x higher QPS and ~6x
    lower p99, because medium tenants (1,000-10,000 rows) fall in between:
    the btree is not chosen and the iterative scan has to wade through
    non-matching tuples (p50 39 ms vs our 0.9 ms).
  - Unfiltered, pgvector reaches higher recall at the same ef_search (0.967
    vs 0.944 at 64). Cause not established: candidates are our parallel
    build (Repair restores reachability, not quality), differences in
    neighbour selection, or how each counts ef. Not investigated. At equal
    recall Waypoint is 2-3x faster (in-process call vs SQL round trip,
    tuple fetch and buffer manager).

## 2026-12-17: Server concurrency model and limits (Phase 4)

Decision:
  - HTTP + JSON (standard library only), one sync.RWMutex per collection:
    many concurrent searches, inserts and deletes exclusive. The server map
    has its own RWMutex.
  - Limits: request body 64 MiB (http.MaxBytesReader), per-request timeout
    30 s (context), at most 64 searches running at once (a semaphore;
    waiting requests give up when their context ends), ReadHeaderTimeout 10 s.
  - Graceful shutdown: SIGINT/SIGTERM -> http.Server.Shutdown, which waits
    up to 30 s for in-flight requests.
  - IDs: the client may send them; if omitted the collection assigns the
    next free one.

Alternatives:
  - gRPC: allowed, but JSON over HTTP is enough to reach the measured limits
    and is easier to test with curl.
  - Lock-free reads during inserts (per-node locks already exist for the
    parallel build): only worth it if the measurements below show the lock
    itself is the problem.

Measured (10-minute mixed load test, cmd/loadtest: 8 search clients with
70% tenant / 20% price-range / 10% unfiltered queries, inserts of 50-row
batches at a target of 500 rows/s, SIFT1M preloaded):

  First run: zero errors, but search p50 7.0 ms / p99 223 ms (read-only p99
  is ~13 ms) and inserts reached only 446 rows/s (insert p50 97 ms).

  Cause: not the lock design but a bug. vectorstore.Reserve grew the vector
  array to exactly the needed size, so every 50-row batch copied all 512 MB
  of vectors while holding the write lock; hnsw.Grow likewise allocated 1M
  new mutexes per batch. Both now grow by at least 25% (amortised O(1) per
  row), with a regression test.

  After the fix (results/loadtest_20261218-222216.json): zero errors in
  813,384 searches and 5,961 insert batches (298,050 rows, 497 rows/s).
  Search p50 3.4 ms, p95 18.5 ms, p99 27.5 ms, 1,356 searches/s; insert p50
  20 ms, p99 39 ms. Graceful shutdown finished in-flight requests and exited 0.

  Remaining cost: the worst request took 3.5 s, almost certainly the single
  25% growth of the vector array (a 512 MB copy) during the run, done under
  the write lock. Search p99 under writes (27.5 ms) is still about 2x the
  read-only figure.

Decision after measuring: keep the RWMutex. The lock was not the
bottleneck; the copying was. Next steps if writes matter more: allocate
vectors in fixed-size chunks so growth never copies, and insert into the
graph in small chunks, releasing the lock between them.

## 2026-12-19: Duplicate edges in the parallel HNSW build (fix)

Found by TestInvariants failing in ~15% of runs (6 of 40): when two nodes
are inserted at the same time and each finds the other, the second one's
link() appended an edge the first had already added. link() now skips a
neighbour that is already listed (setOwnNeighbors already did). 200/200
runs pass after the fix; recall unchanged (ACORN test at 1/30 selectivity:
median 0.912 with and without the fix over 60 builds).

Effect on published numbers: the cached SIFT1M graph used by every
benchmark (built before the fix) holds 1 duplicate edge out of 17,860,958.
Negligible; results were not rerun.

Also: TestSearchFilteredACORN now builds with one worker so its graph is the
same every run; its 0.9 threshold was within the build-to-build spread
(0.88-0.93).
