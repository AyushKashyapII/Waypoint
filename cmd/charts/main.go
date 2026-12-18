// Command charts reads the benchmark results in results/ and writes the
// charts in docs/charts/ (static SVG) and the tables in docs/results.md.
// For every configuration it uses the most recent run.
//
//	go run ./cmd/charts
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type metrics struct {
	Queries        int     `json:"queries"`
	Recall         float64 `json:"recall"`
	FullResultRate float64 `json:"full_result_rate"`
	P50Ms          float64 `json:"p50_ms"`
	P95Ms          float64 `json:"p95_ms"`
	P99Ms          float64 `json:"p99_ms"`
	QPS            float64 `json:"qps"`
}

type report struct {
	file         string
	Date         string             `json:"date"`
	Commit       string             `json:"commit"`
	Workload     string             `json:"workload"`
	Index        string             `json:"index"`
	Params       map[string]any     `json:"index_params"`
	Concurrency  int                `json:"concurrency"`
	BuildSeconds float64            `json:"build_seconds"`
	RSSAfter     uint64             `json:"rss_after_build_bytes"`
	Overall      metrics            `json:"overall"`
	ByBucket     map[string]metrics `json:"by_bucket"`
	Strategies   map[string]int     `json:"strategies"`
	Machine      struct {
		CPU   string `json:"cpu"`
		Cores int    `json:"cores"`
	} `json:"machine"`
	GoVersion string `json:"go_version"`
}

func (r *report) param(k string) string {
	v, ok := r.Params[k]
	if !ok {
		return ""
	}
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// system names a configuration the way the README does.
func (r *report) system() string {
	switch r.Index {
	case "collection":
		s := r.param("strategy")
		if s == "auto" {
			return "Waypoint (planner)"
		}
		return "Waypoint " + map[string]string{"pre": "pre-filter", "post": "post-filter", "in": "in-traversal"}[s]
	case "pgvector", "pgvector-btree":
		name := "pgvector"
		switch r.param("hnsw.iterative_scan") {
		case "off":
			name += " default"
		case "relaxed_order":
			name += " relaxed"
		case "strict_order":
			name += " strict"
		}
		if r.Index == "pgvector-btree" {
			name += " + btree"
		}
		if ms := r.param("hnsw.max_scan_tuples"); ms != "" && ms != "20000" {
			name += " (max_scan " + ms + ")"
		}
		return name
	case "flat":
		return "Brute force"
	}
	return r.Index
}

func (r *report) ef() string {
	if e := r.param("efSearch"); e != "" {
		return e
	}
	return r.param("hnsw.ef_search")
}

func main() {
	dir := flag.String("results", "results", "results directory")
	out := flag.String("out", "docs", "output directory")
	flag.Parse()

	files, _ := filepath.Glob(filepath.Join(*dir, "*.json"))
	sort.Strings(files) // file names start with a timestamp: later wins
	latest := map[string]*report{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var r report
		if json.Unmarshal(b, &r) != nil || r.Workload == "" {
			continue
		}
		r.file = filepath.Base(f)
		if r.Workload == "selectivity" && len(r.ByBucket) < 9 {
			continue // early runs with fewer selectivity points
		}
		key := fmt.Sprintf("%s|%s|%d|%s", r.Workload, r.system(), r.Concurrency, r.ef())
		latest[key] = &r
	}
	get := func(workload, system string, conc int, ef string) *report {
		if ef != "" {
			return latest[fmt.Sprintf("%s|%s|%d|%s", workload, system, conc, ef)]
		}
		var best *report
		for _, r := range latest {
			if r.Workload == workload && r.system() == system && r.Concurrency == conc && (best == nil || r.file > best.file) {
				best = r
			}
		}
		return best
	}

	charts := filepath.Join(*out, "charts")
	must(os.MkdirAll(charts, 0o755))

	// Central chart: selectivity vs p99, recall, full-result rate.
	type entry struct {
		system string
		dashed bool
	}
	selSystems := []entry{
		{"Waypoint (planner)", false}, {"pgvector default", true}, {"Waypoint pre-filter", false},
		{"Waypoint post-filter", false}, {"Waypoint in-traversal", false},
		{"pgvector relaxed", true}, {"pgvector strict", true},
	}
	sels := []string{"0.01%", "0.1%", "0.5%", "1%", "2%", "5%", "10%", "25%", "50%"}
	selX := func(s string) float64 { v, _ := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64); return v }
	for _, metric := range []struct {
		file, title, ylabel string
		ylog                bool
		ymin, ymax          float64
		val                 func(metrics) float64
		strategies          bool // also plot Waypoint's forced strategies
	}{
		{"selectivity_p99.svg", "p99 latency by filter selectivity (SIFT1M, concurrency 1)", "p99 latency (ms, log scale)", true, 0, 0, func(m metrics) float64 { return m.P99Ms }, true},
		{"selectivity_recall.svg", "Recall@10 by filter selectivity (SIFT1M, concurrency 1)", "recall@10", false, 0, 1, func(m metrics) float64 { return m.Recall }, false},
		{"selectivity_full.svg", "Queries returning all 10 results (SIFT1M, concurrency 1)", "full-result rate", false, 0, 1, func(m metrics) float64 { return m.FullResultRate }, false},
	} {
		var series []line
		for i, e := range selSystems {
			if !metric.strategies && strings.HasPrefix(e.system, "Waypoint ") && e.system != "Waypoint (planner)" {
				continue
			}
			r := get("selectivity", e.system, 1, "")
			if r == nil {
				continue
			}
			l := line{name: e.system, color: palette[i], dashed: e.dashed}
			for _, s := range sels {
				if m, ok := r.ByBucket[s]; ok {
					l.pts = append(l.pts, pt{selX(s), metric.val(m)})
				}
			}
			series = append(series, l)
		}
		must(lineChart(filepath.Join(charts, metric.file), chartSpec{
			title: metric.title, xlabel: "filter selectivity (% of rows matching, log scale)",
			ylabel: metric.ylabel, xlog: true, ylog: metric.ylog, ymin: metric.ymin, ymax: metric.ymax,
			xfmt: func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) + "%" },
		}, series))
	}

	// Unfiltered recall vs QPS.
	var rq []line
	for i, sys := range []string{"Waypoint (planner)", "pgvector default"} {
		l := line{name: sys, color: palette[i], dashed: i == 1}
		var pts []pt
		for _, r := range latest {
			if r.Workload == "sift-unfiltered" && r.system() == sys && r.Concurrency == 8 {
				pts = append(pts, pt{r.Overall.Recall, r.Overall.QPS})
			}
		}
		sort.Slice(pts, func(a, b int) bool { return pts[a].x < pts[b].x })
		l.pts = pts
		if len(pts) > 0 {
			rq = append(rq, l)
		}
	}
	must(lineChart(filepath.Join(charts, "sift_recall_qps.svg"), chartSpec{
		title:  "Unfiltered SIFT1M: recall vs throughput (efSearch sweep, concurrency 8)",
		xlabel: "recall@10", ylabel: "queries per second (log scale)", ylog: true,
		xfmt: func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) },
	}, rq))

	must(writeTables(filepath.Join(*out, "results.md"), latest, get))
	fmt.Println("wrote", charts, "and", filepath.Join(*out, "results.md"))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "charts:", err)
		os.Exit(1)
	}
}

