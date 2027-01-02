package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// A full read must never be needed to authorize, stream or serve a build.
type metadataOnlyRepo struct{ *jobs.MemoryRepository }

func (r metadataOnlyRepo) GetJob(context.Context, string) (*jobs.Job, error) {
	return nil, errors.New("unexpected full source read")
}

func (r metadataOnlyRepo) GetJobMetadata(ctx context.Context, id string) (*jobs.Job, error) {
	j, err := r.MemoryRepository.GetJob(ctx, id)
	if err == nil {
		j.SourceFiles = nil
	}
	return j, err
}

func TestControlPlaneEndToEndSSEFirmwareVerificationAndBoM(t *testing.T) {
	ctx := context.Background()
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(64)
	defer broker.Close()

	storageRoot := t.TempDir()
	store, err := storage.NewLocalStore(storageRoot)
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	reg := metrics.NewRegistry()

	srv, err := NewServer(Config{
		Repo:            metadataOnlyRepo{repo},
		Broker:          broker,
		Storage:         store,
		Metrics:         reg,
		SpoolDir:        t.TempDir(),
		SSEPollInterval: 15 * time.Millisecond,
		SSEKeepalive:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Reject unsupported board & unknown JSON field
	respBad, err := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(`{"fqbn":"rp2040:rp2040:pico","code":"void setup(){} void loop(){}"}`))
	if err != nil || respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported board, got status=%v err=%v", respBad.StatusCode, err)
	}
	_ = respBad.Body.Close()

	// 2. Submit valid ESP32-S3 job with Idempotency-Key
	submitBody := `{"fqbn":"esp32:esp32:esp32s3","code":"void setup(){Serial.begin(115200);} void loop(){delay(100);}"}`
	req1, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs", strings.NewReader(submitBody))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Idempotency-Key", "client-submit-001")
	resp1, err := client.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusAccepted {
		t.Fatalf("submit failed: status=%v err=%v", resp1.StatusCode, err)
	}
	var created struct {
		JobID        string            `json:"job_id"`
		Status       jobs.Status       `json:"status"`
		ArchPool     boards.ArchPool   `json:"arch_pool"`
		Deduplicated bool              `json:"deduplicated"`
		URLs         map[string]string `json:"urls"`
	}
	_ = json.NewDecoder(resp1.Body).Decode(&created)
	_ = resp1.Body.Close()
	if created.JobID == "" || created.Status != jobs.StatusQueued || created.ArchPool != boards.PoolESP32Xtensa || created.Deduplicated {
		t.Fatalf("unexpected submit response: %+v", created)
	}

	// Duplicate submission with same Idempotency-Key returns same job_id with deduplicated=true
	reqDup, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs", strings.NewReader(submitBody))
	reqDup.Header.Set("Content-Type", "application/json")
	reqDup.Header.Set("Idempotency-Key", "client-submit-001")
	respDup, err := client.Do(reqDup)
	if err != nil || respDup.StatusCode != http.StatusAccepted {
		t.Fatalf("dup submit failed: %v", err)
	}
	var dupResp struct {
		JobID        string `json:"job_id"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.NewDecoder(respDup.Body).Decode(&dupResp)
	_ = respDup.Body.Close()
	if dupResp.JobID != created.JobID || !dupResp.Deduplicated {
		t.Fatalf("expected deduplicated response, got %+v", dupResp)
	}

	// Firmware download while queued must return 409 Conflict
	respEarly, _ := client.Get(ts.URL + "/v1/jobs/" + created.JobID + "/firmware")
	if respEarly.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for early firmware download, got %d", respEarly.StatusCode)
	}
	_ = respEarly.Body.Close()

	// 3. Start SSE stream client BEFORE worker finishes, so we test real live SSE event streaming!
	type sseEvent struct {
		id    int64
		event string
		data  string
	}
	sseDone := make(chan []sseEvent, 1)
	go func() {
		resp, err := client.Get(ts.URL + "/v1/jobs/" + created.JobID + "/events")
		if err != nil {
			sseDone <- nil
			return
		}
		defer resp.Body.Close()
		var evs []sseEvent
		var cur sseEvent
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "id: ") {
				cur.id, _ = strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64)
			} else if strings.HasPrefix(line, "event: ") {
				cur.event = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				cur.data = strings.TrimPrefix(line, "data: ")
			} else if line == "" && cur.event != "" {
				evs = append(evs, cur)
				cur = sseEvent{}
			}
		}
		sseDone <- evs
	}()

	// 4. Simulated Worker consumes from esp32_xtensa queue, uploads firmware + BoM to A5 Object Store, and completes job!
	fwPayload := bytes.Repeat([]byte("ESP32S3_VERIFIED_BIN_"), 1024)
	fwSHA := shaHex(fwPayload)
	envManifest := &bom.EnvironmentManifest{
		SchemaVersion:       bom.SchemaVersion,
		BaseFQBN:            "esp32:esp32:esp32s3",
		ArchPool:            boards.PoolESP32Xtensa,
		CoreVersion:         "4.0.0",
		ArduinoCLIVersion:   "1.6.0",
		LibraryAuditPolicy:  bom.LibraryAuditPolicy,
		LibraryExcludedDirs: append([]string(nil), bom.DefaultLibraryExcludedDirs...),
		ArduinoCLI:          bom.ToolEntry{Name: "arduino-cli", Path: "bin/arduino-cli", Size: 100, SHA256: strings.Repeat("1", 64), Version: "1.6.0"},
		Compiler:            bom.ToolEntry{Name: "g++", Path: "bin/g++", Size: 200, SHA256: strings.Repeat("2", 64), Version: "14"},
		Linker:              bom.ToolEntry{Name: "ld", Path: "bin/ld", Size: 200, SHA256: strings.Repeat("3", 64), Version: "2.42"},
	}
	envDigest, err := bom.ComputeEnvironmentDigest(envManifest)
	if err != nil {
		t.Fatalf("ComputeEnvironmentDigest: %v", err)
	}
	envManifest.EnvironmentDigest = envDigest
	normIn, _ := boards.ValidateAndNormalize("esp32:esp32:esp32s3", nil, "void setup(){Serial.begin(115200);} void loop(){delay(100);}", nil)
	buildManifest, err := bom.ComputeBuildManifest(envManifest, normIn)
	if err != nil {
		t.Fatalf("ComputeBuildManifest: %v", err)
	}
	bmBytes, _ := json.MarshalIndent(buildManifest, "", "  ")
	bomObjKey, _ := storage.BoMObjectKey(buildManifest.BuildHash)
	if _, err := store.Put(ctx, bomObjKey, bytes.NewReader(bmBytes), storage.PutOptions{ContentType: "application/json"}); err != nil {
		t.Fatalf("Put BoM to storage: %v", err)
	}
	fwKey, _ := storage.FirmwareObjectKey(buildManifest.BuildHash, ".merged.bin")
	if _, err := store.Put(ctx, fwKey, bytes.NewReader(fwPayload), storage.PutOptions{ContentType: "application/octet-stream"}); err != nil {
		t.Fatalf("Put firmware to storage: %v", err)
	}

	workerCtx, workerCancel := context.WithCancel(ctx)
	workerErrCh := make(chan error, 1)
	go func() {
		workerErrCh <- broker.SubscribePool(workerCtx, boards.PoolESP32Xtensa, "sim-worker", func(c context.Context, d queue.Delivery) error {
			claim, err := repo.ClaimJob(c, d.Message().JobID, "worker-s3-1", 30*time.Second)
			if err != nil {
				return err
			}
			_, _ = repo.AppendEvent(c, claim, "log", map[string]any{"line": "Linking ESP32-S3 ELF..."})
			_, err = repo.CompleteJob(c, claim.Job.JobID, "worker-s3-1", claim.LeaseToken, jobs.CompletionResult{
				BuildHash:         buildManifest.BuildHash,
				EnvironmentDigest: envDigest,
				ArtifactKey:       fwKey,
				FirmwareName:      "firmware.merged.bin",
				FirmwareSize:      int64(len(fwPayload)),
				FirmwareSHA256:    fwSHA,
				CompileMS:         24000,
				UpdateCacheIndex:  true,
			})
			_ = d.Ack()
			workerCancel()
			return err
		})
	}()

	var receivedSSE []sseEvent
	select {
	case receivedSSE = <-sseDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SSE stream to complete")
	}
	if len(receivedSSE) < 4 {
		t.Fatalf("expected >=4 SSE events (queued, started, log, succeeded), got %+v", receivedSSE)
	}
	if receivedSSE[0].event != "queued" || receivedSSE[len(receivedSSE)-1].event != "succeeded" {
		t.Fatalf("unexpected SSE event sequence: %+v", receivedSSE)
	}

	// 5. Test SSE Last-Event-ID replay (should return ONLY events after seq of first event)
	replayReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/jobs/"+created.JobID+"/events", nil)
	replayReq.Header.Set("Last-Event-ID", strconv.FormatInt(receivedSSE[0].id, 10))
	replayResp, err := client.Do(replayReq)
	if err != nil || replayResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE replay failed: %v", err)
	}
	var replayedCount int
	sc := bufio.NewScanner(replayResp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: ") {
			replayedCount++
		}
	}
	_ = replayResp.Body.Close()
	if replayedCount != len(receivedSSE)-1 {
		t.Fatalf("expected %d replayed events after Last-Event-ID, got %d", len(receivedSSE)-1, replayedCount)
	}

	// 6. Verified firmware download via GET /v1/jobs/{id}/firmware
	dlResp, err := client.Get(ts.URL + "/v1/jobs/" + created.JobID + "/firmware")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("firmware download failed: status=%v err=%v", dlResp.StatusCode, err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(dlBytes, fwPayload) || dlResp.Header.Get("X-Firmware-SHA256") != fwSHA || dlResp.Header.Get("X-Build-Hash") != buildManifest.BuildHash {
		t.Fatalf("downloaded firmware mismatch or missing headers")
	}

	// 7. Official Control Plane GET /v1/bom/{digest} verified from A5 Object Storage!
	bomResp, err := client.Get(ts.URL + "/v1/bom/" + buildManifest.BuildHash)
	if err != nil || bomResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/bom/{digest} failed: status=%v err=%v", bomResp.StatusCode, err)
	}
	if bomResp.Header.Get("X-BoM-Schema-Version") != "3" {
		t.Fatalf("missing X-BoM-Schema-Version=3")
	}
	_ = bomResp.Body.Close()

	// Tampered BoM manifest stored under valid key MUST be rejected with HTTP 500
	tamperedBM := *buildManifest
	tamperedBM.CoreVersion = "9.9.9-evil"
	tamperedBytes, _ := json.MarshalIndent(&tamperedBM, "", "  ")
	fakeDigest := strings.Repeat("9", 64)
	fakeBoMKey, _ := storage.BoMObjectKey(fakeDigest)
	_, _ = store.Put(ctx, fakeBoMKey, bytes.NewReader(tamperedBytes), storage.PutOptions{ContentType: "application/json"})
	badBoMResp, err := client.Get(ts.URL + "/v1/bom/" + fakeDigest)
	if err != nil || badBoMResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 on tampered BoM manifest, got status=%v err=%v", badBoMResp.StatusCode, err)
	}
	_ = badBoMResp.Body.Close()

	// Cancel endpoint: cancelling succeeded job returns 409; cancelling a fresh queued job succeeds
	cancelDoneResp, _ := client.Post(ts.URL+"/v1/jobs/"+created.JobID+"/cancel", "", nil)
	if cancelDoneResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 cancelling terminal job, got %d", cancelDoneResp.StatusCode)
	}
	_ = cancelDoneResp.Body.Close()

	respQ2, _ := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`))
	var q2 struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(respQ2.Body).Decode(&q2)
	_ = respQ2.Body.Close()
	cancelQ2Resp, _ := client.Post(ts.URL+"/v1/jobs/"+q2.JobID+"/cancel", "", nil)
	if cancelQ2Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 cancelling queued job, got %d", cancelQ2Resp.StatusCode)
	}
	_ = cancelQ2Resp.Body.Close()

	// 8. Corrupt firmware on disk -> GET /v1/jobs/{id}/firmware MUST fail closed with 502 and invalidate cache!
	fwDiskPath := filepath.Join(storageRoot, "objects", filepath.FromSlash(fwKey))
	corrupt := append([]byte(nil), fwPayload...)
	corrupt[10] ^= 0xFF
	if err := os.WriteFile(fwDiskPath, corrupt, 0o644); err != nil {
		t.Fatalf("corrupt firmware file: %v", err)
	}
	corruptResp, err := client.Get(ts.URL + "/v1/jobs/" + created.JobID + "/firmware")
	if err != nil || corruptResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway on corrupted firmware, got status=%v err=%v", corruptResp.StatusCode, err)
	}
	_ = corruptResp.Body.Close()
	if _, err := repo.LookupCache(ctx, buildManifest.BuildHash); err != jobs.ErrNotFound {
		t.Fatalf("expected corrupted cache entry to be invalidated, got err=%v", err)
	}

	// 9. Verify Prometheus Histogram /metrics output
	metResp, err := http.Get(ts.URL + "/metrics")
	if err != nil || metResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics failed: %v", err)
	}
	metBytes, _ := io.ReadAll(metResp.Body)
	_ = metResp.Body.Close()
	metText := string(metBytes)
	for _, want := range []string{
		`# TYPE acbe_artifact_download_bytes histogram`,
		`acbe_artifact_download_bytes_count{arch_pool="esp32_xtensa",board="esp32:esp32:esp32s3"} 1`,
		`acbe_jobs_total{arch_pool="esp32_xtensa",board="esp32:esp32:esp32s3",status="queued"} 1`,
		`acbe_cache_lookups_total{arch_pool="esp32_xtensa",result="invalidated_checksum_mismatch"} 1`,
	} {
		if !strings.Contains(metText, want) {
			t.Fatalf("/metrics missing %q\n%s", want, metText)
		}
	}
}

