package worker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/api"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

// TestLiveDecoupledAPIAndWorkerPhase2Parity runs the complete Phase-3A stack
// (Control Plane HTTP/SSE/BoM/Metrics API + decoupled AVR & ESP32 Worker Agents +
// real sandboxed Runner with bwrap/cgroup v2/tmpfs + A5 immutable storage)
// on live Linux hardware when ACBE_LIVE_BASE is set.
func TestLiveDecoupledAPIAndWorkerPhase2Parity(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" {
		t.Skip("ACBE_LIVE_BASE not set; skipping live Linux toolchain E2E test")
	}
	tmpBase := os.Getenv("ACBE_LIVE_TMP")
	if tmpBase == "" {
		tmpBase = "/dev/shm/arduino-jobs-e2e"
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(64)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	reg := metrics.NewRegistry()

	runner, err := compiler.NewRunner(compiler.RunnerConfig{
		BaseDir:        baseDir,
		TmpBase:        tmpBase,
		RequireTmpfs:   true,
		EnableFastPath: true,
		CompileJobs:    1,
		Sandbox: sandbox.Config{
			BaseDir:        baseDir,
			EnableBwrap:    true,
			EnableCgroupV2: true,
			UseCCache:      false,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Start two decoupled architecture pool workers: avr and esp32_xtensa
	var stopWorkers []context.CancelFunc
	var workerDones []chan error
	for _, pool := range []boards.ArchPool{boards.PoolAVR, boards.PoolESP32Xtensa} {
		envs, err := CollectPoolEnvironments(bom.CollectorOptions{
			BaseDir:                baseDir,
			RequirePrecompiledCore: true,
		}, pool)
		if err != nil {
			t.Fatalf("CollectPoolEnvironments(%s): %v", pool, err)
		}
		ag, err := NewAgent(Config{
			WorkerID:          "live-" + string(pool) + "-1",
			ArchPool:          pool,
			Slots:             1,
			LeaseDuration:     90 * time.Second,
			HeartbeatInterval: 10 * time.Second,
			Repo:              repo,
			Broker:            broker,
			Storage:           store,
			Compiler:          runner,
			Metrics:           reg,
			Envs:              envs,
		})
		if err != nil {
			t.Fatalf("NewAgent(%s): %v", pool, err)
		}
		wCtx, wCancel := context.WithCancel(ctx)
		stopWorkers = append(stopWorkers, wCancel)
		doneCh := make(chan error, 1)
		workerDones = append(workerDones, doneCh)
		go func() { doneCh <- ag.Run(wCtx) }()
	}
	defer func() {
		for _, c := range stopWorkers {
			c()
		}
		for _, ch := range workerDones {
			<-ch
		}
	}()

	apiSrv, err := api.NewServer(api.Config{
		Repo:            repo,
		Broker:          broker,
		Storage:         store,
		Metrics:         reg,
		SpoolDir:        t.TempDir(),
		SSEPollInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(apiSrv)
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// Exact Phase-2 frozen golden cases (AVR Uno + ESP32 Classic WiFi+HTTP)
	goldenCases := []struct {
		name         string
		fqbn         string
		code         string
		expectedName string
		expectedSize int64
		expectedSHA  string
	}{
		{
			name:         "avr_uno_blink",
			fqbn:         "arduino:avr:uno",
			code:         "void setup(){pinMode(LED_BUILTIN,OUTPUT);Serial.begin(115200);Serial.println(\"phase2-golden-avr\");}\nvoid loop(){digitalWrite(LED_BUILTIN,HIGH);delay(250);digitalWrite(LED_BUILTIN,LOW);delay(250);}\n",
			expectedName: "firmware.hex",
			expectedSize: 5565,
			expectedSHA:  "d1c348b1fd44fd43b216a665372059a3bddea0801993f5efa01b44f530b185b1",
		},
		{
			name:         "esp32_classic_wifi_http",
			fqbn:         "esp32:esp32:esp32",
			code:         "#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"phase2-golden-esp32\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/golden\");h.end();}delay(250);}\n",
			expectedName: "firmware.merged.bin",
			expectedSize: 1120672,
			expectedSHA:  "da1e6f04047132fada02ff13dc4514501d7655d32957e70ff4ecf90401dafcd8",
		},
	}

	submitAndStreamSSE := func(fqbn, code string, noCache bool) (string, []string, map[string]any) {
		body, _ := json.Marshal(map[string]any{
			"fqbn":     fqbn,
			"code":     code,
			"no_cache": noCache,
		})
		resp, err := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(string(body)))
		if err != nil || resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /v1/jobs (%s) failed: status=%v err=%v", fqbn, resp.StatusCode, err)
		}
		var sub struct {
			JobID string `json:"job_id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&sub)
		_ = resp.Body.Close()

		// Stream SSE until terminal event
		sseResp, err := client.Get(ts.URL + "/v1/jobs/" + sub.JobID + "/events")
		if err != nil || sseResp.StatusCode != http.StatusOK {
			t.Fatalf("GET SSE (%s) failed: status=%v err=%v", sub.JobID, sseResp.StatusCode, err)
		}
		var evTypes []string
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				evTypes = append(evTypes, strings.TrimPrefix(line, "event: "))
			}
		}
		_ = sseResp.Body.Close()

		stResp, err := client.Get(ts.URL + "/v1/jobs/" + sub.JobID)
		if err != nil || stResp.StatusCode != http.StatusOK {
			t.Fatalf("GET job (%s) failed: %v", sub.JobID, err)
		}
		var doc map[string]any
		_ = json.NewDecoder(stResp.Body).Decode(&doc)
		_ = stResp.Body.Close()
		return sub.JobID, evTypes, doc
	}

	for _, tc := range goldenCases {
		t.Run(tc.name, func(t *testing.T) {
			// 1. Fresh compile via API -> Worker -> A5 -> SSE
			jobID, evs, doc := submitAndStreamSSE(tc.fqbn, tc.code, false)
			if doc["status"] != "succeeded" || doc["cache_hit"] != false {
				t.Fatalf("fresh job failed or unexpected cache_hit: evs=%v doc=%+v", evs, doc)
			}
			if len(evs) < 3 || evs[0] != "queued" || evs[len(evs)-1] != "succeeded" {
				t.Fatalf("unexpected SSE sequence: %v", evs)
			}

			// Download verified firmware and strictly assert Phase-2 golden parity!
			dlResp, err := client.Get(ts.URL + "/v1/jobs/" + jobID + "/firmware")
			if err != nil || dlResp.StatusCode != http.StatusOK {
				t.Fatalf("firmware download failed: status=%v err=%v", dlResp.StatusCode, err)
			}
			fwBytes, _ := io.ReadAll(dlResp.Body)
			_ = dlResp.Body.Close()
			sum := sha256.Sum256(fwBytes)
			gotSHA := hex.EncodeToString(sum[:])
			if int64(len(fwBytes)) != tc.expectedSize || gotSHA != tc.expectedSHA {
				t.Fatalf("PHASE-2 GOLDEN MISMATCH [%s]: size=%d(want %d) sha=%s(want %s)",
					tc.name, len(fwBytes), tc.expectedSize, gotSHA, tc.expectedSHA)
			}

			// Verify official Control Plane GET /v1/bom/{build_hash}
			bh, _ := doc["build_hash"].(string)
			bomResp, err := http.Get(ts.URL + "/v1/bom/" + bh)
			if err != nil || bomResp.StatusCode != http.StatusOK || bomResp.Header.Get("X-BoM-Schema-Version") != "3" {
				t.Fatalf("GET /v1/bom/%s failed: status=%v err=%v", bh, bomResp.StatusCode, err)
			}
			_ = bomResp.Body.Close()

			// 2. Second identical submit -> verified cache hit (0ms compile, still identical golden SHA)
			jobHitID, _, docHit := submitAndStreamSSE(tc.fqbn, tc.code, false)
			if docHit["status"] != "succeeded" || docHit["cache_hit"] != true || docHit["firmware_sha256"] != tc.expectedSHA {
				t.Fatalf("expected verified cache hit for %s: job=%s doc=%+v", tc.name, jobHitID, docHit)
			}

			t.Logf("LIVE E2E PASS [%s]: fresh=%vms sha256=%s == PHASE2_GOLDEN | sse_events=%d | cache_hit=verified",
				tc.name, doc["compile_ms"], gotSHA[:16], len(evs))
		})
	}

	// 3. Verify no_cache=true bypass compiles AVR fresh and still matches Phase-2 golden SHA
	_, _, docNoCache := submitAndStreamSSE(goldenCases[0].fqbn, goldenCases[0].code, true)
	if docNoCache["status"] != "succeeded" || docNoCache["cache_hit"] != false || docNoCache["firmware_sha256"] != goldenCases[0].expectedSHA {
		t.Fatalf("no_cache bypass failed: %+v", docNoCache)
	}

	// 4. Verify Prometheus Histograms exposed on /metrics
	metResp, err := http.Get(ts.URL + "/metrics")
	if err != nil || metResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics failed: %v", err)
	}
	metBytes, _ := io.ReadAll(metResp.Body)
	_ = metResp.Body.Close()
	metText := string(metBytes)
	for _, want := range []string{
		`acbe_job_compile_duration_seconds_bucket{`,
		`acbe_job_queue_wait_seconds_bucket{`,
		`acbe_job_end_to_end_seconds_bucket{`,
		`acbe_artifact_download_bytes_bucket{`,
		`acbe_cache_lookups_total{arch_pool="avr",result="hit"} 1`,
		`acbe_cache_lookups_total{arch_pool="avr",result="bypass_no_cache"} 1`,
	} {
		if !strings.Contains(metText, want) {
			t.Fatalf("/metrics missing %q\n%s", want, metText)
		}
	}
}
