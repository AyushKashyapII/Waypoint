#!/usr/bin/env bash
# Reproduces every number in the README. Prerequisites:
#   1. SIFT1M in data/sift (see README)
#   2. go run ./cmd/gendata && go run ./cmd/groundtruth
#   3. bench/pgvector_setup.sh
# Every run appends to results/summary.csv and writes a JSON file in results/.
set -euo pipefail
cd "$(dirname "$0")/.."
B="go run ./cmd/bench"

echo "== Warm pgvector: load table and HNSW index into shared_buffers"
# Without this, after a Postgres restart every query waits on random disk reads.
docker exec waypoint-pgvector psql -U postgres -d bench -qc "CREATE EXTENSION IF NOT EXISTS pg_prewarm" \
  -c "SELECT pg_prewarm('items'), pg_prewarm('items_hnsw')"

echo "== Phase 1: brute force"
$B -workload sift -index flat -concurrency 8
$B -workload selectivity,multitenant -index flat -concurrency 8

echo "== Phase 2/5 workload 1: unfiltered SIFT1M, recall vs QPS"
$B -workload sift -index collection -ef 16,32,40,64,128,256,512 -concurrency 8
$B -workload sift -index pgvector -strategy default -ef 16,32,40,64,128,256,512 -concurrency 8

echo "== Phase 3: each strategy forced + planner, concurrency 1 (central chart)"
$B -workload selectivity,multitenant -index collection -strategy pre,post,auto -ef 64 -concurrency 1
$B -workload selectivity,multitenant -index collection -strategy in -ef 128 -concurrency 1

echo "== Phase 5 workloads 2-3: ours vs pgvector, concurrency 8 and 1"
for c in 8 1; do
  $B -workload selectivity,multitenant -index collection -strategy auto -ef 64 -concurrency $c
  $B -workload selectivity,multitenant -index pgvector -strategy default -ef 40 -concurrency $c
  $B -workload selectivity,multitenant -index pgvector -strategy relaxed,strict -ef 64 -concurrency $c
done
$B -workload multitenant -index pgvector -strategy relaxed -ef 64 -pg-max-scan-tuples 100000 -concurrency 8

echo "== pgvector with btree indexes on tenant_id and price (common workaround)"
go run ./cmd/pgload -btree
$B -workload selectivity,multitenant -index pgvector -strategy default -ef 40 -concurrency 8
$B -workload selectivity,multitenant -index pgvector -strategy relaxed -ef 64 -concurrency 8
$B -workload multitenant -index pgvector -strategy relaxed -ef 64 -concurrency 1
go run ./cmd/pgload -drop-btree

echo "== Headline repeats: 3 runs each, the README quotes the median run"
for i in 1 2 3; do
  $B -workload multitenant -index collection -strategy auto -ef 64 -concurrency 8 -out results/repeats
  $B -workload multitenant -index pgvector -strategy default -ef 40 -concurrency 8 -out results/repeats
  $B -workload multitenant -index pgvector -strategy relaxed -ef 64 -concurrency 8 -out results/repeats
done
