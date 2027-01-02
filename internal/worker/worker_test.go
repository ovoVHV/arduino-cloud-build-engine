package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	allowSplit atomic.Bool
	variant    atomic.Int32
	calls      atomic.Int32
	fn         func(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error)
}

func (f *fakeCompiler) AllowsSplitLink(string) bool { return f.allowSplit.Load() }

func (f *fakeCompiler) Compile(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
	f.calls.Add(1)
	if f.fn != nil {
		out, err := f.fn(ctx, in)
		if out != nil && f.allowSplit.Load() && !in.StandardLink {
			out.SplitLink = true
		}
		return out, err
	}
	payload := []byte(fmt.Sprintf("FW[%s]:%s", in.Input.FullFQBN, in.Input.Files["sketch.ino"]))
	if x := f.variant.Load(); x != 0 {
		payload = append(payload, byte(x))
	}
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

func TestPersistBuildBoMRejectsCorruptObjectOnHotPath(t *testing.T) {
	ctx := context.Background()
	base := buildMockAVRBase(t)
	envs, err := CollectPoolEnvironments(bom.CollectorOptions{
		BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true,
	}, boards.PoolAVR)
	if err != nil {
		t.Fatal(err)
	}
	const board = "arduino:avr:uno"
	in, err := boards.ValidateAndNormalize(board, nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	bm, err := bom.ComputeBuildManifest(envs[board], in)
	if err != nil {
		t.Fatal(err)
	}
	for _, localMirror := range []bool{false, true} {
		t.Run(fmt.Sprintf("localMirror=%t", localMirror), func(t *testing.T) {
			root := t.TempDir()
			store, err := storage.NewLocalStore(root)
			if err != nil {
				t.Fatal(err)
			}
			a := &Agent{cfg: Config{Storage: store}}
			mirror := t.TempDir()
			if localMirror {
				a.cfg.BoMStore, err = bom.NewStore(mirror)
				if err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				if err := a.persistBuildBoM(ctx, bm); err != nil {
					t.Fatalf("persisting intact BoM: %v", err)
				}
			}
			key, err := storage.BoMObjectKey(bm.BuildHash)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "objects", filepath.FromSlash(key))
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 1
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := a.persistBuildBoM(ctx, bm); !errors.Is(err, storage.ErrConflict) {
				t.Fatalf("BoM object with corrupted body and intact metadata: %v", err)
			}
			if localMirror {
				raw[len(raw)/2] ^= 1
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(mirror, bm.BuildHash+".json"), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := a.persistBuildBoM(ctx, bm); !errors.Is(err, bom.ErrManifestTampered) {
					t.Fatalf("intact object but corrupted local mirror: %v", err)
				}
			}
		})
	}
}

func waitJobTerminal(t *testing.T, client *http.Client, baseURL, jobID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/v1/jobs/" + jobID)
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
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	submit := func(body string) string {
		resp, err := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(body))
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
	doc1 := waitJobTerminal(t, client, ts.URL, job1)
	if doc1["status"] != "succeeded" || doc1["cache_hit"] != false {
		t.Fatalf("job1 unexpected result: %+v", doc1)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected 1 compile call, got %d", fc.calls.Load())
	}

	// Verify GET /v1/jobs/{id}/firmware & GET /v1/bom/{build_hash} & GET /v1/bom/{environment_digest}
	fwResp, _ := client.Get(ts.URL + "/v1/jobs/" + job1 + "/firmware")
	fwBytes, _ := io.ReadAll(fwResp.Body)
	_ = fwResp.Body.Close()
	if fwResp.StatusCode != http.StatusOK || len(fwBytes) == 0 {
		t.Fatalf("firmware download failed: status=%d len=%d", fwResp.StatusCode, len(fwBytes))
	}
	for _, digestField := range []string{"build_hash", "environment_digest"} {
		d, _ := doc1[digestField].(string)
		bResp, err := client.Get(ts.URL + "/v1/bom/" + d)
		if err != nil || bResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/bom/%s (%s) failed: status=%v err=%v", d, digestField, bResp.StatusCode, err)
		}
		_ = bResp.Body.Close()
	}

	// 2. Second submit of identical sketch: verified cache hit -> ZERO extra compile!
	job2 := submit(sketchReq)
	doc2 := waitJobTerminal(t, client, ts.URL, job2)
	if doc2["status"] != "succeeded" || doc2["cache_hit"] != true {
		t.Fatalf("expected verified cache hit for job2, got %+v", doc2)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected compile calls to remain 1 on cache hit, got %d", fc.calls.Load())
	}

	// 3. Third submit with no_cache=true: bypasses cache -> compiles fresh!
	job3 := submit(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc3 := waitJobTerminal(t, client, ts.URL, job3)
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
	doc4 := waitJobTerminal(t, client, ts.URL, job4)
	if doc4["status"] != "succeeded" || doc4["cache_hit"] != false || fc.calls.Load() != 3 {
		t.Fatalf("expected automatic rebuild after evicted artifact, doc4=%+v calls=%d", doc4, fc.calls.Load())
	}

	// 5. Corrupt artifact object on disk -> Worker detects checksum_mismatch, invalidates cache index,
	//    NEVER serves corrupt firmware, publishes a fresh immutable recovery object, succeeds,
	//    serves valid verified firmware on download, and repairs cache for subsequent builds!
	corruptData := bytes.Repeat([]byte("CORRUPTED"), 4)
	_ = os.WriteFile(filepath.Join(storageRoot, "objects", filepath.FromSlash(artKey)), corruptData, 0o644)
	job5 := submit(sketchReq)
	doc5 := waitJobTerminal(t, client, ts.URL, job5)
	if doc5["status"] != "succeeded" || doc5["cache_hit"] != false {
		t.Fatalf("expected self-healing rebuild to succeed after corrupt artifact, doc5=%+v", doc5)
	}
	healedKey, _ := doc5["artifact_key"].(string)
	if healedKey == "" || healedKey == artKey {
		t.Fatalf("expected new immutable recovery artifact_key != %q, got %q", artKey, healedKey)
	}
	wantSHA, _ := doc1["firmware_sha256"].(string)
	dl5, err := client.Get(ts.URL + "/v1/jobs/" + job5 + "/firmware")
	if err != nil || dl5.StatusCode != http.StatusOK {
		t.Fatalf("download healed firmware failed: status=%v err=%v", dl5.StatusCode, err)
	}
	fw5, _ := io.ReadAll(dl5.Body)
	_ = dl5.Body.Close()
	gotSHA5 := sha256.Sum256(fw5)
	if hex.EncodeToString(gotSHA5[:]) != wantSHA || dl5.Header.Get("X-Firmware-SHA256") != wantSHA {
		t.Fatalf("healed firmware SHA-256 mismatch: got=%x hdr=%s want=%s", gotSHA5, dl5.Header.Get("X-Firmware-SHA256"), wantSHA)
	}
	bh, _ := doc1["build_hash"].(string)
	ce, err := repo.LookupCache(ctx, bh)
	if err != nil || ce.ArtifactKey != healedKey {
		t.Fatalf("expected cache index repaired to %q, got entry=%+v err=%v", healedKey, ce, err)
	}
	if prom := reg.Render(); !strings.Contains(prom, `acbe_artifact_recoveries_total{arch_pool="avr"} 1`) {
		t.Fatalf("expected acbe_artifact_recoveries_total=1 after direct cache-path recovery (2D), got:\n%s", prom)
	}

	// 5b. Downloading the OLD job1 (which still references the corrupted artKey) returns 502
	//     and MUST NOT delete the newly healed cache index pointing to healedKey!
	oldDl, err := client.Get(ts.URL + "/v1/jobs/" + job1 + "/firmware")
	if err != nil {
		t.Fatalf("download old job1: %v", err)
	}
	_ = oldDl.Body.Close()
	if oldDl.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 downloading corrupted old job1, got %d", oldDl.StatusCode)
	}
	ceAfterOldDl, err := repo.LookupCache(ctx, bh)
	if err != nil || ceAfterOldDl.ArtifactKey != healedKey {
		t.Fatalf("old job download erroneously evicted healed cache entry! entry=%+v err=%v", ceAfterOldDl, err)
	}
	if deleted, err := repo.InvalidateCacheEntryIfKey(ctx, bh, artKey); err != nil || deleted {
		t.Fatalf("expected conditional invalidation with stale key to be a no-op, deleted=%v err=%v", deleted, err)
	}

	// 6. Subsequent identical submit hits the repaired cache (0 extra compiles) & downloads valid firmware!
	callsBefore6 := fc.calls.Load()
	job6 := submit(sketchReq)
	doc6 := waitJobTerminal(t, client, ts.URL, job6)
	if doc6["status"] != "succeeded" || doc6["cache_hit"] != true || fc.calls.Load() != callsBefore6 {
		t.Fatalf("expected repaired cache hit on job6, doc6=%+v calls=%d/%d", doc6, fc.calls.Load(), callsBefore6)
	}

	// 7. Even with no_cache=true while the canonical key is still corrupted on disk,
	//    Put ErrConflict triggers self-healing recovery key and succeeds!
	job7 := submit(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc7 := waitJobTerminal(t, client, ts.URL, job7)
	if doc7["status"] != "succeeded" || doc7["cache_hit"] != false {
		t.Fatalf("expected no_cache build to self-heal past corrupted canonical key, doc7=%+v", doc7)
	}
	dl7, err := client.Get(ts.URL + "/v1/jobs/" + job7 + "/firmware")
	if err != nil || dl7.StatusCode != http.StatusOK {
		t.Fatalf("download job7 firmware failed: status=%v err=%v", dl7.StatusCode, err)
	}
	fw7, _ := io.ReadAll(dl7.Body)
	_ = dl7.Body.Close()
	gotSHA7 := sha256.Sum256(fw7)
	if hex.EncodeToString(gotSHA7[:]) != wantSHA {
		t.Fatalf("job7 firmware SHA-256 mismatch: got=%x want=%s", gotSHA7, wantSHA)
	}

	// 8. Even if the deterministic recovery key ITSELF is later corrupted, unique-suffix recovery still heals!
	_ = os.WriteFile(filepath.Join(storageRoot, "objects", filepath.FromSlash(healedKey)), corruptData, 0o644)
	job8 := submit(sketchReq)
	doc8 := waitJobTerminal(t, client, ts.URL, job8)
	if doc8["status"] != "succeeded" || doc8["cache_hit"] != false {
		t.Fatalf("expected double-corrupt rebuild to heal with unique recovery key, doc8=%+v", doc8)
	}
	healedKey2, _ := doc8["artifact_key"].(string)
	if healedKey2 == "" || healedKey2 == artKey || healedKey2 == healedKey {
		t.Fatalf("expected distinct unique recovery key, got %q", healedKey2)
	}
	dl8, err := client.Get(ts.URL + "/v1/jobs/" + job8 + "/firmware")
	if err != nil || dl8.StatusCode != http.StatusOK {
		t.Fatalf("download job8 firmware failed: status=%v err=%v", dl8.StatusCode, err)
	}
	fw8, _ := io.ReadAll(dl8.Body)
	_ = dl8.Body.Close()
	gotSHA8 := sha256.Sum256(fw8)
	if hex.EncodeToString(gotSHA8[:]) != wantSHA {
		t.Fatalf("job8 firmware SHA-256 mismatch: got=%x want=%s", gotSHA8, wantSHA)
	}
	if prom := reg.Render(); !strings.Contains(prom, `acbe_artifact_recoveries_total{arch_pool="avr"} 3`) {
		t.Fatalf("expected acbe_artifact_recoveries_total=3 after direct + no_cache + double-corrupt recoveries, got:\n%s", prom)
	}

	// Rebuilds can differ from the cached immutable recovery key. Serve
	// each new binary without invalidating the previous verified winner.
	for v := int32(1); v <= 3; v++ {
		fc.variant.Store(v)
		id := submit(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
		doc := waitJobTerminal(t, client, ts.URL, id)
		if doc["status"] != "succeeded" || doc["firmware_sha256"] == wantSHA {
			t.Fatalf("variant not delivered: %+v", doc)
		}
		resp, e := client.Get(ts.URL + "/v1/jobs/" + id + "/firmware")
		if e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(resp.Body)
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || fmt.Sprintf("%x", sha256.Sum256(raw)) != doc["firmware_sha256"] {
			t.Fatal("variant download mismatch")
		}
		current, e := repo.LookupCache(ctx, bh)
		if e != nil || current.ArtifactKey != healedKey2 {
			t.Fatal("lost healthy recovery key")
		}
	}
	if !strings.Contains(reg.Render(), `acbe_artifact_recoveries_total{arch_pool="avr"} 3`) {
		t.Fatal("variant was counted as a repair")
	}
	if got := waitJobTerminal(t, client, ts.URL, submit(sketchReq)); got["cache_hit"] != true || got["firmware_sha256"] != wantSHA {
		t.Fatal("healthy winner not reusable")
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

// TestWorkerS3BodyCorruptionSelfHealingWithNoCache reproduces the S3/MinIO/OSS silent body-corruption
// scenario where HEAD metadata (x-amz-meta-sha256, x-amz-meta-size) stays intact while the stored
// object body is bit-flipped. A no_cache=true rebuild MUST NOT reuse the corrupted key via the HEAD
// fast-path: S3Store.Put must stream-verify, return ErrConflict, and Worker must publish a healthy
// recovery object downloadable with HTTP 200 and matching SHA-256.
func TestWorkerS3BodyCorruptionSelfHealingWithNoCache(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type s3Obj struct {
		body []byte
		hdr  http.Header
	}
	var mu sync.Mutex
	objs := make(map[string]*s3Obj)
	const bucket = "acbe-s3-heal"

	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/"+bucket+"/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") == "*" {
				if _, exists := objs[key]; exists {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			body, _ := io.ReadAll(r.Body)
			hdr := make(http.Header)
			for k, vals := range r.Header {
				if strings.HasPrefix(strings.ToLower(k), "x-amz-meta-") || strings.EqualFold(k, "Content-Type") {
					hdr[k] = append([]string(nil), vals...)
				}
			}
			hdr.Set("ETag", `"etag-`+strconv.Itoa(len(body))+`"`)
			objs[key] = &s3Obj{body: body, hdr: hdr}
			w.Header().Set("ETag", hdr.Get("ETag"))
			w.WriteHeader(http.StatusOK)
		case http.MethodHead, http.MethodGet:
			obj, ok := objs[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			for k, vals := range obj.hdr {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(obj.body)))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(obj.body)
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer s3Srv.Close()

	s3Store, err := storage.NewMinIOStore(storage.S3Config{
		Endpoint:    s3Srv.URL,
		Bucket:      bucket,
		AccessKeyID: "ak",
		SecretKey:   "sk",
		SpoolDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewMinIOStore: %v", err)
	}

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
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
		WorkerID:          "s3-heal-worker",
		ArchPool:          boards.PoolAVR,
		Slots:             1,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 200 * time.Millisecond,
		Repo:              repo,
		Broker:            broker,
		Storage:           s3Store,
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
		Storage:         s3Store,
		Metrics:         reg,
		SpoolDir:        t.TempDir(),
		SSEPollInterval: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("api.NewServer: %v", err)
	}
	ts := httptest.NewServer(apiSrv)
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	submit := func(body string) string {
		resp, err := client.Post(ts.URL+"/v1/jobs", "application/json", strings.NewReader(body))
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

	// 1. Initial compile populates canonical key in S3.
	job1 := submit(`{"fqbn":"arduino:avr:uno","code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc1 := waitJobTerminal(t, client, ts.URL, job1)
	if doc1["status"] != "succeeded" {
		t.Fatalf("job1 failed: %+v", doc1)
	}
	canonicalKey, _ := doc1["artifact_key"].(string)
	wantSHA, _ := doc1["firmware_sha256"].(string)

	// 2. Silently bit-flip the stored S3 body while keeping x-amz-meta-sha256 and x-amz-meta-size intact!
	mu.Lock()
	obj := objs[canonicalKey]
	if obj == nil || len(obj.body) == 0 {
		mu.Unlock()
		t.Fatalf("missing canonical S3 object %q", canonicalKey)
	}
	obj.body[0] ^= 0xFF
	mu.Unlock()

	// 3. Submit no_cache=true rebuild: S3Store.Put MUST NOT reuse the corrupted canonical key via HEAD!
	job2 := submit(`{"fqbn":"arduino:avr:uno","no_cache":true,"code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc2 := waitJobTerminal(t, client, ts.URL, job2)
	if doc2["status"] != "succeeded" || doc2["cache_hit"] != false {
		t.Fatalf("expected no_cache S3 rebuild to self-heal, got %+v", doc2)
	}
	healedKey, _ := doc2["artifact_key"].(string)
	if healedKey == "" || healedKey == canonicalKey {
		t.Fatalf("S3 no_cache rebuild reused corrupted key %q instead of publishing recovery key!", healedKey)
	}
	dl2, err := client.Get(ts.URL + "/v1/jobs/" + job2 + "/firmware")
	if err != nil || dl2.StatusCode != http.StatusOK {
		t.Fatalf("healed S3 firmware download failed: status=%v err=%v", dl2.StatusCode, err)
	}
	fw2, _ := io.ReadAll(dl2.Body)
	_ = dl2.Body.Close()
	gotSHA2 := sha256.Sum256(fw2)
	if hex.EncodeToString(gotSHA2[:]) != wantSHA {
		t.Fatalf("healed S3 firmware SHA mismatch: got=%x want=%s", gotSHA2, wantSHA)
	}

	// 4. Downloading old job1 returns 502 and leaves repaired cache pointing to healedKey intact.
	dl1, err := client.Get(ts.URL + "/v1/jobs/" + job1 + "/firmware")
	if err != nil {
		t.Fatalf("download old job1: %v", err)
	}
	_ = dl1.Body.Close()
	if dl1.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 downloading corrupted S3 job1, got %d", dl1.StatusCode)
	}

	// 5. Next normal submit hits healed cache key cleanly with 0 extra compiles.
	callsBefore3 := fc.calls.Load()
	job3 := submit(`{"fqbn":"arduino:avr:uno","code":"void setup(){pinMode(13,OUTPUT);} void loop(){}"}`)
	doc3 := waitJobTerminal(t, client, ts.URL, job3)
	if doc3["status"] != "succeeded" || doc3["cache_hit"] != true || doc3["artifact_key"] != healedKey || fc.calls.Load() != callsBefore3 {
		t.Fatalf("expected cache hit on healed S3 key %q, got doc3=%+v calls=%d/%d", healedKey, doc3, fc.calls.Load(), callsBefore3)
	}
	if prom := reg.Render(); !strings.Contains(prom, `acbe_artifact_recoveries_total{arch_pool="avr"} 1`) {
		t.Fatalf("expected acbe_artifact_recoveries_total=1 after no_cache S3 self-heal, got:\n%s", prom)
	}

	// 6. Normal cache-path S3 bit-flip (2D): cache lookup detects corruption, worker writes directly
	//    to recovery key without hitting Put ErrConflict, AND MUST increment acbe_artifact_recoveries_total!
	sketch2 := `{"fqbn":"arduino:avr:uno","code":"void setup(){pinMode(12,OUTPUT);} void loop(){}"}`
	job4 := submit(sketch2)
	doc4 := waitJobTerminal(t, client, ts.URL, job4)
	if doc4["status"] != "succeeded" {
		t.Fatalf("job4 failed: %+v", doc4)
	}
	key4, _ := doc4["artifact_key"].(string)
	wantSHA4, _ := doc4["firmware_sha256"].(string)
	mu.Lock()
	objs[key4].body[0] ^= 0xFF
	mu.Unlock()

	job5 := submit(sketch2)
	doc5 := waitJobTerminal(t, client, ts.URL, job5)
	if doc5["status"] != "succeeded" || doc5["cache_hit"] != false {
		t.Fatalf("expected normal cache-path S3 self-heal on job5, got %+v", doc5)
	}
	healedKey5, _ := doc5["artifact_key"].(string)
	if healedKey5 == "" || healedKey5 == key4 {
		t.Fatalf("expected distinct recovery key on 2D S3 self-heal, got %q", healedKey5)
	}
	dl5, err := client.Get(ts.URL + "/v1/jobs/" + job5 + "/firmware")
	if err != nil || dl5.StatusCode != http.StatusOK {
		t.Fatalf("download job5 failed: status=%v err=%v", dl5.StatusCode, err)
	}
	fw5, _ := io.ReadAll(dl5.Body)
	_ = dl5.Body.Close()
	gotSHA5 := sha256.Sum256(fw5)
	if hex.EncodeToString(gotSHA5[:]) != wantSHA4 {
		t.Fatalf("job5 SHA mismatch: got=%x want=%s", gotSHA5, wantSHA4)
	}
	if prom := reg.Render(); !strings.Contains(prom, `acbe_artifact_recoveries_total{arch_pool="avr"} 2`) {
		t.Fatalf("expected acbe_artifact_recoveries_total=2 after direct 2D S3 recovery, got:\n%s", prom)
	}

	cancel()
	<-agentDone
}

func TestNewAgentRejectsEnvironmentManifestDigestMismatch(t *testing.T) {
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	env := &bom.EnvironmentManifest{
		SchemaVersion: bom.SchemaVersion,
		BaseFQBN:      "arduino:avr:uno",
		ArchPool:      boards.PoolAVR,
	}
	env.EnvironmentDigest, err = bom.ComputeEnvironmentDigest(env)
	if err != nil {
		t.Fatalf("ComputeEnvironmentDigest: %v", err)
	}
	env.CoreVersion = "tampered"
	_, err = NewAgent(Config{
		WorkerID: "digest-check",
		ArchPool: boards.PoolAVR,
		Repo:     jobs.NewMemoryRepository(),
		Broker:   broker,
		Storage:  store,
		Compiler: &fakeCompiler{},
		Envs:     map[string]*bom.EnvironmentManifest{"arduino:avr:uno": env},
	})
	if err == nil {
		t.Fatal("expected mutated environment manifest to be rejected")
	}
}

func TestWorkerEnvPreparationCoversSupportedESP32PoolTargets(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "scripts", "prepare-worker-env.sh")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read worker preparation script: %v", err)
	}
	script := string(raw)
	for _, spec := range []string{
		"esp32:esp32:esp32s2|esp32s2|$AR_X32|$STRIP_X32",
		"esp32:esp32:esp32c5|esp32c5|$AR_RV32|$STRIP_RV32",
		"esp32:esp32:esp32c6|esp32c6|$AR_RV32|$STRIP_RV32",
	} {
		if !strings.Contains(script, spec) {
			t.Fatalf("worker environment script does not build supported target %s", spec)
		}
	}
}

func TestWorkerRejectsCacheAndCompileWhenToolchainDriftsOnDisk(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("bin/arduino-cli", "cli-bin")
	mustWrite("data/packages/arduino/hardware/avr/1.8.8/boards.txt", "uno.name=Arduino Uno\n")
	mustWrite("data/packages/arduino/hardware/avr/1.8.8/platform.txt", "version=1.8.8\n")
	mustWrite("data/packages/arduino/hardware/avr/1.8.8/cores/arduino/Arduino.h", "#pragma once\n")
	mustWrite("data/packages/arduino/hardware/avr/1.8.8/variants/standard/pins_arduino.h", "#define LED_BUILTIN 13\n")
	mustWrite("data/packages/arduino/hardware/avr/1.8.8/libraries/Wire/src/Wire.h", "#pragma once\n")
	mustWrite("data/packages/arduino/tools/avr-gcc/7.3.0-atmel3.6.1-arduino7/bin/avr-g++", "g++-bin")
	mustWrite("data/packages/arduino/tools/avr-gcc/7.3.0-atmel3.6.1-arduino7/bin/avr-ld", "ld-bin")
	mustWrite("data/packages/arduino/tools/avr-gcc/7.3.0-atmel3.6.1-arduino7/bin/avr-objcopy", "objcopy-bin")
	mustWrite("user/libraries/TestLib/src/TestLib.h", "#define TESTLIB_VER 1\n")

	spec, _ := boards.Lookup("arduino:avr:uno")
	env, err := bom.CollectEnvironment(bom.CollectorOptions{
		BaseDir:                base,
		RequirePrecompiledCore: false,
		SkipVersionExec:        true,
	}, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment: %v", err)
	}

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCompiler{}
	agent, err := NewAgent(Config{
		WorkerID: "drift-worker",
		ArchPool: boards.PoolAVR,
		BaseDir:  base,
		Repo:     repo,
		Broker:   broker,
		Storage:  store,
		Compiler: fc,
		Envs:     map[string]*bom.EnvironmentManifest{"arduino:avr:uno": env},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	// Pre-populate a valid cache entry for this exact sketch & EnvironmentDigest.
	norm, err := boards.ValidateAndNormalize("arduino:avr:uno", nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	bm, err := bom.ComputeBuildManifest(env, norm)
	if err != nil {
		t.Fatal(err)
	}
	fwBytes := []byte(":00000001FF\n")
	fwKey, _ := storage.FirmwareObjectKey(bm.BuildHash, ".hex")
	meta, err := store.Put(ctx, fwKey, bytes.NewReader(fwBytes), storage.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.PutCacheEntry(ctx, &jobs.ArtifactCacheEntry{
		BuildHash:         bm.BuildHash,
		BaseFQBN:          "arduino:avr:uno",
		FullFQBN:          "arduino:avr:uno",
		ArchPool:          boards.PoolAVR,
		EnvironmentDigest: env.EnvironmentDigest,
		ArtifactKey:       fwKey,
		FirmwareName:      "firmware.hex",
		FirmwareSize:      meta.Size,
		FirmwareSHA256:    meta.SHA256,
	}); err != nil {
		t.Fatal(err)
	}

	// Mutate an audited library header on disk AFTER worker startup!
	mustWrite("user/libraries/TestLib/src/TestLib.h", "#define TESTLIB_VER 999\n")

	job, _, err := repo.CreateJob(ctx, &jobs.Job{
		JobID:       "job_drift_test",
		OwnerID:     "sess:test",
		BaseFQBN:    "arduino:avr:uno",
		FullFQBN:    "arduino:avr:uno",
		ArchPool:    boards.PoolAVR,
		SourceFiles: norm.Files,
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := queue.JobMessage{JobID: job.JobID, ArchPool: boards.PoolAVR, EnqueuedAt: time.Now().UTC()}
	if err := broker.PublishJob(ctx, msg); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- agent.Run(runCtx)
	}()

	var got *jobs.Job
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		j, gerr := repo.GetJob(ctx, job.JobID)
		if gerr == nil && j.Status.IsTerminal() {
			got = j
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	<-doneCh

	if got == nil {
		t.Fatal("timed out waiting for job terminal state")
	}
	if got.Status != jobs.StatusFailed || !strings.Contains(got.ErrorMessage, "drift") {
		t.Fatalf("expected job to fail closed on toolchain drift (not serve cache), got status=%s err=%q", got.Status, got.ErrorMessage)
	}
	if fc.calls.Load() != 0 {
		t.Fatalf("expected 0 compiler invocations after toolchain drift, got %d", fc.calls.Load())
	}
}

func makeMockESP32Base(t *testing.T, ver string) (string, *bom.EnvironmentManifest) {
	t.Helper()
	base := t.TempDir()
	wf := func(rel, body string) {
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wf("bin/arduino-cli", "cli-"+ver)
	wf("data/packages/esp32/hardware/esp32/"+ver+"/boards.txt", "esp32.name=ESP32\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/platform.txt", "version="+ver+"\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/cores/esp32/Arduino.h", "#define CORE_VER \""+ver+"\"\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/variants/esp32/pins_arduino.h", "#pragma once\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/tools/gen_esp32part.py", "# part\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/tools/configure_link_libs.sh", "#!/bin/sh\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/tools/partitions/boot_app0.bin", "boot_app0")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/tools/partitions/default.csv", "nvs,data,nvs,0x9000,0x5000\n")
	wf("data/packages/esp32/hardware/esp32/"+ver+"/libraries/BLE/src/BLE.h", "// ble-"+ver+"\n")
	wf("data/packages/esp32/tools/esp-x32/2512/bin/xtensa-esp32-elf-g++", "g++-"+ver)
	wf("data/packages/esp32/tools/esp-x32/2512/bin/xtensa-esp32-elf-ld", "ld-"+ver)
	wf("data/packages/esp32/tools/esptool_py/5.3.1/esptool", "esptool-"+ver)
	wf("data/packages/esp32/tools/esp32-libs/"+ver+"/sdkconfig", "CONFIG_IDF_TARGET_ESP32=y\n")
	wf("data/packages/esp32/tools/esp32-libs/"+ver+"/flags/defines", "-DESP32\n")
	wf("data/packages/esp32/tools/esp32-libs/"+ver+"/ld/esp32.ld", "/* ld */\n")
	wf("data/packages/esp32/tools/esp32-libs/"+ver+"/lib/libcore.a", "archive-"+ver)
	wf("data/packages/esp32/tools/esp32-libs/"+ver+"/bin/bootloader_qio_80m.elf", "bl-"+ver)
	wf("precompiled-cores/cores/esp32_esp32_esp32_abc/core.a", "corea-"+ver)

	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := bom.CollectEnvironment(bom.CollectorOptions{
		BaseDir:                base,
		RequirePrecompiledCore: true,
		SkipVersionExec:        true,
	}, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment(%s): %v", ver, err)
	}
	return base, env
}

func TestWorkerRoutesMultipleCoreVersionsWithIsolatedBoMCacheAndDrift(t *testing.T) {
	ctx := context.Background()
	base3, env3 := makeMockESP32Base(t, "3.3.13")
	base4, env4 := makeMockESP32Base(t, "4.0.0")
	if env3.EnvironmentDigest == env4.EnvironmentDigest {
		t.Fatal("expected distinct environment digests for 3.3.13 vs 4.0.0")
	}

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	makeCompiler := func(tag string) *fakeCompiler {
		return &fakeCompiler{
			fn: func(_ context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
				payload := []byte("FW-" + tag + ":" + in.Input.Files["sketch.ino"])
				sum := sha256.Sum256(payload)
				return &compiler.CompileOutput{
					JobID:         in.JobID,
					FQBN:          in.Input.FullFQBN,
					FirmwareName:  "firmware.merged.bin",
					FirmwareExt:   ".merged.bin",
					FirmwareBytes: payload,
					FirmwareSize:  int64(len(payload)),
					SHA256:        hex.EncodeToString(sum[:]),
					CompileTime:   50 * time.Millisecond,
				}, nil
			},
		}
	}
	c3 := makeCompiler("3.3.13")
	c4 := makeCompiler("4.0.0")

	agent, err := NewAgent(Config{
		WorkerID:           "multi-core-worker",
		ArchPool:           boards.PoolESP32Xtensa,
		Slots:              1,
		Repo:               repo,
		Broker:             broker,
		Storage:            store,
		DefaultCoreVersion: "3.3.13",
		RuntimeTargets: map[string]RuntimeTarget{
			"3.3.13": {CoreVersion: "3.3.13", BaseDir: base3, Compiler: c3, Envs: map[string]*bom.EnvironmentManifest{"esp32:esp32:esp32": env3}},
			"4.0.0":  {CoreVersion: "4.0.0", BaseDir: base4, Compiler: c4, Envs: map[string]*bom.EnvironmentManifest{"esp32:esp32:esp32": env4}},
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() { doneCh <- agent.Run(runCtx) }()
	defer func() {
		cancel()
		<-doneCh
	}()

	runOne := func(id, coreVer string) *jobs.Job {
		t.Helper()
		j, _, err := repo.CreateJob(ctx, &jobs.Job{
			JobID:       id,
			OwnerID:     "sess:mc",
			BaseFQBN:    "esp32:esp32:esp32",
			FullFQBN:    "esp32:esp32:esp32",
			ArchPool:    boards.PoolESP32Xtensa,
			CoreVersion: coreVer,
			SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := broker.PublishJob(ctx, queue.JobMessage{JobID: j.JobID, ArchPool: boards.PoolESP32Xtensa, EnqueuedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			got, _ := repo.GetJob(ctx, j.JobID)
			if got != nil && got.Status.IsTerminal() {
				return got
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s", id)
		return nil
	}

	// 1. Default (empty core_version) routes to 3.3.13.
	j3a := runOne("job_mc_3a", "")
	if j3a.Status != jobs.StatusSucceeded || j3a.CoreVersion != "3.3.13" || j3a.EnvironmentDigest != env3.EnvironmentDigest || c3.calls.Load() != 1 || c4.calls.Load() != 0 {
		t.Fatalf("default core routing failed: j=%+v c3=%d c4=%d", j3a, c3.calls.Load(), c4.calls.Load())
	}

	// 2. Explicit 4.0.0 with IDENTICAL sketch routes to 4.0.0 (MUST NOT hit 3.3.13 cache!).
	j4a := runOne("job_mc_4a", "4.0.0")
	if j4a.Status != jobs.StatusSucceeded || j4a.CacheHit || j4a.EnvironmentDigest != env4.EnvironmentDigest || j4a.BuildHash == j3a.BuildHash || c4.calls.Load() != 1 {
		t.Fatalf("4.0.0 routing/isolation failed: j4=%+v j3=%+v c4=%d", j4a, j3a, c4.calls.Load())
	}

	// 3. Second 3.3.13 submit hits 3.3.13 cache cleanly without recompiling.
	j3b := runOne("job_mc_3b", "")
	if j3b.Status != jobs.StatusSucceeded || j3b.CoreVersion != "3.3.13" || !j3b.CacheHit || j3b.FirmwareSHA256 != j3a.FirmwareSHA256 || c3.calls.Load() != 1 {
		t.Fatalf("3.3.13 cache hit failed: %+v c3=%d", j3b, c3.calls.Load())
	}

	t.Run("switch link policy without changing toolchain", func(t *testing.T) {
		c4.allowSplit.Store(true)
		split := runOne("job_mc_split", "4.0.0")
		cached := runOne("job_mc_split_hit", "4.0.0")
		if split.Status != jobs.StatusSucceeded || split.CacheHit || split.BuildHash == j4a.BuildHash ||
			!cached.CacheHit || cached.LinkMode != "split-link" || cached.BuildHash != split.BuildHash {
			t.Fatalf("split miss/hit: %+v %+v", split, cached)
		}
		c4.allowSplit.Store(false)
		standard := runOne("job_mc_back_to_std", "4.0.0")
		if !standard.CacheHit || standard.LinkMode != "standard" || standard.BuildHash != j4a.BuildHash {
			t.Fatalf("restored standard policy hit wrong entry: %+v", standard)
		}
	})

	// 4. Mutate an audited file in 3.3.13 ONLY -> 3.3.13 fails closed on drift, while 4.0.0 stays healthy!
	if err := os.WriteFile(filepath.Join(base3, "data/packages/esp32/hardware/esp32/3.3.13/libraries/BLE/src/BLE.h"), []byte("// tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	j3Drift := runOne("job_mc_3drift", "3.3.13")
	if j3Drift.Status != jobs.StatusFailed || !strings.Contains(j3Drift.ErrorMessage, "drift") {
		t.Fatalf("expected 3.3.13 drift failure, got %+v", j3Drift)
	}
	j4StillOK := runOne("job_mc_4ok", "4.0.0")
	if j4StillOK.Status != jobs.StatusSucceeded || !j4StillOK.CacheHit {
		t.Fatalf("expected 4.0.0 to remain unaffected by 3.3.13 drift, got %+v", j4StillOK)
	}
}

type incompatibleDelivery struct {
	queue.Delivery
	message  queue.JobMessage
	declined bool
}

func (d *incompatibleDelivery) Message() queue.JobMessage { return d.message }
func (d *incompatibleDelivery) Nak(time.Duration) error   { d.declined = true; return nil }

func TestUnsupportedCoreDoesNotConsumeAttempt(t *testing.T) {
	ctx := context.Background()
	repo := jobs.NewMemoryRepository()
	const board = "esp32:esp32:esp32s3"
	j, _, err := repo.CreateJob(ctx, &jobs.Job{JobID: jobs.NewJobID(), ArchPool: boards.PoolESP32Xtensa, BaseFQBN: board, FullFQBN: board, CoreVersion: "4.0.0", SourceFiles: map[string]string{"sketch.ino": "void loop(){}"}})
	if err != nil {
		t.Fatal(err)
	}
	d := &incompatibleDelivery{message: queue.JobMessage{JobID: j.JobID, ArchPool: j.ArchPool}}
	a := Agent{cfg: Config{Repo: repo, ArchPool: j.ArchPool, Envs: map[string]*bom.EnvironmentManifest{board: {CoreVersion: "3.3.13"}}}}
	if err := a.ProcessDelivery(ctx, 0, d); err != nil {
		t.Fatal(err)
	}
	pending, err := repo.GetJob(ctx, j.JobID)
	if err != nil || !d.declined || pending.Status != jobs.StatusQueued || pending.Attempt != 0 {
		t.Fatal("incompatible worker took job", err)
	}
	if _, err := repo.ClaimJob(ctx, j.JobID, "worker-4", time.Minute); err != nil {
		t.Fatal(err)
	}
}

type conflictOnce struct {
	jobs.Repository
	calls []jobs.CompletionResult
}

func (r *conflictOnce) CompleteJob(ctx context.Context, id, worker, token string, res jobs.CompletionResult) (*jobs.Job, error) {
	if id != "job" || worker != "worker" || token != "token" {
		return nil, errors.New("fence changed")
	}
	r.calls = append(r.calls, res)
	if len(r.calls) == 1 {
		return nil, jobs.ErrCacheConflict
	}
	return nil, jobs.ErrLeaseMismatch
}
func TestConcurrentCacheWinnerRetainsFencing(t *testing.T) {
	repo := &conflictOnce{}
	a := &Agent{cfg: Config{WorkerID: "worker", Repo: repo}}
	bypass, err := a.commitPublished("job", "token", jobs.CompletionResult{ArtifactKey: "variant", UpdateCacheIndex: true, HealedFromKey: "old"})
	if !bypass || !errors.Is(err, jobs.ErrLeaseMismatch) || len(repo.calls) != 2 {
		t.Fatal("expected one fenced retry", err)
	}
	got := repo.calls[1]
	if got.UpdateCacheIndex || got.HealedFromKey != "" || got.ArtifactKey != "variant" {
		t.Fatal("retry changed artifact or retained repair event")
	}
}
