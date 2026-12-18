#!/usr/bin/env bash
# Starts pgvector in Docker with the settings used for every published run,
# then loads SIFT1M + multi-tenant labels and builds the HNSW index
# (m = 16, ef_construction = 64, same as ours).
#
# Postgres settings (machine: 15 GiB RAM, 4 cores / 8 threads):
#   shared_buffers=3GB               table (~600 MB) + HNSW index (782 MB) fit in memory
#   maintenance_work_mem=3GB         HNSW build happens in memory (needs --shm-size >= this)
#   max_parallel_maintenance_workers=7  parallel index build
#   effective_cache_size=8GB, work_mem=64MB, random_page_cost=1.1 (data is in RAM)
#   synchronous_commit=off           load speed only; no writes during queries
set -euo pipefail
cd "$(dirname "$0")/.."

docker rm -f waypoint-pgvector >/dev/null 2>&1 || true
docker run -d --name waypoint-pgvector -p 127.0.0.1:5433:5432 \
  -e POSTGRES_PASSWORD=bench -e POSTGRES_DB=bench --shm-size=4g \
  pgvector/pgvector:pg17 \
  -c shared_buffers=3GB -c maintenance_work_mem=3GB -c max_parallel_maintenance_workers=7 \
  -c max_parallel_workers=8 -c effective_cache_size=8GB -c work_mem=64MB -c max_connections=50 \
  -c random_page_cost=1.1 -c synchronous_commit=off
until docker exec waypoint-pgvector pg_isready -U postgres -d bench >/dev/null 2>&1; do sleep 1; done
sleep 3
go run ./cmd/pgload
