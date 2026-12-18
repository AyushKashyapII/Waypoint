# Phase 1: brute-force search profile

Machine: Intel i5-11300H (4 cores / 8 threads, 8 MiB L3), 15 GiB RAM, Go 1.26.
Workload: SIFT1M, 1,000,000 x 128-d float32 (512 MB), 10,000 queries, k = 10.

## Results

| Concurrency | Recall@10 | p50 ms | p99 ms | QPS |
|---|---|---|---|---|
| 8 | 1.0000 | 159.0 | 376.7 | 45 |
| 1 | 1.0000 | 29.9 | 47.4 | 33 |

The pre-measurement estimate was ~52 QPS (1M distances x ~19 ns at 8
threads, measured during ground-truth generation).

## Where the time goes (pprof, concurrency 8)

| Function | Share of CPU |
|---|---|
| distance.L2Sq | 94.9% |
| flat.scanRange (loop) | 2.9% |
| topk.Collector.Worst | 1.6% |

Essentially all time is the distance loop. Heap maintenance is negligible:
after the first few thousand rows almost no candidate beats the current
10th-best, so Push is rarely called.

## Why: memory bandwidth, not arithmetic

- In a micro-benchmark with both vectors in cache, one 128-d L2 takes ~49 ns
  on one thread.
- In the real scan the profile shows 1,560 CPU-seconds for 10^10 distances:
  ~156 ns per distance per thread, three times slower.
- Every query streams the full 512 MB array from RAM. 45 queries/s x 512 MB
  = ~23 GB/s, which is about what this laptop's dual-channel DDR4 delivers in
  practice. Adding threads cannot help once that is saturated.

So brute force on this machine is memory-bandwidth bound. Unrolling the
loop by 8 instead of 4 changed nothing measurable (48 vs 49 ns cache-hot),
which is consistent with that.

Concurrency 1 vs 8 shows the trade-off discussed during Phase 0: splitting
one query across 8 threads gives ~30 ms latency, but QPS barely moves,
because total work (and total bytes read) per query is the same.

## Not done (possible later work)

- SIMD (assembly or the experimental simd package): would speed the
  cache-hot case, but the scan is bandwidth bound, so the gain would be
  small here.
- Query batching: scoring several queries against each row while it is in
  cache would cut bytes read per query. Useful for offline workloads like
  ground truth, not for single interactive queries.
