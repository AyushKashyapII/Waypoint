#!/usr/bin/env bash
# demo.sh: one filtered search, run on pgvector and on Waypoint, side by side.
#
# It asks both systems the same question: "the 10 nearest vectors to this
# query, but only from tenant T". It shows that tenant T's rows exist, what
# each system returns, how long it took, and how many of the returned rows
# are in the exact answer (from the brute-force ground truth).
#
# Usage:
#   bench/demo.sh [query_id]       # default: the first small-tenant query
#   bench/demo.sh -r [query_id]    # also run pgvector with iterative scan (relaxed)
#   NOPAUSE=1 bench/demo.sh        # don't wait for Enter between steps
#
# Before recording, start these (both take a while, so don't film it):
#   docker start waypoint-pgvector            # the script prewarms it
#   go run ./cmd/server -addr :18080 -preload-sift data/sift -preload-mt data/multitenant
#
# Any small-tenant query shows the effect: in the benchmark, pgvector's default
# settings returned a full 10 results for 0% of small-tenant queries.
set -euo pipefail
cd "$(dirname "$0")/.."

ADDR=${ADDR:-http://localhost:18080}
PG=${PG:-waypoint-pgvector}
MT=data/multitenant
RELAXED=0
if [[ ${1:-} == -r ]]; then RELAXED=1; shift; fi

B=$'\e[1m'; DIM=$'\e[2m'; RED=$'\e[1;31m'; GRN=$'\e[1;32m'; CYA=$'\e[1;36m'; R=$'\e[0m'
step() { echo; echo "${CYA}━━ $* ${R}"; }
pause() { [[ -n ${NOPAUSE:-} ]] || read -rsp "${DIM}  (Enter)${R}" _ </dev/tty; echo; }
die() { echo "${RED}$*${R}" >&2; exit 1; }
psql_() { docker exec -i "$PG" psql -U postgres -d bench -qAt "$@"; }

# ---- checks (not part of the video) --------------------------------------
curl -fs "$ADDR/healthz" >/dev/null ||
	die "Waypoint is not running at $ADDR. Start it first:
  go run ./cmd/server -addr :18080 -preload-sift data/sift -preload-mt data/multitenant"
if [[ $(docker inspect -f '{{.State.Running}}' "$PG" 2>/dev/null) != true ]]; then
	echo "Starting $PG and loading it into memory (about 30 s)..."
	docker start "$PG" >/dev/null
	until psql_ -c "SELECT 1" >/dev/null 2>&1; do sleep 1; done
	psql_ -c "CREATE EXTENSION IF NOT EXISTS pg_prewarm" -c "SELECT pg_prewarm('items'), pg_prewarm('items_hnsw')" >/dev/null 2>&1
fi
# btree indexes (created for one benchmark run) let Postgres skip the HNSW
# index for small tenants, which is a different comparison.
if [[ -n $(psql_ -c "SELECT 1 FROM pg_indexes WHERE indexname IN ('items_tenant','items_price')") ]]; then
	die "The btree indexes items_tenant/items_price exist, so this would not test pgvector's HNSW index.
Drop them for the demo:
  docker exec $PG psql -U postgres -d bench -c 'DROP INDEX items_tenant, items_price'"
fi

# ---- pick the query ------------------------------------------------------
QID=${1:-$(awk -F, '$3=="small"{print $1; exit}' "$MT/queries.csv")}
read -r TENANT BUCKET < <(awk -F, -v q="$QID" '$1==q{print $2, $3}' "$MT/queries.csv")
[[ -n ${TENANT:-} ]] || die "query $QID not in $MT/queries.csv"

# Query vector (row QID of sift_query.fvecs) and its exact top-10 ids
# (row QID of groundtruth_k10.ivecs). Each record: int32 dim, then dim values.
read -r VEC TRUTH < <(python3 -I - "$QID" <<'PY'
import struct, sys
q = int(sys.argv[1])
def row(path, fmt):
    with open(path, "rb") as f:
        dim = struct.unpack("<i", f.read(4))[0]
        f.seek(q * (4 + 4 * dim) + 4)
        return struct.unpack("<%d%s" % (dim, fmt), f.read(4 * dim))
vec = row("data/sift/sift_query.fvecs", "f")
truth = row("data/multitenant/groundtruth_k10.ivecs", "i")
print("[" + ",".join("%g" % x for x in vec) + "]", ",".join(str(t) for t in truth if t >= 0))
PY
)

# ---- the demo ------------------------------------------------------------
clear 2>/dev/null || true
echo "${B}Find the 10 most similar items to a query, but only for one customer.${R}"
echo "${DIM}1,000,000 vectors (SIFT1M), 1,000 tenants. Same data in both systems.${R}"
pause

step "1. Does tenant $TENANT have data?"
echo "   SELECT count(*) FROM items WHERE tenant_id = $TENANT;"
COUNT=$(psql_ -c "SELECT count(*) FROM items WHERE tenant_id = $TENANT")
echo "   ${B}$COUNT rows${R}, so a correct answer has 10 results."
pause

# pgvector: run the query, print the number of rows, time and correct ids.
pg_search() { # $1 = iterative_scan setting
	local out ids time n hit
	out=$(psql_ -v vec="$VEC" <<SQL
SET hnsw.iterative_scan = $1;
\timing on
SELECT id FROM items WHERE tenant_id = $TENANT ORDER BY embedding <-> :'vec'::vector LIMIT 10;
SQL
)
	ids=$(grep -E '^[0-9]+$' <<<"$out" | paste -sd, - || true) # empty when 0 rows
	time=$(grep -oE 'Time: [0-9.]+' <<<"$out" | tail -1 | cut -d' ' -f2)
	n=$(grep -cE '^[0-9]+$' <<<"$out" || true)
	hit=$(comm -12 <(tr , '\n' <<<"$ids" | sort) <(tr , '\n' <<<"$TRUTH" | sort) | grep -c . || true)
	local c=$RED; [[ $n -ge 10 ]] && c=$GRN
	echo "   ${c}$n of 10 results${R}   ${time} ms   ($hit in the exact top 10)"
}

step "2. pgvector 1.0 (Postgres 17), HNSW index, default settings"
echo "   SELECT id FROM items WHERE tenant_id = $TENANT ORDER BY embedding <-> \$q LIMIT 10;"
pg_search off
pause

if [[ $RELAXED == 1 ]]; then
	step "2b. pgvector with hnsw.iterative_scan = relaxed_order"
	pg_search relaxed_order
	pause
fi

step "3. Waypoint, same query, same data"
echo "   POST /collections/sift/search  {\"k\":10, \"filter\":\"tenant_id = $TENANT\"}"
RESP=$(curl -fs -w '\n%{time_total}' -X POST "$ADDR/collections/sift/search" \
	-d "{\"vector\":$VEC,\"k\":10,\"filter\":\"tenant_id = $TENANT\"}")
RESP=$RESP python3 -I - "$TRUTH" <<PY
import json, os, sys
body, total = os.environ["RESP"].rsplit("\n", 1)
r = json.loads(body)
ids = [x["id"] for x in r["results"]]
truth = set(int(t) for t in sys.argv[1].split(",") if t)
i = r["info"]
c = "$GRN" if len(ids) >= 10 else "$RED"
print("   %s%d of 10 results$R   %.2f ms   (%d in the exact top 10)" % (
    c, len(ids), float(total) * 1000, len(truth & set(ids))))
print("   $DIM" + "planner chose %s: %d matching rows, %d distance computations$R" % (
    i["strategy"], i["matching_count"], i["distance_computations"]))
PY
pause

step "Over 10,000 queries like this (README, concurrency 8)"
echo "   share of queries that get all 10 results, and median latency:"
echo "   pgvector default             1.2%    1.66 ms"
echo "   pgvector relaxed_order      70.2%   43.6 ms"
echo "   pgvector + btree, relaxed   99.99%   6.73 ms"
echo "   ${B}Waypoint                     100%    0.90 ms${R}"
echo
echo "${DIM}   Query $QID, tenant $TENANT ($BUCKET). Times include the client round trip.${R}"
