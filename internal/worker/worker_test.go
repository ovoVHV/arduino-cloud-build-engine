package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/api"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type fakeCompiler struct {
	calls atomic.Int32
	fn    func(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error)
}

func (f *fakeCompiler) Compile(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, in)
	}
	payload := []byte(fmt.Sprintf("FW[%s]:%s", in.Input.FullFQBN, in.Input.Files["sketch.ino"]))
	sum := sha256.Sum256(payload)
	if in.OnLogLine != nil {
		in.OnLogLine("Compiling sketch...")
		in.OnLogLine("Linking firmware...")
	}
	return &compiler.CompileOutput{
		JobID:         in.JobID,
		FQBN:          in.Input.FullFQBN,
		FirmwareName:  "firmware" + in.Input.Spec.Ext,
		FirmwareExt:   in.Input.Spec.Ext,
		FirmwareBytes: payload,
		FirmwareSize:  int64(len(payload)),
		SHA256:        hex.EncodeToString(sum[:]),
		CompileTime:   150 * time.Millisecond,
		Usage: compiler.MemoryUsage{
			FlashBytes:    1970,
			FlashMaxBytes: 32256,
			RAMBytes:      206,
			RAMMaxBytes:   2048,
		},
		Logs: "Compiling sketch...\nLinking firmware...\n",
	}, nil
}

func buildMockAVRBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	write := func(rel, body string) {
		full := filepath.Join(base, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte(body), 0o644)
	}
	write("bin/arduino-cli", "cli-1.6.0")
	plat := "data/packages/arduino/hardware/avr/1.8.8"
	write(plat+"/boards.txt", "uno.name=Arduino Uno\n")
	write(plat+"/platform.txt", "name=AVR\n")
	write(plat+"/cores/arduino/Arduino.h", "#pragma once\n")
	write(plat+"/variants/standard/pins_arduino.h", "#define LED_BUILTIN 13\n")
	write(plat+"/variants/eightanaloginputs/pins_arduino.h", "#define LED_BUILTIN 13\n")
	write(plat+"/variants/mega/pins_arduino.h", "#define LED_BUILTIN 13\n")
	write(plat+"/libraries/Wire/library.properties", "name=Wire\nversion=1.0\n")
	write(plat+"/libraries/Wire/src/Wire.h", "#pragma once\n")
	write("data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-g++", "g++")
	write("data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-ld", "ld")
	write("data/packages/arduino/tools/avr-gcc/7.3.0/bin/avr-objcopy", "objcopy")
	write("precompiled-cores/cores/arduino_avr_uno_abc/core.a", "core-a")
	write("precompiled-cores/cores/arduino_avr_nano_abc/core.a", "core-a-nano")
	write("precompiled-cores/cores/arduino_avr_mega_abc/core.a", "core-a-mega")
	return base
}