func writeTables(path string, latest map[string]*report, get func(w, s string, c int, ef string) *report) error {
	var b strings.Builder
	pct := func(v float64) string { return strconv.FormatFloat(v*100, 'f', 1, 64) + "%" }
	ms := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	b.WriteString("# Benchmark results\n\nGenerated by `go run ./cmd/charts` from the most recent run of each configuration in `results/`.\n")
	b.WriteString("Each row links the JSON file holding the full run (machine, commit, parameters, per-bucket metrics).\n\n")

	table := func(title, workload string, conc int, systems []string, buckets []string) {
		fmt.Fprintf(&b, "## %s (concurrency %d)\n\n", title, conc)
		b.WriteString("| System | Bucket | Recall@10 | Full-result rate | p50 ms | p99 ms | QPS | Strategies | Run |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, sys := range systems {
			r := get(workload, sys, conc, "")
			if r == nil {
				continue
			}
			strat := ""
			if len(r.Strategies) > 0 {
				keys := make([]string, 0, len(r.Strategies))
				for k := range r.Strategies {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					strat += fmt.Sprintf("%s %d, ", k, r.Strategies[k])
				}
				strat = strings.TrimSuffix(strat, ", ")
			}
			o := r.Overall
			fmt.Fprintf(&b, "| %s (ef %s) | **all** | %.4f | %s | %s | %s | %.0f | %s | [json](../results/%s) |\n",
				sys, r.ef(), o.Recall, pct(o.FullResultRate), ms(o.P50Ms), ms(o.P99Ms), o.QPS, strat, r.file)
			for _, bk := range buckets {
				if m, ok := r.ByBucket[bk]; ok {
					fmt.Fprintf(&b, "| | %s | %.4f | %s | %s | %s | | | |\n", bk, m.Recall, pct(m.FullResultRate), ms(m.P50Ms), ms(m.P99Ms))
				}
			}
		}
		b.WriteString("\n")
	}
	mtSystems := []string{"Waypoint (planner)", "pgvector default", "pgvector relaxed", "pgvector strict",
		"pgvector relaxed (max_scan 100000)", "pgvector default + btree", "pgvector relaxed + btree"}
	table("Multi-tenant (headline)", "multitenant", 8, mtSystems, []string{"small", "medium", "large"})
	table("Multi-tenant (headline)", "multitenant", 1, mtSystems, []string{"small", "medium", "large"})
	sels := []string{"50%", "25%", "10%", "5%", "2%", "1%", "0.5%", "0.1%", "0.01%"}
	selSystems := []string{"Waypoint (planner)", "Waypoint pre-filter", "Waypoint post-filter", "Waypoint in-traversal",
		"pgvector default", "pgvector relaxed", "pgvector strict", "pgvector default + btree", "pgvector relaxed + btree"}
	table("Fixed selectivity", "selectivity", 8, selSystems, sels)
	table("Fixed selectivity", "selectivity", 1, selSystems, sels)

	b.WriteString("## Unfiltered SIFT1M (concurrency 8)\n\n| System | efSearch | Recall@10 | p50 ms | p99 ms | QPS | Build s | Run |\n|---|---|---|---|---|---|---|---|\n")
	var rows []*report
	for _, r := range latest {
		if r.Workload == "sift-unfiltered" && r.Concurrency == 8 && r.Index != "dummy" {
			rows = append(rows, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].system() != rows[j].system() {
			return rows[i].system() > rows[j].system()
		}
		a, _ := strconv.Atoi(rows[i].ef())
		c, _ := strconv.Atoi(rows[j].ef())
		return a < c
	})
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %.4f | %s | %s | %.0f | %.0f | [json](../results/%s) |\n",
			r.system(), r.ef(), r.Overall.Recall, ms(r.Overall.P50Ms), ms(r.Overall.P99Ms), r.Overall.QPS, r.BuildSeconds, r.file)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// ---- minimal static SVG line chart ----

