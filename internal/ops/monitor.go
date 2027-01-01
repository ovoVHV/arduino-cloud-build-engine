// Package ops exposes bounded, process-local diagnostics. No build contents,
// full compiler logs, user identifiers or free-form error strings are retained.
package ops

import (
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/cache"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

type Trace struct {
	Stages *buildtrace.Stages
	ID, Board, Core, Class, Reason, PCH, Status, Options, At string
	Queue, Prepare, Gate, Compile, Publish                   int64
	Libraries                                                []string
}
type Capacity struct {
	Limit, Max, FreeMiB int
	CPU, Memory         float64
	Reason              string
}
type Monitor struct {
	current    Capacity
	mu         sync.Mutex
	recent     [512]Trace
	n          int
	last       cache.Report
	sweep      time.Time
	totalFreed int64
	ready      map[string]bool
	repo interface {
		Overview(context.Context) (jobs.Snapshot, error)
	}
	analytics *analytics.Store
	dbMu      sync.Mutex
	db     jobs.Snapshot
	survey *surveyReport
	until  time.Time
}

func New(repo *jobs.PostgresRepository) *Monitor {
	return &Monitor{repo: repo, ready: map[string]bool{}}
}
func (m *Monitor) SetAnalytics(s *analytics.Store) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.analytics = s
	m.mu.Unlock()
}
func (m *Monitor) Analytics() *analytics.Store {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analytics
}
func (m *Monitor) LiveTelemetrySnapshot() (Capacity, int64, int64) {
	if m == nil {
		return Capacity{}, 0, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current, m.last.Bytes, m.totalFreed
}
func (m *Monitor) Capacity(c Capacity) { m.mu.Lock(); defer m.mu.Unlock(); m.current = c }
func (m *Monitor) Ready(name string)   { m.mu.Lock(); defer m.mu.Unlock(); m.ready[name] = true }
func (m *Monitor) Cache(report cache.Report) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = report
	m.sweep = time.Now()
	m.totalFreed += report.Reclaimed
}
func (m *Monitor) Record(t Trace) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.At = time.Now().UTC().Add(8 * time.Hour).Format("15:04:05")
	if len(t.ID) > 12 {
		t.ID = t.ID[:12]
	}
	m.recent[m.n%len(m.recent)] = t
	m.n++
}

func Options(values map[string]string) string {
	var fields []string
	for _, k := range []string{"cpu", "CPUFreq", "PSRAM", "FlashSize", "DebugLevel", "PartitionScheme", "CDCOnBoot", "USBMode", "FlashMode"} {
		if v := values[k]; v != "" && len(v) <= 32 {
			fields = append(fields, k+"="+v)
		}
	}
	if len(fields) == 0 {
		return "—"
	}
	return strings.Join(fields, " ")
}

type rank struct {
	Name  string
	Count int
	MS    int64
}
type ranks map[string]*rank

func (r ranks) add(k string, ms int64) {
	if k == "" {
		return
	}
	if r[k] == nil {
		r[k] = &rank{Name: k}
	}
	r[k].Count++
	r[k].MS += ms
}
func (r ranks) list(slow bool) []rank {
	var out []rank
	for _, v := range r {
		x := *v
		x.MS /= int64(x.Count)
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool {
		if slow && out[i].MS != out[j].MS {
			return out[i].MS > out[j].MS
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out[:min(10, len(out))]
}

type view struct {
	AdminData
	Survey   *surveyReport
	Capacity Capacity
	jobs.Snapshot
	Now, LastSweep                        string
	N, Ready                              int
	Cache                                 cache.Report
	Freed                                 int64
	Recent                                []Trace
	Reasons, Headers, Params, Errors, PCH []rank
}

func (m *Monitor) snapshot(ctx context.Context) (view, error) {
	m.dbMu.Lock()
	if time.Now().After(m.until) {
		s, err := m.repo.Overview(ctx)
		if err != nil {
			m.dbMu.Unlock()
			return view{}, err
		}
		m.db = s
		// A missing survey table during a rolling upgrade must not break health data.
		if reader, ok := m.repo.(surveyReader); ok {
			query, stop := context.WithTimeout(ctx, 450*time.Millisecond)
			rows, err := reader.RecentSurvey(query)
			stop()
			if err == nil {
				m.survey = summarizeSurvey(rows)
			} else {
				m.survey = nil
			}
		}
		m.until = time.Now().Add(10 * time.Second)
	}
	v := view{Survey: m.survey, Snapshot: m.db, Now: time.Now().UTC().Add(8 * time.Hour).Format("01-02 15:04:05")}
	m.dbMu.Unlock()
	m.mu.Lock()
	v.Ready = len(m.ready)
	v.Capacity = m.current
	v.Cache = m.last
	v.Freed = m.totalFreed
	if !m.sweep.IsZero() {
		v.LastSweep = m.sweep.UTC().Add(8 * time.Hour).Format("15:04:05")
	}
	v.N = min(len(m.recent), m.n)
	traces := make([]Trace, v.N)
	for i := range traces {
		traces[i] = m.recent[(m.n-1-i)%len(m.recent)]
	}
	m.mu.Unlock()
	reasons, libs, params, errors, pch := ranks{}, ranks{}, ranks{}, ranks{}, ranks{}
	for _, t := range traces {
		if t.Status != "ok" && t.Status != "cache" {
			errors.add(t.Status, t.Compile)
			continue
		}
		reasons.add(t.Reason, t.Compile)
		pch.add(t.PCH, t.Compile)
		if t.Compile > 0 && t.Options != "—" {
			params.add(t.Options, t.Compile)
		}
		for _, name := range t.Libraries {
			libs.add(name, t.Compile)
		}
	}
	v.Recent = traces[:min(32, len(traces))]
	v.Reasons = reasons.list(false)
	v.Headers = libs.list(false)
	v.Params = params.list(true)
	v.Errors = errors.list(false)
	v.PCH = pch.list(false)
	return v, nil
}

//go:embed index.html
var page string
var dashboard = template.Must(template.New("ops").Funcs(template.FuncMap{
	"status": func(s string) string { return statusNames[s] },
	"local":  func(t time.Time) string { return t.UTC().Add(8 * time.Hour).Format("01-02 15:04:05") },
	"mb":     func(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) },
	"pct": func(n, d int) string {
		if d == 0 {
			return "—"
		}
		return fmt.Sprintf("%.1f%%", float64(n)*100/float64(d))
	},
}).Parse(page + portalPages))

func localRequest(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.Host)
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	return net.ParseIP(peer).IsLoopback() && (host == "localhost" || net.ParseIP(host).IsLoopback()) &&
		r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("Forwarded") == ""
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" || r.Method != "GET" || !localRequest(r) || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	v, err := m.snapshot(ctx)
	if err != nil {
		http.Error(w, "overview unavailable", 503)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboard.Execute(w, v)
}
