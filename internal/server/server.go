// Package server exposes collections over HTTP with JSON bodies.
//
//	GET    /healthz
//	GET    /collections                     list collection names
//	POST   /collections                     create (body: collection.Config)
//	GET    /collections/{name}              stats
//	DELETE /collections/{name}              drop
//	POST   /collections/{name}/rows         insert {"rows": [{"id": 1, "vector": [...], "attributes": {...}}]}
//	                                        ("id" may be omitted: the server assigns one)
//	POST   /collections/{name}/delete       {"ids": [1, 2]}
//	POST   /collections/{name}/search       {"vector": [...], "k": 10, "filter": "tenant_id = 42",
//	                                         "ef_search": 64, "strategy": "auto", "include_attributes": false}
//
// Limits: request bodies are capped (MaxBodyBytes), each request has a
// timeout (RequestTimeout), and at most MaxConcurrentSearches searches run
// at once; extra searches wait up to the timeout, then get 503.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/AyushKashyapII/Waypoint/pkg/collection"
)

// Options configures a Server.
type Options struct {
	MaxBodyBytes          int64         // default 64 MiB
	RequestTimeout        time.Duration // default 30s
	MaxConcurrentSearches int           // default 64
}

// Server holds the collections and serves the HTTP API.
type Server struct {
	opts Options

	mu    sync.RWMutex
	colls map[string]*entry

	searchSlots chan struct{}
}

type entry struct {
	c      *collection.Collection
	idMu   sync.Mutex // serialises inserts that need server-assigned IDs
	nextID uint64
}

// New returns a server with no collections.
func New(opts Options) *Server {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 64 << 20
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = 30 * time.Second
	}
	if opts.MaxConcurrentSearches <= 0 {
		opts.MaxConcurrentSearches = 64
	}
	return &Server{opts: opts, colls: map[string]*entry{}, searchSlots: make(chan struct{}, opts.MaxConcurrentSearches)}
}

// Add registers an existing collection (e.g. one preloaded at startup).
func (s *Server) Add(c *collection.Collection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := c.Config().Name
	if _, ok := s.colls[name]; ok {
		return fmt.Errorf("collection %q already exists", name)
	}
	s.colls[name] = &entry{c: c, nextID: c.NextID()}
	return nil
}

// Handler returns the HTTP handler with limits applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /collections", s.list)
	mux.HandleFunc("POST /collections", s.create)
	mux.HandleFunc("GET /collections/{name}", s.stats)
	mux.HandleFunc("DELETE /collections/{name}", s.drop)
	mux.HandleFunc("POST /collections/{name}/rows", s.insert)
	mux.HandleFunc("POST /collections/{name}/delete", s.delete)
	mux.HandleFunc("POST /collections/{name}/search", s.search)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes)
		ctx, cancel := context.WithTimeout(r.Context(), s.opts.RequestTimeout)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Close closes every collection.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.colls {
		e.c.Close()
	}
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) *entry {
	s.mu.RLock()
	e := s.colls[r.PathValue("name")]
	s.mu.RUnlock()
	if e == nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("collection %q not found", r.PathValue("name")))
	}
	return e
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	names := make([]string, 0, len(s.colls))
	for n := range s.colls {
		names = append(names, n)
	}
	s.mu.RUnlock()
	sort.Strings(names)
	writeJSON(w, 200, map[string][]string{"collections": names})
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var cfg collection.Config
	if !decode(w, r, &cfg) {
		return
	}
	if cfg.Name == "" {
		writeError(w, 400, errors.New("name is required"))
		return
	}
	c, err := collection.New(cfg)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	if err := s.Add(c); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusCreated, c.Config())
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	if e := s.get(w, r); e != nil {
		writeJSON(w, 200, e.c.Stats())
	}
}

func (s *Server) drop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.mu.Lock()
	e := s.colls[name]
	delete(s.colls, name)
	s.mu.Unlock()
	if e == nil {
		writeError(w, 404, fmt.Errorf("collection %q not found", name))
		return
	}
	e.c.Close()
	w.WriteHeader(http.StatusNoContent)
}

type insertRow struct {
	ID         *uint64        `json:"id"`
	Vector     []float32      `json:"vector"`
	Attributes map[string]any `json:"attributes"`
}

func (s *Server) insert(w http.ResponseWriter, r *http.Request) {
	e := s.get(w, r)
	if e == nil {
		return
	}
	var body struct {
		Rows []insertRow `json:"rows"`
	}
	if !decode(w, r, &body) {
		return
	}
	e.idMu.Lock()
	defer e.idMu.Unlock()
	rows := make([]collection.Row, len(body.Rows))
	next := max(e.nextID, e.c.NextID())
	for i, in := range body.Rows {
		rows[i] = collection.Row{Vector: in.Vector, Attributes: in.Attributes}
		if in.ID != nil {
			rows[i].ID = *in.ID
		} else {
			rows[i].ID = next
			next++
		}
	}
	if err := e.c.Insert(rows); err != nil {
		writeError(w, 400, err)
		return
	}
	e.nextID = max(next, e.c.NextID())
	ids := make([]uint64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	writeJSON(w, 200, map[string]any{"inserted": len(rows), "ids": ids})
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	e := s.get(w, r)
	if e == nil {
		return
	}
	var body struct {
		IDs []uint64 `json:"ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	n, err := e.c.Delete(body.IDs)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]int{"deleted": n})
}

type searchRequest struct {
	Vector []float32 `json:"vector"`
	K      int       `json:"k"`
	Filter string    `json:"filter"`
	collection.SearchOptions
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	e := s.get(w, r)
	if e == nil {
		return
	}
	var req searchRequest
	if !decode(w, r, &req) {
		return
	}
	if req.K == 0 {
		req.K = 10
	}
	select {
	case s.searchSlots <- struct{}{}:
		defer func() { <-s.searchSlots }()
	case <-r.Context().Done():
		writeError(w, http.StatusServiceUnavailable, errors.New("too many concurrent searches"))
		return
	}
	res, info, err := e.c.Search(req.Vector, req.K, req.Filter, req.SearchOptions)
	if err != nil {
		writeError(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"results": res, "info": info})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, err)
		} else {
			writeError(w, 400, fmt.Errorf("bad request body: %w", err))
		}
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, 400, errors.New("bad request body: trailing data"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