type headerOnlyWaitRepo struct{ metadataOnlyRepo }

func (r headerOnlyWaitRepo) ListEvents(context.Context, string, int64) ([]jobs.JobEvent, error) {
	return nil, errors.New("unexpected full log read while waiting")
}

func (r headerOnlyWaitRepo) ListEventHeaders(ctx context.Context, id string, after int64) ([]jobs.JobEvent, error) {
	events, err := r.MemoryRepository.ListEvents(ctx, id, after)
	for i := range events {
		events[i].Payload = nil
	}
	return events, err
}

func TestSubmitJobWaitMSFastReturnAndEarlyBailout(t *testing.T) {
	ctx := context.Background()
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(64)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	srv, err := NewServer(Config{
		Repo:     headerOnlyWaitRepo{metadataOnlyRepo{repo}},
		Broker:   broker,
		Storage:  store,
		SpoolDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Simulated worker handles two modes based on sketch code:
	//   - "CACHE_HIT" -> claims & completes immediately with cache_hit=true
	//   - "FRESH"     -> claims & emits 'compiling' immediately (does not finish yet)
	workerCtx, workerCancel := context.WithCancel(ctx)
	defer workerCancel()
	go func() {
		_ = broker.SubscribePool(workerCtx, boards.PoolAVR, "w-wait-test", func(c context.Context, d queue.Delivery) error {
			claim, claimErr := repo.ClaimJob(c, d.Message().JobID, "w-wait-test", 30*time.Second)
			_ = d.Ack()
			if claimErr != nil {
				return nil
			}
			short := strings.Contains(claim.Job.SourceFiles["sketch.ino"], "SHORT")
			if short {
				_, _ = repo.AppendEvent(c, claim, "compiling", nil)
				_, _ = repo.AppendEvent(c, claim, "log", map[string]any{"line": "started"})
				time.Sleep(35 * time.Millisecond)
			}
			if short || strings.Contains(claim.Job.SourceFiles["sketch.ino"], "CACHE_HIT") {
				fwSHA := shaHex([]byte("AVRHEX"))
				_, _ = repo.CompleteJob(c, claim.Job.JobID, "w-wait-test", claim.LeaseToken, jobs.CompletionResult{
					BuildHash:         strings.Repeat("a", 64),
					EnvironmentDigest: strings.Repeat("b", 64),
					CacheHit:          !short,
					LogTail:           "started",
					ArtifactKey:       "artifacts/v3/aa/" + strings.Repeat("a", 64) + "/firmware.hex",
					FirmwareName:      "firmware.hex",
					FirmwareSize:      6,
					FirmwareSHA256:    fwSHA,
					FlashBytes:        924,
					FlashMaxBytes:     32256,
					RAMBytes:          9,
					RAMMaxBytes:       2048,
					CompileMS:         0,
				})
			} else {
				_, _ = repo.AppendEvent(c, claim, "compiling", map[string]any{"worker_id": "w-wait-test"})
			}
			return nil
		})
	}()

	// 1. Cache hit with ?wait_ms=500 returns HTTP 200 directly in 1 RTT with complete metadata.
	t0 := time.Now()
	respHit, err := http.Post(ts.URL+"/v1/jobs?wait_ms=500", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"// CACHE_HIT\nvoid setup(){} void loop(){}"}`))
	if err != nil {
		t.Fatalf("POST cache hit: %v", err)
	}
	defer respHit.Body.Close()
	if respHit.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 for fast-return cache hit, got %d", respHit.StatusCode)
	}
	var hitBody struct {
		JobID        string      `json:"job_id"`
		Status       jobs.Status `json:"status"`
		CacheHit     bool        `json:"cache_hit"`
		FirmwareSize int64       `json:"firmware_size"`
		FlashBytes   int64       `json:"flash_bytes"`
		RAMBytes     int64       `json:"ram_bytes"`
	}
	_ = json.NewDecoder(respHit.Body).Decode(&hitBody)
	if hitBody.Status != jobs.StatusSucceeded || !hitBody.CacheHit || hitBody.FlashBytes != 924 || hitBody.RAMBytes != 9 {
		t.Fatalf("unexpected fast-return body: %+v", hitBody)
	}
	if elapsed := time.Since(t0); elapsed > 400*time.Millisecond {
		t.Fatalf("fast-return cache hit took too long: %v", elapsed)
	}

	// Verify SSE 'succeeded' event also carries flash/ram metrics.
	evs, _ := repo.ListEvents(ctx, hitBody.JobID, 0)
	foundSucceededWithMem := false
	for _, ev := range evs {
		if ev.EventType == "succeeded" && strings.Contains(string(ev.Payload), `"flash_bytes":924`) && strings.Contains(string(ev.Payload), `"ram_bytes":9`) {
			var event jobs.Job
			if err := json.Unmarshal(ev.Payload, &event); err != nil || event.CreatedAt.IsZero() || event.StartedAt == nil || event.FinishedAt == nil {
				t.Fatalf("missing completion times: %s", ev.Payload)
			}
			foundSucceededWithMem = true
		}
	}
	if !foundSucceededWithMem {
		t.Fatalf("expected succeeded SSE event to include flash_bytes & ram_bytes, got %+v", evs)
	}

	// Opt-in waits through compiling/log even on no_cache; ordinary clients still bail out below.
	shortResp, err := http.Post(ts.URL+"/v1/jobs?wait_ms=900&wait_compile=1", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"// SHORT\nvoid setup(){} void loop(){}"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer shortResp.Body.Close()
	var shortJob jobs.Job
	if err := json.NewDecoder(shortResp.Body).Decode(&shortJob); err != nil || shortResp.StatusCode != 200 || shortJob.Status != jobs.StatusSucceeded || shortJob.CacheHit || shortJob.LogTail != "started" || shortJob.FinishedAt == nil || !strings.HasPrefix(shortResp.Header.Get("Server-Timing"), "submit;dur=") {
		t.Fatalf("short build failed: status=%d job=%+v err=%v", shortResp.StatusCode, shortJob, err)
	}
	// A job that never completes still hands off to SSE.
	slow, err := http.Post(ts.URL+"/v1/jobs?wait_ms=50&wait_compile=1", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"// SLOW\nvoid setup(){} void loop(){}"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Body.Close()
	if slow.StatusCode != http.StatusAccepted {
		t.Fatalf("slow job returned %d", slow.StatusCode)
	}

	// 2. Fresh compile emitting 'compiling' bails out of ?wait_ms=800 immediately (<300ms) with HTTP 202!
	t1 := time.Now()
	respMiss, err := http.Post(ts.URL+"/v1/jobs?wait_ms=800", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","code":"// FRESH\nvoid setup(){} void loop(){}"}`))
	if err != nil {
		t.Fatalf("POST fresh compile: %v", err)
	}
	defer respMiss.Body.Close()
	if respMiss.StatusCode != http.StatusAccepted {
		t.Fatalf("expected HTTP 202 for fresh compile bailout, got %d", respMiss.StatusCode)
	}
	if elapsed := time.Since(t1); elapsed > 400*time.Millisecond {
		t.Fatalf("expected early bailout on 'compiling' well before 800ms, took %v", elapsed)
	}

	// 3. no_cache=true skips ?wait_ms=800 completely and returns HTTP 202 immediately!
	t2 := time.Now()
	respNoCache, err := http.Post(ts.URL+"/v1/jobs?wait_ms=800", "application/json",
		strings.NewReader(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"// CACHE_HIT\nvoid setup(){} void loop(){}"}`))
	if err != nil {
		t.Fatalf("POST no_cache: %v", err)
	}
	defer respNoCache.Body.Close()
	if respNoCache.StatusCode != http.StatusAccepted {
		t.Fatalf("expected HTTP 202 when no_cache=true, got %d", respNoCache.StatusCode)
	}
	if elapsed := time.Since(t2); elapsed > 200*time.Millisecond {
		t.Fatalf("expected immediate 202 for no_cache=true, took %v", elapsed)
	}
}

func TestESPLayoutAdmission(t *testing.T) {
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{Repo: jobs.NewMemoryRepository(), Broker: broker, Storage: store, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	list := httptest.NewRecorder()
	srv.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/v1/boards", nil))
	var catalog struct {
		Boards []struct {
			Base    string              `json:"base_fqbn"`
			Default string              `json:"default_core_version"`
			Cores   []boards.CoreOption `json:"core_versions"`
		} `json:"boards"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range catalog.Boards {
		if b.Base == "esp32:esp32:esp32s3" {
			found = b.Default == "4.0.0" && len(b.Cores) == 1 && b.Cores[0].Version == b.Default
		}
	}
	if !found {
		t.Fatal("default ESP32-S3 catalog does not match the installed SDK")
	}
	for _, tc := range []struct {
		size   string
		status int
	}{{"4M", 400}, {"16M", 202}} {
		w := httptest.NewRecorder()
		body := `{"fqbn":"esp32:esp32:esp32s3","code":"void setup(){} void loop(){}","board_options":{"FlashSize":"` + tc.size + `","PartitionScheme":"app3M_fat9M_16MB"}}`
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.size, w.Code, w.Body.String())
		}
		if w.Code == http.StatusAccepted {
			var job jobs.Job
			if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.CoreVersion != "4.0.0" {
				t.Fatalf("default job missing SDK version: %s", w.Body)
			}
		}
	}
}

