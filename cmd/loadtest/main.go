// Command loadtest runs simultaneous inserts and filtered searches against a
// running server for a fixed duration and reports errors and latency.
//
//	go run ./cmd/server -preload-sift data/sift -preload-mt data/multitenant &
//	go run ./cmd/loadtest -duration 10m
//
// Search mix: 70% filtered to one tenant (tenant chosen as in queries.csv),
// 20% filtered by a price range of random width, 10% unfiltered. Inserts add
// new rows built from sift_learn.fvecs with random labels, at a fixed rate.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
)

type stats struct {
	mu       sync.Mutex
	lat      []float64 // ms
	errors   atomic.Int64
	requests atomic.Int64
	byStatus sync.Map
}

func (s *stats) record(d time.Duration, err error, status int) {
	s.requests.Add(1)
	if err != nil || status >= 300 {
		s.errors.Add(1)
		key := fmt.Sprint(status)
		if err != nil {
			key = err.Error()
		}
		v, _ := s.byStatus.LoadOrStore(key, new(atomic.Int64))
		v.(*atomic.Int64).Add(1)
		return
	}
	s.mu.Lock()
	s.lat = append(s.lat, float64(d.Microseconds())/1000)
	s.mu.Unlock()
}

type summary struct {
	Requests int64            `json:"requests"`
	Errors   int64            `json:"errors"`
	ErrorsBy map[string]int64 `json:"errors_by,omitempty"`
	PerSec   float64          `json:"per_second"`
	P50Ms    float64          `json:"p50_ms"`
	P95Ms    float64          `json:"p95_ms"`
	P99Ms    float64          `json:"p99_ms"`
	MaxMs    float64          `json:"max_ms"`
}

func (s *stats) summary(dur time.Duration) summary {
	s.mu.Lock()
	lat := slices.Clone(s.lat)
	s.mu.Unlock()
	slices.Sort(lat)
	pct := func(p float64) float64 {
		if len(lat) == 0 {
			return 0
		}
		return lat[max(0, int(math.Ceil(p*float64(len(lat))))-1)]
	}
	out := summary{Requests: s.requests.Load(), Errors: s.errors.Load(), PerSec: float64(s.requests.Load()) / dur.Seconds(),
		P50Ms: pct(0.5), P95Ms: pct(0.95), P99Ms: pct(0.99), ErrorsBy: map[string]int64{}}
	if len(lat) > 0 {
		out.MaxMs = lat[len(lat)-1]
	}
	s.byStatus.Range(func(k, v any) bool { out.ErrorsBy[k.(string)] = v.(*atomic.Int64).Load(); return true })
	return out
}

func main() {
	addr := flag.String("addr", "http://localhost:8080", "server URL")
	coll := flag.String("collection", "sift", "collection name")
	duration := flag.Duration("duration", 10*time.Minute, "test duration")
	searchers := flag.Int("searchers", runtime.NumCPU(), "concurrent search clients")
	insertRate := flag.Int("insert-rate", 500, "rows inserted per second")
	batch := flag.Int("insert-batch", 50, "rows per insert request")
	siftDir := flag.String("sift-dir", "data/sift", "SIFT1M directory")
	mtDir := flag.String("mt-dir", "data/multitenant", "gendata directory")
	out := flag.String("out", "results", "results directory")
	flag.Parse()

	queries, dim, err := dataset.ReadFvecsFile(filepath.Join(*siftDir, "sift_query.fvecs"))
	check(err)
	learn, _, err := dataset.ReadFvecsFile(filepath.Join(*siftDir, "sift_learn.fvecs"))
	check(err)
	qts, err := dataset.ReadQueriesFile(filepath.Join(*mtDir, dataset.QueriesFile))
	check(err)

	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: *searchers + 4}}
	post := func(path string, body any) (int, error) {
		b, _ := json.Marshal(body)
		resp, err := client.Post(*addr+"/collections/"+*coll+path, "application/json", bytes.NewReader(b))
		if err != nil {
			return 0, err
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()
	var searchStats, insertStats stats
	var inserted atomic.Int64
	var wg sync.WaitGroup

	nq := len(queries) / dim
	for w := range *searchers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(w), 99))
			for ctx.Err() == nil {
				q := rng.IntN(nq)
				req := map[string]any{"vector": queries[q*dim : (q+1)*dim], "k": 10}
				switch r := rng.IntN(10); {
				case r < 7:
					req["filter"] = fmt.Sprintf("tenant_id = %d", qts[q%len(qts)].TenantID)
				case r < 9:
					lo := rng.Float64() * 900
					req["filter"] = fmt.Sprintf("price >= %.2f AND price < %.2f", lo, lo+math.Pow(10, rng.Float64()*2))
				}
				t0 := time.Now()
				status, err := post("/search", req)
				if ctx.Err() == nil {
					searchStats.record(time.Since(t0), err, status)
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewPCG(7, 7))
		interval := time.Duration(float64(time.Second) * float64(*batch) / float64(*insertRate))
		tick := time.NewTicker(interval)
		defer tick.Stop()
		nl := len(learn) / dim
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			rows := make([]map[string]any, *batch)
			for i := range rows {
				src := learn[rng.IntN(nl)*dim:]
				v := make([]float32, dim)
				for j := range v {
					v[j] = src[j] + float32(rng.IntN(5)-2) // learn vector plus small noise
				}
				rows[i] = map[string]any{"vector": v, "attributes": map[string]any{
					"tenant_id": rng.IntN(1000), "category": fmt.Sprintf("cat_%02d", rng.IntN(20)),
					"price": math.Round(rng.Float64()*100000) / 100,
				}}
			}
			t0 := time.Now()
			status, err := post("/rows", map[string]any{"rows": rows})
			insertStats.record(time.Since(t0), err, status)
			if err == nil && status == 200 {
				inserted.Add(int64(len(rows)))
			}
		}
	}()

	start := time.Now()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s := searchStats.summary(time.Since(start))
				fmt.Printf("%v: %d searches (%.0f/s, p99 %.1f ms), %d rows inserted, %d errors\n",
					time.Since(start).Round(time.Second), s.Requests, s.PerSec, s.P99Ms, inserted.Load(),
					searchStats.errors.Load()+insertStats.errors.Load())
			}
		}
	}()
	wg.Wait()
	elapsed := time.Since(start)

	report := map[string]any{
		"date": time.Now().Format(time.RFC3339), "duration_s": elapsed.Seconds(),
		"searchers": *searchers, "insert_rate": *insertRate, "insert_batch": *batch,
		"rows_inserted": inserted.Load(),
		"search":        searchStats.summary(elapsed), "insert": insertStats.summary(elapsed),
		"go_version": runtime.Version(), "cores": runtime.NumCPU(),
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(b))
	check(os.MkdirAll(*out, 0o755))
	path := filepath.Join(*out, "loadtest_"+time.Now().Format("20060102-150405")+".json")
	check(os.WriteFile(path, append(b, '\n'), 0o644))
	fmt.Println("wrote", path)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
}
