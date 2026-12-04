package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	if len(bResp.Boards) != 4 {
		t.Fatalf("boards len=%d want 4", len(bResp.Boards))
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
