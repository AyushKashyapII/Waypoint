// Command server serves collections over HTTP (see internal/server for the
// API).
//
//	go run ./cmd/server -addr :8080
//	go run ./cmd/server -preload-sift data/sift -preload-mt data/multitenant
//
// With -preload-sift, a collection named "sift" is created at startup from
// SIFT1M (with the gendata labels if -preload-mt is given), using a cached
// HNSW graph from -graph-cache when one matches.
//
// On SIGINT or SIGTERM the server stops accepting connections and waits up
// to -shutdown-timeout for in-flight requests to finish. (There is no write-
// ahead log to flush: persistence is out of scope, see PROJECT.md.)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AyushKashyapII/Waypoint/internal/dataset"
	"github.com/AyushKashyapII/Waypoint/internal/server"
	"github.com/AyushKashyapII/Waypoint/pkg/collection"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	maxBody := flag.Int64("max-body", 64<<20, "max request body bytes")
	timeout := flag.Duration("timeout", 30*time.Second, "per-request timeout")
	maxSearches := flag.Int("max-searches", 64, "max concurrent searches")
	shutdownTimeout := flag.Duration("shutdown-timeout", 30*time.Second, "graceful shutdown limit")
	preloadSIFT := flag.String("preload-sift", "", "SIFT1M directory to preload as collection \"sift\"")
	preloadMT := flag.String("preload-mt", "", "gendata directory with labels for the preloaded collection")
	graphCache := flag.String("graph-cache", "data/graphs", "directory of cached HNSW graphs for preloading")
	flag.Parse()

	s := server.New(server.Options{MaxBodyBytes: *maxBody, RequestTimeout: *timeout, MaxConcurrentSearches: *maxSearches})
	if *preloadSIFT != "" {
		c, err := preload(*preloadSIFT, *preloadMT, *graphCache)
		if err != nil {
			log.Fatal(err)
		}
		if err := s.Add(c); err != nil {
			log.Fatal(err)
		}
	}

	srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Printf("listening on %s", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	log.Printf("shutting down (waiting up to %v for in-flight requests)", *shutdownTimeout)
	sctx, cancel := context.WithTimeout(context.Background(), *shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	s.Close()
	log.Print("stopped")
}

func preload(siftDir, mtDir, graphCache string) (*collection.Collection, error) {
	start := time.Now()
	base, dim, err := dataset.ReadFvecsFile(filepath.Join(siftDir, "sift_base.fvecs"))
	if err != nil {
		return nil, err
	}
	var attrs []dataset.Attributes
	if mtDir != "" {
		if attrs, err = dataset.ReadAttributesFile(filepath.Join(mtDir, dataset.AttributesFile)); err != nil {
			return nil, err
		}
	}
	c, err := collection.New(collection.Config{
		Name: "sift", Dimension: dim, Metric: "l2",
		Schema: []collection.Column{
			{Name: "tenant_id", Type: "int", Indexed: true},
			{Name: "category", Type: "string", Indexed: true},
			{Name: "price", Type: "float", Indexed: true},
		},
	})
	if err != nil {
		return nil, err
	}
	n := len(base) / dim
	rows := make([]collection.Row, 0, 100_000)
	for r := range n {
		row := collection.Row{ID: uint64(r), Vector: base[r*dim : (r+1)*dim]}
		if attrs != nil {
			a := attrs[r]
			row.Attributes = map[string]any{"tenant_id": a.TenantID, "category": a.Category, "price": a.Price}
		}
		rows = append(rows, row)
		if len(rows) == cap(rows) || r == n-1 {
			if err := c.LoadRows(rows); err != nil {
				return nil, err
			}
			rows = rows[:0]
		}
	}
	cfg := c.Config().HNSW
	path := filepath.Join(graphCache, fmt.Sprintf("sift%d_M%d_efc%d.hnsw", n, cfg.M, cfg.EfConstruction))
	if f, err := os.Open(path); err == nil {
		err = c.ReadGraph(f)
		f.Close()
		if err == nil {
			log.Printf("preloaded %d rows with cached graph %s in %v", n, path, time.Since(start).Round(time.Millisecond))
			return c, nil
		}
		log.Printf("ignoring graph cache: %v", err)
	}
	log.Printf("building HNSW graph for %d rows...", n)
	c.BuildGraph(nil)
	log.Printf("preloaded %d rows in %v", n, time.Since(start).Round(time.Millisecond))
	return c, nil
}
