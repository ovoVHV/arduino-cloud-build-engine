package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestCORSPreflightBoardsQueuePositionAndBackpressure(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	srv, err := NewServer(Config{
		Repo:          repo,
		Broker:        broker,
		Storage:       store,
		CORSOrigin:    "*",
		MaxQueueDepth: 2,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// 1. CORS preflight OPTIONS
	optReq := httptest.NewRequest(http.MethodOptions, "/v1/jobs", nil)
	optW := httptest.NewRecorder()
	srv.ServeHTTP(optW, optReq)
	if optW.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status=%d want 204", optW.Code)
	}
	if optW.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS origin header")
	}

	// 2. Submit 2 jobs -> queue_position 1 and 2; 3rd hits HTTP 429 backpressure!
	submit := func(code string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"fqbn": "arduino:avr:uno", "code": code})
		req := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewReader(b))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	w1 := submit("void setup(){} void loop(){delay(1);}")
	if w1.Code != http.StatusAccepted {
		t.Fatalf("job1 status=%d body=%s", w1.Code, w1.Body.String())
	}
	var r1 map[string]any
	_ = json.Unmarshal(w1.Body.Bytes(), &r1)
	if int(r1["queue_position"].(float64)) != 1 {
		t.Fatalf("job1 queue_position=%v want 1", r1["queue_position"])
	}

	w2 := submit("void setup(){} void loop(){delay(2);}")
	if w2.Code != http.StatusAccepted {
		t.Fatalf("job2 status=%d", w2.Code)
	}
	var r2 map[string]any
	_ = json.Unmarshal(w2.Body.Bytes(), &r2)
	if int(r2["queue_position"].(float64)) != 2 {
		t.Fatalf("job2 queue_position=%v want 2", r2["queue_position"])
	}

	w3 := submit("void setup(){} void loop(){delay(3);}")
	if w3.Code != http.StatusTooManyRequests {
		t.Fatalf("job3 expected 429 Too Many Requests, got %d body=%s", w3.Code, w3.Body.String())
	}

	// 3. GET /v1/boards returns all 4 frozen boards + live queue count for avr=2
	bReq := httptest.NewRequest(http.MethodGet, "/v1/boards", nil)
	bW := httptest.NewRecorder()
	srv.ServeHTTP(bW, bReq)
	if bW.Code != http.StatusOK {
		t.Fatalf("GET /v1/boards status=%d", bW.Code)
	}
	var bResp struct {
		Boards []struct {
			BaseFQBN string              `json:"base_fqbn"`
			Queue    jobs.PoolQueueStats `json:"queue"`
		} `json:"boards"`
	}
	if err := json.Unmarshal(bW.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("decode boards: %v", err)
	}
	if len(bResp.Boards) != 9 {
		t.Fatalf("boards len=%d want 9 (uno/nano/mega + esp32/s2/s3/c3/c5/c6)", len(bResp.Boards))
	}
	foundAVR := false
	for _, b := range bResp.Boards {
		if b.BaseFQBN == "arduino:avr:uno" {
			foundAVR = true
			if b.Queue.Queued != 2 {
				t.Fatalf("avr queued=%d want 2", b.Queue.Queued)
			}
		}
	}
	if !foundAVR {
		t.Fatal("arduino:avr:uno missing from /v1/boards")
	}
}