func TestAVR32U4Admission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		broker := queue.NewMemoryBroker(8)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{Repo: jobs.NewMemoryRepository(), Broker: broker, Storage: store, EnableAVR32U4: enabled, SpoolDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		for _, id := range []string{boards.Leonardo, boards.Micro} {
			for _, client := range []string{"", "download"} {
				list := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/v1/boards", nil)
				req.Header.Set("X-ACBE-AVR32U4", client)
				srv.ServeHTTP(list, req)
				if list.Code != 200 || strings.Contains(list.Body.String(), id) != (enabled && client == "download") {
					t.Fatalf("unexpected visibility: %s enabled=%t client=%q", id, enabled, client)
				}
			}
			w := httptest.NewRecorder()
			body := `{"fqbn":"` + id + `","code":"void setup(){} void loop(){}"}`
			srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
			var j jobs.Job
			if !enabled && w.Code != http.StatusBadRequest || enabled && (w.Code != http.StatusAccepted ||
				json.Unmarshal(w.Body.Bytes(), &j) != nil || j.FullFQBN != id || j.ArchPool != boards.PoolAVR) {
				t.Fatalf("%s: %d %s", id, w.Code, w.Body.String())
			}
		}
	}
}

func TestBoardModelAdmission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		broker := queue.NewMemoryBroker(32)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{Repo: jobs.NewMemoryRepository(), Broker: broker, Storage: store,
			EnableModels: enabled, SpoolDir: t.TempDir(), ESP32CoreVersions: []boards.CoreOption{{Version: "3.3.13"}}})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		for _, client := range []string{"", "download"} {
			list := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/boards", nil)
			req.Header.Set("X-ACBE-Board-Models", client)
			srv.ServeHTTP(list, req)
			for _, id := range boards.SupportedFQBNs() {
				if !boards.IsModelBoard(id) {
					continue
				}
				if list.Code != 200 || strings.Contains(list.Body.String(), id) != (enabled && client == "download") {
					t.Fatalf("visibility %s enabled=%t client=%q", id, enabled, client)
				}
				if client == "" {
					continue
				}
				w := httptest.NewRecorder()
				body := `{"fqbn":"` + id + `","code":"void setup(){} void loop(){}"}`
				srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
				spec, _ := boards.Lookup(id)
				var j jobs.Job
				if !enabled && w.Code != http.StatusBadRequest || enabled && (w.Code != http.StatusAccepted ||
					json.Unmarshal(w.Body.Bytes(), &j) != nil || j.FullFQBN != id || j.ArchPool != spec.ArchPool) {
					t.Fatalf("%s: %d %s", id, w.Code, w.Body.String())
				}
			}
		}
	}
}