// Categorical slots 1-8 of the default palette (light mode), in fixed order.
var palette = []string{"#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac", "#008a17", "#6a4ce2", "#ec4647"}

type pt struct{ x, y float64 }

type line struct {
	name   string
	color  string
	dashed bool
	pts    []pt
}

type chartSpec struct {
	title, xlabel, ylabel string
	xlog, ylog            bool
	ymin, ymax            float64 // fixed y range if ymax > ymin
	xfmt                  func(float64) string
}

func lineChart(path string, spec chartSpec, series []line) error {
	const (
		W, H                  = 860, 520
		left, right, top, bot = 78, 230, 56, 64
		ink, ink2, grid, surf = "#191919", "#666666", "#e6e6e6", "#ffffff"
	)
	pw, ph := float64(W-left-right), float64(H-top-bot)

	xmin, xmax, ymin, ymax := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, s := range series {
		for _, p := range s.pts {
			xmin, xmax = math.Min(xmin, p.x), math.Max(xmax, p.x)
			if !spec.ylog || p.y > 0 {
				ymin, ymax = math.Min(ymin, p.y), math.Max(ymax, p.y)
			}
		}
	}
	if spec.ymax > spec.ymin {
		ymin, ymax = spec.ymin, spec.ymax
	}
	if math.IsInf(xmin, 0) {
		return fmt.Errorf("%s: no data", path)
	}
	tr := func(v float64, log bool) float64 {
		if log {
			return math.Log10(v)
		}
		return v
	}
	var xticks, yticks []float64
	if spec.xlog {
		xmin, xmax = math.Pow(10, math.Floor(math.Log10(xmin))), math.Pow(10, math.Ceil(math.Log10(xmax)))
		for v := xmin; v <= xmax*1.0001; v *= 10 {
			xticks = append(xticks, v)
		}
	} else {
		pad := (xmax - xmin) * 0.05
		xmin, xmax = xmin-pad, xmax+pad
		xticks = niceTicks(xmin, xmax)
	}
	if spec.ylog {
		ymin, ymax = math.Pow(10, math.Floor(math.Log10(ymin))), math.Pow(10, math.Ceil(math.Log10(ymax)))
		for v := ymin; v <= ymax*1.0001; v *= 10 {
			yticks = append(yticks, v)
		}
	} else {
		if spec.ymax <= spec.ymin {
			pad := (ymax - ymin) * 0.08
			ymin, ymax = ymin-pad, ymax+pad
		}
		yticks = niceTicks(ymin, ymax)
	}
	X := func(v float64) float64 {
		return float64(left) + (tr(v, spec.xlog)-tr(xmin, spec.xlog))/(tr(xmax, spec.xlog)-tr(xmin, spec.xlog))*pw
	}
	Y := func(v float64) float64 {
		return float64(top) + ph - (tr(v, spec.ylog)-tr(ymin, spec.ylog))/(tr(ymax, spec.ylog)-tr(ymin, spec.ylog))*ph
	}
	fy := func(v float64) string {
		if v >= 1000 { // 12,000 rather than 1.2e+04
			n := strconv.FormatFloat(v, 'f', 0, 64)
			for i := len(n) - 3; i > 0; i -= 3 {
				n = n[:i] + "," + n[i:]
			}
			return n
		}
		return strconv.FormatFloat(v, 'g', 4, 64)
	}
	fx := spec.xfmt
	if fx == nil {
		fx = fy
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" font-family="system-ui, -apple-system, Segoe UI, sans-serif" role="img" aria-label="%s">`+"\n", W, H, W, H, esc(spec.title))
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`+"\n", W, H, surf)
	fmt.Fprintf(&b, `<text x="%d" y="30" font-size="16" font-weight="600" fill="%s">%s</text>`+"\n", left, ink, esc(spec.title))
	for _, t := range yticks {
		if t < ymin-1e-9 || t > ymax+1e-9 {
			continue
		}
		y := Y(t)
		fmt.Fprintf(&b, `<line x1="%d" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="1"/>`+"\n", left, float64(left)+pw, y, y, grid)
		fmt.Fprintf(&b, `<text x="%d" y="%.1f" font-size="12" fill="%s" text-anchor="end" dominant-baseline="middle">%s</text>`+"\n", left-8, y, ink2, fy(t))
	}
	for _, t := range xticks {
		if t < xmin-1e-9 || t > xmax+1e-9 {
			continue
		}
		x := X(t)
		fmt.Fprintf(&b, `<line x1="%.1f" x2="%.1f" y1="%d" y2="%.1f" stroke="%s" stroke-width="1"/>`+"\n", x, x, top, float64(top)+ph, grid)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-size="12" fill="%s" text-anchor="middle">%s</text>`+"\n", x, float64(top)+ph+18, ink2, fx(t))
	}
	fmt.Fprintf(&b, `<line x1="%d" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="1"/>`+"\n", left, float64(left)+pw, float64(top)+ph, float64(top)+ph, ink2)
	fmt.Fprintf(&b, `<text x="%.1f" y="%d" font-size="12" fill="%s" text-anchor="middle">%s</text>`+"\n", float64(left)+pw/2, H-16, ink2, esc(spec.xlabel))
	fmt.Fprintf(&b, `<text transform="translate(20 %.1f) rotate(-90)" font-size="12" fill="%s" text-anchor="middle">%s</text>`+"\n", float64(top)+ph/2, ink2, esc(spec.ylabel))

	for si := len(series) - 1; si >= 0; si-- { // reverse order: the first series ends on top
		s := series[si]
		var d strings.Builder
		for i, p := range s.pts {
			if spec.ylog && p.y <= 0 {
				continue
			}
			cmd := "L"
			if i == 0 || d.Len() == 0 {
				cmd = "M"
			}
			fmt.Fprintf(&d, "%s%.1f %.1f ", cmd, X(p.x), Y(p.y))
		}
		dash := ""
		if s.dashed {
			dash = ` stroke-dasharray="6 4"`
		}
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round"%s/>`+"\n", strings.TrimSpace(d.String()), s.color, dash)
		for _, p := range s.pts {
			if spec.ylog && p.y <= 0 {
				continue
			}
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4" fill="%s" stroke="%s" stroke-width="2"/>`+"\n", X(p.x), Y(p.y), s.color, surf)
		}
	}
	// Legend (right of plot); dashed swatches mark pgvector.
	for i, s := range series {
		y := top + 8 + i*24
		lx := W - right + 20
		dash := ""
		if s.dashed {
			dash = ` stroke-dasharray="6 4"`
		}
		fmt.Fprintf(&b, `<line x1="%d" x2="%d" y1="%d" y2="%d" stroke="%s" stroke-width="2"%s/>`+"\n", lx, lx+24, y, y, s.color, dash)
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="4" fill="%s" stroke="%s" stroke-width="2"/>`+"\n", lx+12, y, s.color, surf)
		fmt.Fprintf(&b, `<text x="%d" y="%d" font-size="12" fill="%s" dominant-baseline="middle">%s</text>`+"\n", lx+32, y, ink, esc(s.name))
	}
	b.WriteString("</svg>\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func niceTicks(lo, hi float64) []float64 {
	span := hi - lo
	step := math.Pow(10, math.Floor(math.Log10(span/5)))
	for _, m := range []float64{1, 2, 5, 10} {
		if span/(step*m) <= 6 {
			step *= m
			break
		}
	}
	var out []float64
	for v := math.Ceil(lo/step) * step; v <= hi+1e-9; v += step {
		out = append(out, math.Round(v/step)*step)
	}
	return out
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}
