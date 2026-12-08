package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPrometheusHistogramCumulativeBucketsAndConcurrency(t *testing.T) {
	reg := NewRegistry()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reg.ObserveHistogram("acbe_job_compile_duration_seconds", map[string]string{
				"arch_pool": "esp32_xtensa",
				"board":     "esp32:esp32:esp32",
			}, 12.5)
			reg.ObserveHistogram("acbe_job_compile_duration_seconds", map[string]string{
				"arch_pool": "esp32_xtensa",
				"board":     "esp32:esp32:esp32",
			}, 27.5)
			reg.IncCounter("acbe_jobs_total", map[string]string{
				"arch_pool": "esp32_xtensa",
				"board":     "esp32:esp32:esp32",
				"status":    "succeeded",
			}, 1)
		}()
	}
	wg.Wait()

	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("unexpected content-type: %s", rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()

	for _, want := range []string{
		`# TYPE acbe_job_compile_duration_seconds histogram`,
		`acbe_job_compile_duration_seconds_bucket{arch_pool="esp32_xtensa",board="esp32:esp32:esp32",le="10"} 0`,
		`acbe_job_compile_duration_seconds_bucket{arch_pool="esp32_xtensa",board="esp32:esp32:esp32",le="15"} 16`,
		`acbe_job_compile_duration_seconds_bucket{arch_pool="esp32_xtensa",board="esp32:esp32:esp32",le="30"} 32`,
		`acbe_job_compile_duration_seconds_bucket{arch_pool="esp32_xtensa",board="esp32:esp32:esp32",le="+Inf"} 32`,
		`acbe_job_compile_duration_seconds_sum{arch_pool="esp32_xtensa",board="esp32:esp32:esp32"} 640`,
		`acbe_job_compile_duration_seconds_count{arch_pool="esp32_xtensa",board="esp32:esp32:esp32"} 32`,
		`acbe_jobs_total{arch_pool="esp32_xtensa",board="esp32:esp32:esp32",status="succeeded"} 16`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q\nfull output:\n%s", want, body)
		}
	}
}

func TestReliabilityCountersRegisteredAndExported(t *testing.T) {
	reg := NewRegistry()
	reg.IncCounter("acbe_outbox_dispatches_total", map[string]string{"arch_pool": "avr", "outcome": "ok"}, 3)
	reg.IncCounter("acbe_stale_queued_reconciled_total", nil, 2)
	reg.IncCounter("acbe_artifact_recoveries_total", map[string]string{"arch_pool": "esp32_xtensa"}, 1)

	body := reg.Render()
	for _, want := range []string{
		`acbe_outbox_dispatches_total{arch_pool="avr",outcome="ok"} 3`,
		`acbe_stale_queued_reconciled_total 2`,
		`acbe_artifact_recoveries_total{arch_pool="esp32_xtensa"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected reliability counter %q in /metrics output:\n%s", want, body)
		}
	}
}
