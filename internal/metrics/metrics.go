package metrics

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// DefaultHistogramBuckets provides production-tuned latency/size histograms for Arduino Cloud Build Engine.
var (
	QueueWaitBuckets     = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	CompileTimeBuckets   = []float64{0.5, 1, 2, 5, 10, 15, 20, 30, 45, 60, 90, 120}
	EndToEndBuckets      = []float64{0.1, 0.5, 1, 2, 5, 10, 20, 30, 60, 120, 300}
	ArtifactBytesBuckets = []float64{4096, 16384, 65536, 262144, 524288, 1048576, 2097152, 4194304}
)

type labelPair struct {
	k string
	v string
}

func canonicalLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	pairs := make([]labelPair, 0, len(labels))
	for k, v := range labels {
		pairs = append(pairs, labelPair{k: k, v: v})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].k < pairs[j].k })
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(p.k)
		b.WriteString(`="`)
		b.WriteString(escapeLabelValue(p.v))
		b.WriteByte('"')
	}
	return b.String()
}

func escapeLabelValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

type histogramSeries struct {
	counts []uint64 // non-cumulative counts per bucket (len == len(bounds))
	total  uint64
	sum    float64
}

type histogramFamily struct {
	name   string
	help   string
	bounds []float64
	series map[string]*histogramSeries
}

type counterFamily struct {
	name   string
	help   string
	series map[string]float64
}

type gaugeFamily struct {
	name   string
	help   string
	series map[string]float64
}

// Registry is a concurrency-safe Prometheus 0.0.4 metrics registry supporting
// Histograms, Counters, and Gauges with zero external runtime dependencies.
type Registry struct {
	mu         sync.RWMutex
	histograms map[string]*histogramFamily
	counters   map[string]*counterFamily
	gauges     map[string]*gaugeFamily
}

// NewRegistry initializes the default Arduino Cloud Build Engine metric families.
func NewRegistry() *Registry {
	r := &Registry{
		histograms: make(map[string]*histogramFamily),
		counters:   make(map[string]*counterFamily),
		gauges:     make(map[string]*gaugeFamily),
	}
	r.RegisterHistogram("acbe_job_queue_wait_seconds", "Time a build job waited in queue before worker lease claim", QueueWaitBuckets)
	r.RegisterHistogram("acbe_job_compile_duration_seconds", "Worker compilation duration in seconds", CompileTimeBuckets)
	r.RegisterHistogram("acbe_job_end_to_end_seconds", "End-to-end build job latency from submission to terminal state", EndToEndBuckets)
	r.RegisterHistogram("acbe_artifact_download_bytes", "Size in bytes of verified firmware artifacts served to clients", ArtifactBytesBuckets)

	r.RegisterCounter("acbe_jobs_total", "Total number of build jobs transitioned by arch_pool, board, and status")
	r.RegisterCounter("acbe_cache_lookups_total", "Total number of artifact cache lookups by arch_pool and verification result")
	r.RegisterCounter("acbe_lease_recoveries_total", "Total expired worker leases processed by crash recovery sweeper")
	r.RegisterCounter("acbe_outbox_dispatches_total", "Total transactional outbox relay dispatch outcomes by arch_pool and outcome")
	r.RegisterCounter("acbe_stale_queued_reconciled_total", "Total long-unclaimed queued jobs reconciled back into transactional outbox")
	r.RegisterCounter("acbe_artifact_index_preserved_total", "Published immutable variants without replacing a cached artifact")
	r.RegisterCounter("acbe_artifact_recoveries_total", "Total corrupted firmware artifacts healed by publishing to a fresh immutable recovery key")
	r.RegisterCounter("acbe_http_requests_total", "Total HTTP API requests by route and status class")

	r.RegisterHistogram("acbe_compile_gate_wait_seconds", "Wait after preparation for a physical compiler slot", QueueWaitBuckets)
	r.RegisterHistogram("acbe_delivery_slot_wait_seconds", "Time from queue delivery to worker slot dispatch", QueueWaitBuckets)
	r.RegisterHistogram("acbe_build_join_wait_seconds", "Time spent waiting for an identical in-flight build before retrying the cache", QueueWaitBuckets)
	r.RegisterCounter("acbe_compile_paths_total", "Compiler output path and bounded reason categories")
	r.RegisterGauge("acbe_compile_slot_limit", "Current compile admission limit")
	r.RegisterGauge("acbe_runtime_cache_bytes", "Pre-sweep regenerable bytes by kind")
	r.RegisterGauge("acbe_runtime_disk_percent", "Runtime cache disk usage before latest sweep")
	r.RegisterCounter("acbe_runtime_cache_reclaimed_bytes_total", "Runtime cache bytes reclaimed")
	r.RegisterGauge("acbe_pool_ready", "Pools with audited and published environments")
	r.RegisterGauge("acbe_jobs_inflight", "Current in-flight jobs by arch_pool and state")
	return r
}

