package bench

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Machine describes where a run happened.
type Machine struct {
	CPU      string `json:"cpu"`
	Cores    int    `json:"cores"`
	RAMBytes uint64 `json:"ram_bytes"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

// Report is the full content of one results JSON file.
type Report struct {
	Date      string          `json:"date"`
	Revision  string          `json:"commit"`
	Dirty     bool            `json:"dirty"` // uncommitted changes when run
	GoVersion string          `json:"go_version"`
	Machine   Machine         `json:"machine"`
	Dataset   json.RawMessage `json:"dataset_meta,omitempty"`
	Result
}

// NewReport attaches date, revision, Go version and machine details to res.
func NewReport(res *Result, w *Workload) *Report {
	rev, dirty := repoState()
	return &Report{
		Date:      time.Now().Format(time.RFC3339),
		Revision:  rev,
		Dirty:     dirty,
		GoVersion: runtime.Version(),
		Machine: Machine{
			CPU: cpuModel(), Cores: runtime.NumCPU(), RAMBytes: totalMemory(),
			OS: runtime.GOOS, Arch: runtime.GOARCH,
		},
		Dataset: w.Meta,
		Result:  *res,
	}
}

// Write saves the report as a JSON file in dir and appends one summary row
// for the whole run ("all") plus one per bucket to dir/summary.csv.
// It returns the JSON path.
func (r *Report) Write(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	short := r.Revision
	if len(short) > 8 {
		short = short[:8]
	}
	name := fmt.Sprintf("%s_%s_%s_%s.json",
		time.Now().Format("20060102-150405"), r.Workload, r.Index, short)
	path := filepath.Join(dir, name)

	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, r.appendSummary(filepath.Join(dir, "summary.csv"), name)
}

var summaryHeader = []string{
	"date", "commit", "dirty", "workload", "index", "index_params", "k",
	"concurrency", "bucket", "queries", "recall", "full_result_rate",
	"invalid_results", "errors", "p50_ms", "p95_ms", "p99_ms", "qps",
	"build_s", "rss_after_build_mb", "json_file",
}

func (r *Report) appendSummary(path, jsonFile string) error {
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	var rows [][]string
	if os.IsNotExist(statErr) {
		rows = append(rows, summaryHeader)
	}
	params, _ := json.Marshal(r.IndexParams)
	ff := func(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }
	row := func(bucket string, m Metrics) []string {
		qps := "" // QPS is measured for the whole run only, not per bucket
		if m.QPS > 0 {
			qps = ff(m.QPS)
		}
		return []string{
			r.Date, r.Revision, strconv.FormatBool(r.Dirty), r.Workload, r.Index,
			string(params), strconv.Itoa(r.K), strconv.Itoa(r.Concurrency), bucket,
			strconv.Itoa(m.Queries), ff(m.Recall), ff(m.FullResultRate),
			strconv.Itoa(m.InvalidResults), strconv.Itoa(m.Errors),
			ff(m.P50Ms), ff(m.P95Ms), ff(m.P99Ms), qps,
			ff(r.BuildSeconds), ff(float64(r.RSSAfter) / (1 << 20)), jsonFile,
		}
	}
	rows = append(rows, row("all", r.Overall))
	buckets := make([]string, 0, len(r.ByBucket))
	for b := range r.ByBucket {
		buckets = append(buckets, b)
	}
	sort.Strings(buckets)
	for _, b := range buckets {
		rows = append(rows, row(b, r.ByBucket[b]))
	}
	return w.WriteAll(rows) // WriteAll flushes and returns any error
}

// repoState returns the current revision hash and whether the working tree
// has uncommitted changes. The revision is "none" outside a repository or
// before the first commit.
func repoState() (rev string, dirty bool) {
	out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "none", true
	}
	rev = strings.TrimSpace(string(out))
	status, err := exec.Command("git", "status", "--porcelain").Output()
	return rev, err != nil || len(status) > 0
}

// cpuModel reads the CPU name from /proc/cpuinfo (Linux only).
func cpuModel() string {
	if v := procField("/proc/cpuinfo", "model name"); v != "" {
		return v
	}
	return "unknown"
}

// totalMemory returns physical RAM in bytes (Linux only, else 0).
func totalMemory() uint64 { return procKB("/proc/meminfo", "MemTotal") }

// residentMemory returns this process's resident set size in bytes (Linux
// only, else 0).
func residentMemory() uint64 { return procKB("/proc/self/status", "VmRSS") }

func procKB(path, key string) uint64 {
	fields := strings.Fields(procField(path, key)) // e.g. "123456 kB"
	if len(fields) == 0 {
		return 0
	}
	kb, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	return kb * 1024
}

// procField returns the value after "key:" on the first matching line.
func procField(path, key string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		name, value, ok := strings.Cut(s.Text(), ":")
		if ok && strings.TrimSpace(name) == key {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