func waitJobTerminal(t *testing.T, baseURL, jobID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/v1/jobs/" + jobID)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		_ = resp.Body.Close()
		st, _ := doc["status"].(string)
		if st == "succeeded" || st == "failed" || st == "cancelled" {
			return doc
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for job %s to reach terminal state", jobID)
	return nil
}

func TestWorkerAndAPIEndToEndCacheBypassAndVerifiedEvictionRebuild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(64)
	defer broker.Close()
	storageRoot := t.TempDir()
	store, err := storage.NewLocalStore(storageRoot)
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	reg := metrics.NewRegistry()

	base := buildMockAVRBase(t)
	envs, err := CollectPoolEnvironments(bom.CollectorOptions{
		BaseDir:                base,
		RequirePrecompiledCore: true,
		SkipVersionExec:        true,
	}, boards.PoolAVR)
	if err != nil {
		t.Fatalf("CollectPoolEnvironments: %v", err)
	}

	fc := &fakeCompiler{}
	agent, err := NewAgent(Config{
		WorkerID:          "worker-avr-1",
		ArchPool:          boards.PoolAVR,
		Slots:             2,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 200 * time.Millisecond,
		Repo:              repo,
		Broker:            broker,
		Storage:           store,
		Compiler:          fc,
		Metrics:           reg,
		Envs:              envs,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	agentDone := make(chan error, 1)
	go func() { agentDone <- agent.Run(ctx) }()

	apiSrv, err := api.NewServer(api.Config{
		Repo:            repo,
		Broker:          broker,
		Storage:         store,
		Metrics:         reg,
		SpoolDir:        t.TempDir(),
		SSEPollInterval: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(apiSrv)
	defer ts.Close()

	submit := func(body string) string {
		resp, err := http.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(body))
		if err != nil || resp.StatusCode != http.StatusAccepted {
			t.Fatalf("submit failed: status=%v err=%v", resp.StatusCode, err)
		}
		var out struct {
			JobID string `json:"job_id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		return out.JobID
	}

	sketchReq := `{"fqbn":"arduino:avr:uno","code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`

	// 1. First submit: fresh compile -> populates verified cache & BoM v3 in A5 storage
	job1 := submit(sketchReq)
	doc1 := waitJobTerminal(t, ts.URL, job1)
	if doc1["status"] != "succeeded" || doc1["cache_hit"] != false {
		t.Fatalf("job1 unexpected result: %+v", doc1)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected 1 compile call, got %d", fc.calls.Load())
	}

	// Verify GET /v1/jobs/{id}/firmware & GET /v1/bom/{build_hash} & GET /v1/bom/{environment_digest}
	fwResp, _ := http.Get(ts.URL + "/v1/jobs/" + job1 + "/firmware")
	fwBytes, _ := io.ReadAll(fwResp.Body)
	_ = fwResp.Body.Close()
	if fwResp.StatusCode != http.StatusOK || len(fwBytes) == 0 {
		t.Fatalf("firmware download failed: status=%d len=%d", fwResp.StatusCode, len(fwBytes))
	}
	for _, digestField := range []string{"build_hash", "environment_digest"} {
		d, _ := doc1[digestField].(string)
		bResp, err := http.Get(ts.URL + "/v1/bom/" + d)
		if err != nil || bResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/bom/%s (%s) failed: status=%v err=%v", d, digestField, bResp.StatusCode, err)
		}
		_ = bResp.Body.Close()
	}

	// 2. Second submit of identical sketch: verified cache hit -> ZERO extra compile!
	job2 := submit(sketchReq)
	doc2 := waitJobTerminal(t, ts.URL, job2)
	if doc2["status"] != "succeeded" || doc2["cache_hit"] != true {
		t.Fatalf("expected verified cache hit for job2, got %+v", doc2)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected compile calls to remain 1 on cache hit, got %d", fc.calls.Load())
	}

	// 3. Third submit with no_cache=true: bypasses cache -> compiles fresh!
	job3 := submit(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc3 := waitJobTerminal(t, ts.URL, job3)
	if doc3["status"] != "succeeded" || doc3["cache_hit"] != false {
		t.Fatalf("expected no_cache fresh compile for job3, got %+v", doc3)
	}
	if fc.calls.Load() != 2 {
		t.Fatalf("expected 2 compile calls after no_cache, got %d", fc.calls.Load())
	}

	// 4. Evict artifact object from storage (simulating object lifecycle expiration) ->
	//    Worker detects missing object, invalidates/misses cache, recompiles & repopulates cleanly!
	artKey, _ := doc1["artifact_key"].(string)
	_ = os.Remove(filepath.Join(storageRoot, "objects", filepath.FromSlash(artKey)))
	_ = os.Remove(filepath.Join(storageRoot, "meta", filepath.FromSlash(artKey)+".meta.json"))
	job4 := submit(sketchReq)
	doc4 := waitJobTerminal(t, ts.URL, job4)
	if doc4["status"] != "succeeded" || doc4["cache_hit"] != false || fc.calls.Load() != 3 {
		t.Fatalf("expected automatic rebuild after evicted artifact, doc4=%+v calls=%d", doc4, fc.calls.Load())
	}

	// 5. Corrupt artifact object on disk -> Worker detects checksum_mismatch, invalidates cache index,
	//    NEVER serves corrupt firmware!
	corruptData := bytes.Repeat([]byte("CORRUPTED"), 4)
	_ = os.WriteFile(filepath.Join(storageRoot, "objects", filepath.FromSlash(artKey)), corruptData, 0o644)
	job5 := submit(sketchReq)
	doc5 := waitJobTerminal(t, ts.URL, job5)
	if doc5["cache_hit"] != false {
		t.Fatalf("CRITICAL: worker served corrupted cache entry! doc5=%+v", doc5)
	}
	bh, _ := doc1["build_hash"].(string)
	if _, err := repo.LookupCache(ctx, bh); err != jobs.ErrNotFound {
		t.Fatalf("expected corrupted cache entry to be invalidated, got err=%v", err)
	}

	cancel()
	<-agentDone
}

func TestWorkerCrashRecoveryAndStaleLeaseFencingCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, _ := storage.NewLocalStore(t.TempDir())
	reg := metrics.NewRegistry()

	base := buildMockAVRBase(t)
	envs, err := CollectPoolEnvironments(bom.CollectorOptions{
		BaseDir:                base,
		RequirePrecompiledCore: true,
		SkipVersionExec:        true,
	}, boards.PoolAVR)
	if err != nil {
		t.Fatalf("CollectPoolEnvironments: %v", err)
	}

	// Create 1 AVR job
	job, _, err := repo.CreateJob(ctx, &jobs.Job{
		JobID:       jobs.NewJobID(),
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		MaxAttempts: 3,
	})
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	_ = broker.PublishJob(ctx, queue.JobMessage{JobID: job.JobID, ArchPool: boards.PoolAVR})

	// Worker 1 hangs inside Compile until its jobCtx is cancelled by lease-loss fencing watchdog!
	w1Started := make(chan struct{})
	w1Cancelled := make(chan struct{})
	hangCompiler := &fakeCompiler{
		fn: func(c context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
			close(w1Started)
			<-c.Done()
			close(w1Cancelled)
			return nil, c.Err()
		},
	}
	w1, err := NewAgent(Config{
		WorkerID:          "worker-crashed-1",
		ArchPool:          boards.PoolAVR,
		Slots:             1,
		LeaseDuration:     80 * time.Millisecond,
		HeartbeatInterval: 30 * time.Millisecond, // checks lease frequently
		Repo:              repo,
		Broker:            broker,
		Storage:           store,
		Compiler:          hangCompiler,
		Metrics:           reg,
		Envs:              envs,
	})
	if err != nil {
		t.Fatalf("NewAgent w1: %v", err)
	}

	// Manually deliver to w1 on a goroutine, simulating w1 losing its lease while hung
	w1Ctx, w1Cancel := context.WithCancel(ctx)
	defer w1Cancel()
	w1Done := make(chan error, 1)
	go func() { w1Done <- w1.Run(w1Ctx) }()

	select {
	case <-w1Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker-1 to start compiling")
	}

	// Force lease expiration in the future via sweeper -> triggers automatic requeue!
	sweeper := jobs.NewRecoverySweeper(repo, broker, reg, time.Second)
	// Advance sweeper time past w1's lease expiry to simulate partition/stall
	future := time.Now().UTC().Add(1 * time.Hour)
	actions, err := repo.RecoverExpiredLeases(ctx, future, 10)
	if err != nil || len(actions) != 1 || actions[0].Outcome != "requeued" {
		t.Fatalf("expected requeued action, got %+v err=%v", actions, err)
	}

	// Worker 1's heartbeat watchdog MUST notice ErrLeaseMismatch and cancel its hung compile!
	select {
	case <-w1Cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("worker-1 fencing watchdog did not cancel hung compile after lease loss")
	}
	w1Cancel()
	<-w1Done
	_ = sweeper

	// Now re-publish recovered job and start healthy Worker 2 -> completes attempt 2 cleanly!
	_ = broker.PublishJob(ctx, queue.JobMessage{JobID: job.JobID, ArchPool: boards.PoolAVR, Attempt: 1})
	w2, err := NewAgent(Config{
		WorkerID:          "worker-healthy-2",
		ArchPool:          boards.PoolAVR,
		Slots:             1,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 100 * time.Millisecond,
		Repo:              repo,
		Broker:            broker,
		Storage:           store,
		Compiler:          &fakeCompiler{},
		Metrics:           reg,
		Envs:              envs,
	})
	if err != nil {
		t.Fatalf("NewAgent w2: %v", err)
	}
	w2Ctx, w2Cancel := context.WithCancel(ctx)
	defer w2Cancel()
	w2Done := make(chan error, 1)
	go func() { w2Done <- w2.Run(w2Ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	var finalJob *jobs.Job
	for time.Now().Before(deadline) {
		j, _ := repo.GetJob(ctx, job.JobID)
		if j != nil && j.Status == jobs.StatusSucceeded {
			finalJob = j
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	w2Cancel()
	<-w2Done

	if finalJob == nil {
		t.Fatal("worker-2 did not complete recovered job")
	}
	if finalJob.Attempt != 2 || finalJob.WorkerID != "worker-healthy-2" || finalJob.FirmwareSHA256 == "" {
		t.Fatalf("unexpected recovered job state: %+v", finalJob)
	}
}