func (r *Registry) RegisterHistogram(name, help string, buckets []float64) {
	sorted := append([]float64(nil), buckets...)
	sort.Float64s(sorted)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.histograms[name] = &histogramFamily{
		name:   name,
		help:   help,
		bounds: sorted,
		series: make(map[string]*histogramSeries),
	}
}

func (r *Registry) RegisterCounter(name, help string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counters[name] = &counterFamily{
		name:   name,
		help:   help,
		series: make(map[string]float64),
	}
}

func (r *Registry) RegisterGauge(name, help string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gauges[name] = &gaugeFamily{
		name:   name,
		help:   help,
		series: make(map[string]float64),
	}
}

// ObserveHistogram records value v into the named Prometheus histogram family.
func (r *Registry) ObserveHistogram(name string, labels map[string]string, v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	lk := canonicalLabels(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.histograms[name]
	if !ok {
		return
	}
	s, ok := f.series[lk]
	if !ok {
		s = &histogramSeries{counts: make([]uint64, len(f.bounds))}
		f.series[lk] = s
	}
	s.total++
	s.sum += v
	for i, bound := range f.bounds {
		if v <= bound {
			s.counts[i]++
			break
		}
	}
}

// IncCounter increments a counter series by delta (must be >= 0).
func (r *Registry) IncCounter(name string, labels map[string]string, delta float64) {
	if delta < 0 || math.IsNaN(delta) {
		return
	}
	lk := canonicalLabels(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.counters[name]
	if !ok {
		return
	}
	f.series[lk] += delta
}

// SetGauge sets a gauge series to an exact value.
func (r *Registry) SetGauge(name string, labels map[string]string, val float64) {
	lk := canonicalLabels(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.gauges[name]
	if !ok {
		return
	}
	f.series[lk] = val
}

// AddGauge adjusts a gauge series by delta (positive or negative).
func (r *Registry) AddGauge(name string, labels map[string]string, delta float64) {
	lk := canonicalLabels(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.gauges[name]
	if !ok {
		return
	}
	f.series[lk] += delta
}

// Render formats all registered metrics in Prometheus Text Exposition Format 0.0.4.
func (r *Registry) Render() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var b strings.Builder

	// Counters
	cNames := sortedKeys(r.counters)
	for _, name := range cNames {
		f := r.counters[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", f.name, f.help, f.name)
		for _, lk := range sortedKeys(f.series) {
			if lk == "" {
				fmt.Fprintf(&b, "%s %s\n", f.name, formatFloat(f.series[lk]))
			} else {
				fmt.Fprintf(&b, "%s{%s} %s\n", f.name, lk, formatFloat(f.series[lk]))
			}
		}
	}

	// Gauges
	gNames := sortedKeys(r.gauges)
	for _, name := range gNames {
		f := r.gauges[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", f.name, f.help, f.name)
		for _, lk := range sortedKeys(f.series) {
			if lk == "" {
				fmt.Fprintf(&b, "%s %s\n", f.name, formatFloat(f.series[lk]))
			} else {
				fmt.Fprintf(&b, "%s{%s} %s\n", f.name, lk, formatFloat(f.series[lk]))
			}
		}
	}

	// Histograms (cumulative buckets + _sum + _count)
	hNames := sortedKeys(r.histograms)
	for _, name := range hNames {
		f := r.histograms[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s histogram\n", f.name, f.help, f.name)
		for _, lk := range sortedKeys(f.series) {
			s := f.series[lk]
			var cum uint64
			for i, bound := range f.bounds {
				cum += s.counts[i]
				le := formatFloat(bound)
				if lk == "" {
					fmt.Fprintf(&b, "%s_bucket{le=\"%s\"} %d\n", f.name, le, cum)
				} else {
					fmt.Fprintf(&b, "%s_bucket{%s,le=\"%s\"} %d\n", f.name, lk, le, cum)
				}
			}
			if lk == "" {
				fmt.Fprintf(&b, "%s_bucket{le=\"+Inf\"} %d\n", f.name, s.total)
				fmt.Fprintf(&b, "%s_sum %s\n", f.name, formatFloat(s.sum))
				fmt.Fprintf(&b, "%s_count %d\n", f.name, s.total)
			} else {
				fmt.Fprintf(&b, "%s_bucket{%s,le=\"+Inf\"} %d\n", f.name, lk, s.total)
				fmt.Fprintf(&b, "%s_sum{%s} %s\n", f.name, lk, formatFloat(s.sum))
				fmt.Fprintf(&b, "%s_count{%s} %d\n", f.name, lk, s.total)
			}
		}
	}

	return b.String()
}

// Handler returns an HTTP handler serving /metrics in Prometheus 0.0.4 text format.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body := r.Render()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if req.Method == http.MethodGet {
			_, _ = w.Write([]byte(body))
		}
	})
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