func TestExtendedAdmission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		broker := queue.NewMemoryBroker(16)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{Repo: jobs.NewMemoryRepository(), Broker: broker, Storage: store,
			EnableExtended: enabled, SpoolDir: t.TempDir(), ESP32CoreVersions: []boards.CoreOption{{Version: "3.3.13"}}})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		for _, client := range []string{"", "flash-v1"} {
			list := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/boards", nil)
			req.Header.Set("X-ACBE-Extended", client)
			srv.ServeHTTP(list, req)
			count := 0
			for _, id := range boards.SupportedFQBNs() {
				p, ok := boards.ExtendedPlatform(id)
				if !ok {
					continue
				}
				count++
				if list.Code != 200 || strings.Contains(list.Body.String(), id) != (enabled && client != "") {
					t.Fatalf("visibility %s enabled=%t client=%q", id, enabled, client)
				}
				if client == "" {
					continue
				}
				for _, core := range []string{"", "3.3.13"} {
					w := httptest.NewRecorder()
					body := `{"fqbn":"` + id + `","code":"void setup(){} void loop(){}","core_version":"` + core + `"}`
					srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
					var j jobs.Job
					if !enabled || core != "" {
						if w.Code != http.StatusBadRequest {
							t.Fatalf("unexpected admission: %s %s %d", id, core, w.Code)
						}
					} else if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &j) != nil ||
						j.ArchPool != boards.PoolExtended || j.CoreVersion != p.Core || j.FullFQBN != id {
						t.Fatalf("%s: %d %s", id, w.Code, w.Body.String())
					}
				}
			}
			if count != 6 {
				t.Fatalf("got %d extended targets", count)
			}
		}
	}
}

