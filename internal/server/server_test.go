package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func do(t *testing.T, h http.Handler, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if s, ok := body.(string); ok {
		buf.WriteString(s)
	} else if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, &buf))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestAPI(t *testing.T) {
	s := New(Options{})
	h := s.Handler()

	code, _ := do(t, h, "POST", "/collections", map[string]any{
		"name": "docs", "dimension": 3, "metric": "l2",
		"schema": []map[string]any{{"name": "tenant_id", "type": "int", "indexed": true}},
	})
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	if code, _ := do(t, h, "POST", "/collections", map[string]any{"name": "docs", "dimension": 3}); code != 409 {
		t.Errorf("duplicate create: %d", code)
	}

	rows := []map[string]any{}
	for i := range 50 {
		rows = append(rows, map[string]any{
			"vector": []float32{float32(i), 0, 0}, "attributes": map[string]any{"tenant_id": i % 2},
		})
	}
	code, out := do(t, h, "POST", "/collections/docs/rows", map[string]any{"rows": rows})
	if code != 200 || out["inserted"].(float64) != 50 {
		t.Fatalf("insert: %d %v", code, out)
	}

	code, out = do(t, h, "POST", "/collections/docs/search", map[string]any{
		"vector": []float32{10.2, 0, 0}, "k": 3, "filter": "tenant_id = 1", "include_attributes": true,
	})
	if code != 200 {
		t.Fatalf("search: %d %v", code, out)
	}
	res := out["results"].([]any)
	first := res[0].(map[string]any)
	if len(res) != 3 || first["id"].(float64) != 11 || out["info"].(map[string]any)["strategy"] != "pre" {
		t.Errorf("search results: %v", out)
	}

	if code, out := do(t, h, "POST", "/collections/docs/delete", map[string]any{"ids": []int{11}}); code != 200 || out["deleted"].(float64) != 1 {
		t.Errorf("delete: %d %v", code, out)
	}
	code, out = do(t, h, "GET", "/collections/docs", nil)
	if code != 200 || out["live"].(float64) != 49 {
		t.Errorf("stats: %d %v", code, out)
	}

	// Errors.
	for _, c := range []struct {
		method, path string
		body         any
		want         int
	}{
		{"GET", "/collections/nope", nil, 404},
		{"POST", "/collections/docs/search", map[string]any{"vector": []float32{1}}, 400},
		{"POST", "/collections/docs/search", map[string]any{"vector": []float32{1, 2, 3}, "filter": "bad =="}, 400},
		{"POST", "/collections/docs/search", `{"vector": [1,2,3], "bogus": 1}`, 400},
		{"POST", "/collections/docs/rows", `{"rows": [{"vector": [1,2,3], "attributes": {"tenant_id": 1.5}}]}`, 400},
		{"POST", "/collections/docs/rows", `not json`, 400},
	} {
		if code, out := do(t, h, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s: %d (%v), want %d", c.method, c.path, code, out, c.want)
		}
	}
	if code, _ := do(t, h, "DELETE", "/collections/docs", nil); code != 204 {
		t.Errorf("drop: %d", code)
	}
}

func TestBodyLimit(t *testing.T) {
	s := New(Options{MaxBodyBytes: 100})
	h := s.Handler()
	big := `{"name": "x", "dimension": 3, "metric": "` + strings.Repeat("a", 200) + `"}`
	if code, _ := do(t, h, "POST", "/collections", big); code != 413 {
		t.Errorf("oversized body: %d, want 413", code)
	}
}

func TestSearchLimit(t *testing.T) {
	s := New(Options{MaxConcurrentSearches: 1, RequestTimeout: 50 * time.Millisecond})
	h := s.Handler()
	do(t, h, "POST", "/collections", map[string]any{"name": "c", "dimension": 2})
	s.searchSlots <- struct{}{} // occupy the only slot
	code, _ := do(t, h, "POST", "/collections/c/search", map[string]any{"vector": []float32{1, 2}})
	if code != 503 {
		t.Errorf("search with no free slot: %d, want 503", code)
	}
	<-s.searchSlots
}

func TestConcurrentAutoIDs(t *testing.T) {
	s := New(Options{})
	h := s.Handler()
	do(t, h, "POST", "/collections", map[string]any{"name": "c", "dimension": 2})
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"rows": [{"vector": [%d, 1]}, {"vector": [%d, 2]}]}`, i, i)
			if code, out := do(t, h, "POST", "/collections/c/rows", body); code != 200 {
				t.Errorf("insert: %d %v", code, out)
			}
		}()
	}
	wg.Wait()
	if _, out := do(t, h, "GET", "/collections/c", nil); out["live"].(float64) != 40 {
		t.Errorf("live = %v, want 40", out["live"])
	}
}