func TestFirmwareGzipDownload(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	srv, err := NewServer(Config{
		Repo:       repo,
		Broker:     broker,
		Storage:    store,
		CORSOrigin: "*",
		APIKeys:    ParseAPIKeys("gzip-test:secret-gzip-test"),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Build a realistic 64 KiB firmware image with repeating 0xFF padding + code payload
	payload := make([]byte, 64*1024)
	for i := range payload {
		if i < 16384 {
			payload[i] = byte((i * 31) & 0xFF)
		} else {
			payload[i] = 0xFF
		}
	}
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	ctx := context.Background()
	blobKey := "blobs/fw-gzip-test.merged.bin"
	if _, err := store.Put(ctx, blobKey, bytes.NewReader(payload), storage.PutOptions{
		ExpectedSHA256: hexSum,
		ExpectedSize:   int64(len(payload)),
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	now := time.Now().UTC()
	if _, _, err := repo.CreateJob(ctx, &jobs.Job{
		JobID:       "job-gzip-1",
		OwnerID:     "key:gzip-test",
		FullFQBN:    "esp32:esp32:esp32c6",
		BaseFQBN:    "esp32:esp32:esp32c6",
		ArchPool:    boards.PoolESP32RISCV,
		SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	claim, err := repo.ClaimJob(ctx, "job-gzip-1", "worker-test", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimJob: %v", err)
	}
	if _, err := repo.CompleteJob(ctx, "job-gzip-1", "worker-test", claim.LeaseToken, jobs.CompletionResult{
		ArtifactKey:    blobKey,
		FirmwareName:   "firmware.merged.bin",
		FirmwareSize:   int64(len(payload)),
		FirmwareSHA256: hexSum,
		CompileMS:      1200,
	}); err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}

	// 1. With Accept-Encoding: gzip -> compressed response that gunzips bit-exact to SHA256
	gzReq := httptest.NewRequest(http.MethodGet, "/v1/jobs/job-gzip-1/firmware", nil)
	gzReq.Header.Set("X-API-Key", "secret-gzip-test")
	gzReq.Header.Set("Accept-Encoding", "gzip, deflate")
	gzW := httptest.NewRecorder()
	srv.ServeHTTP(gzW, gzReq)
	if gzW.Code != http.StatusOK {
		t.Fatalf("gzip GET status=%d", gzW.Code)
	}
	if gzW.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip, got %q", gzW.Header().Get("Content-Encoding"))
	}
	if gzW.Header().Get("X-Firmware-SHA256") != hexSum {
		t.Fatalf("X-Firmware-SHA256=%q want %q", gzW.Header().Get("X-Firmware-SHA256"), hexSum)
	}
	if gzW.Header().Get("X-Uncompressed-Length") != "65536" {
		t.Fatalf("X-Uncompressed-Length=%q want 65536", gzW.Header().Get("X-Uncompressed-Length"))
	}
	if gzW.Body.Len() >= len(payload)/2 {
		t.Fatalf("expected gzip body < 50%% of raw (%d), got %d", len(payload), gzW.Body.Len())
	}
	gr, err := gzip.NewReader(bytes.NewReader(gzW.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decompressed, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	if !bytes.Equal(decompressed, payload) {
		t.Fatalf("gunzipped bytes mismatch (len %d vs %d)", len(decompressed), len(payload))
	}

	// 2. Without Accept-Encoding: gzip -> raw uncompressed response
	rawReq := httptest.NewRequest(http.MethodGet, "/v1/jobs/job-gzip-1/firmware", nil)
	rawReq.Header.Set("X-API-Key", "secret-gzip-test")
	rawW := httptest.NewRecorder()
	srv.ServeHTTP(rawW, rawReq)
	if rawW.Code != http.StatusOK {
		t.Fatalf("raw GET status=%d", rawW.Code)
	}
	if rawW.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unexpected Content-Encoding=%q on raw request", rawW.Header().Get("Content-Encoding"))
	}
	if !bytes.Equal(rawW.Body.Bytes(), payload) {
		t.Fatalf("raw payload mismatch")
	}
}

func TestSSEEmitsLiveQueueProgressAndETA(t *testing.T) {
	stats := map[boards.ArchPool]jobs.PoolQueueStats{
		boards.PoolAVR:         {Queued: 12, Running: 1},
		boards.PoolESP32RISCV:  {Queued: 10, Running: 2},
		boards.PoolESP32Xtensa: {Queued: 8, Running: 1},
	}
	etaAVR := estimateQueueWaitSec(boards.PoolAVR, 4, stats)
	etaRV := estimateQueueWaitSec(boards.PoolESP32RISCV, 4, stats)
	etaXT := estimateQueueWaitSec(boards.PoolESP32Xtensa, 4, stats)
	if !(etaAVR >= 1 && etaAVR < etaRV && etaRV < etaXT) {
		t.Fatalf("expected priority-ordered ETAs avr(%d) < riscv(%d) < xtensa(%d)", etaAVR, etaRV, etaXT)
	}

	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(16)
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:            repo,
		Broker:          broker,
		Storage:         store,
		SSEPollInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	var sessCookie *http.Cookie
	submit := func(code string) string {
		b, _ := json.Marshal(map[string]any{"fqbn": "esp32:esp32:esp32s3", "code": code})
		req := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if sessCookie != nil {
			req.AddCookie(sessCookie)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted {
			t.Fatalf("submit status=%d body=%s", w.Code, w.Body.String())
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == sessionCookieName {
				sessCookie = c
			}
		}
		var out struct {
			JobID string `json:"job_id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.JobID
	}
	_ = submit("void setup(){Serial.begin(115200);} void loop(){delay(1);}")
	j2 := submit("void setup(){Serial.begin(115200);} void loop(){delay(2);}")

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+j2+"/events?queue_progress=1", nil).WithContext(ctx)
	req.AddCookie(sessCookie)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	body := w.Body.String()
	if !strings.Contains(body, "event: queue\n") || !strings.Contains(body, `"position":2`) || !strings.Contains(body, `"ahead":1`) {
		t.Fatalf("expected SSE queue progress snapshot for job 2, got:\n%s", body)
	}
}

func TestReadyzProbesDependenciesAndOutboxHandlesBrokerOutage(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{Repo: repo, Broker: broker, Storage: store})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Healthy dependencies -> /readyz returns 200
	wOK := httptest.NewRecorder()
	srv.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if wOK.Code != http.StatusOK || !strings.Contains(wOK.Body.String(), `"ready"`) {
		t.Fatalf("expected 200 ready, got %d body=%s", wOK.Code, wOK.Body.String())
	}

	// 2. Close broker -> /readyz returns 503 not_ready
	_ = broker.Close()
	wDown := httptest.NewRecorder()
	srv.ServeHTTP(wDown, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if wDown.Code != http.StatusServiceUnavailable || !strings.Contains(wDown.Body.String(), `"not_ready"`) {
		t.Fatalf("expected 503 not_ready when broker closed, got %d body=%s", wDown.Code, wDown.Body.String())
	}

	// 3. Submit while broker is closed: with OutboxStore, job is durably accepted (202) and stays queued
	//    with a pending outbox row so RecoverySweeper delivers it once broker comes back!
	payload, _ := json.Marshal(map[string]any{"fqbn": "arduino:avr:uno", "code": "void setup(){} void loop(){}"})
	req := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	wSub := httptest.NewRecorder()
	srv.ServeHTTP(wSub, req)
	if wSub.Code != http.StatusAccepted {
		t.Fatalf("expected 202 accepted with durable outbox during broker blip, got %d body=%s", wSub.Code, wSub.Body.String())
	}
	var created struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(wSub.Body.Bytes(), &created)
	pending, err := repo.ListPendingOutbox(context.Background(), time.Now().UTC().Add(time.Second), 10)
	if err != nil || len(pending) != 1 || pending[0].JobID != created.JobID {
		t.Fatalf("expected 1 pending outbox entry for %s, got %+v err=%v", created.JobID, pending, err)
	}

	// 4. Broker comes back -> sweeper relays the deferred job cleanly!
	recoveredBroker := queue.NewMemoryBroker(8)
	defer recoveredBroker.Close()
	sweeper := jobs.NewRecoverySweeper(repo, recoveredBroker, nil, time.Second)
	n, err := sweeper.DispatchOutboxOnce(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("expected outbox relay to deliver 1 job, got n=%d err=%v", n, err)
	}
	pendingAfter, _ := repo.ListPendingOutbox(context.Background(), time.Now().UTC().Add(time.Minute), 10)
	if len(pendingAfter) != 0 {
		t.Fatalf("expected 0 pending outbox entries after relay, got %d", len(pendingAfter))
	}
}