func TestSTM32Admission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		repo := jobs.NewMemoryRepository()
		broker := queue.NewMemoryBroker(8)
		defer broker.Close()
		store, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Config{Repo: repo, Broker: broker, Storage: store, EnableSTM32: enabled,
			ESP32CoreVersions: []boards.CoreOption{{Version: "3.3.13"}}, SpoolDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		list := httptest.NewRecorder()
		srv.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/v1/boards", nil))
		if strings.Contains(list.Body.String(), boards.BluePillF103C8) != enabled {
			t.Fatal("unexpected Blue Pill visibility")
		}
		post := func(extras string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			body := `{"fqbn":"STMicroelectronics:stm32:GenF1","code":"void setup(){} void loop(){}"` + extras + `}`
			srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
			return w
		}
		for _, bad := range []string{`,"core_version":"3.3.13"`, `,"standard_link":true`, `,"board_options":{"pnum":"OTHER"}`, `,"files":{"sketch.ino":"a","BUILD_OPT.h":"x"}`, `,"files":{"sketch.ino":"a","requiredLibraries.cpp":"x"}`} {
			if w := post(bad); w.Code != http.StatusBadRequest {
				t.Fatalf("accepted invalid STM32 configuration %s: %s", bad, w.Body.String())
			}
		}
		w := post("")
		if !enabled {
			if w.Code != http.StatusBadRequest {
				t.Fatal("disabled pool accepted a direct submission")
			}
			continue
		}
		var j jobs.Job
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.ArchPool != boards.PoolSTM32 ||
			j.CoreVersion != boards.STM32Core || j.FullFQBN != "STMicroelectronics:stm32:GenF1:pnum=BLUEPILL_F103C8,upload_method=serialMethod" {
			t.Fatalf("unexpected STM32 submission: %d %s", w.Code, w.Body.String())
		}
		snap, _, err := srv.buildQueueStatusSnapshot(context.Background())
		if err != nil || snap.TotalQueued != 1 || snap.Pools[boards.PoolSTM32].Queued != 1 {
			t.Fatalf("STM32 queue: %+v %v", snap, err)
		}
		w = post(`,"board_options":{"rtlib":"nanofp","opt":"o2std"}`)
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &j) != nil ||
			j.FullFQBN != boards.BluePillF103C8+":pnum=BLUEPILL_F103C8,upload_method=serialMethod,opt=o2std,rtlib=nanofp" {
			t.Fatalf("STM32 options: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestBoardsEndpointExposesSourceLimits(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	srv, err := NewServer(Config{
		Repo:     repo,
		Broker:   broker,
		Storage:  store,
		Metrics:  metrics.NewRegistry(),
		SpoolDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/boards")
	if err != nil {
		t.Fatalf("GET /v1/boards: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var body struct {
		MaxSourceFiles int `json:"max_source_files"`
		MaxSourceBytes int `json:"max_source_bytes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.MaxSourceFiles != boards.MaxSourceFiles || body.MaxSourceBytes != boards.MaxTotalSourceSize {
		t.Fatalf("unexpected source limits: got (%d, %d), want (%d, %d)",
			body.MaxSourceFiles, body.MaxSourceBytes, boards.MaxSourceFiles, boards.MaxTotalSourceSize)
	}
}
