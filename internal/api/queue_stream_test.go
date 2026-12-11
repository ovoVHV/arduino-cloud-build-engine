package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestQueueStatusAndRealtimeSSEStream(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:            repo,
		Broker:          broker,
		Storage:         store,
		MaxQueueDepth:   500,
		SSEPollInterval: 50 * time.Millisecond,
		SSEKeepalive:    5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.queueHub.pollInterval = 50 * time.Millisecond

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. GET /v1/queue/status returns initial 0/0 snapshot cleanly.
	resp, err := http.Get(ts.URL + "/v1/queue/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	var initSnap queueStatusPayload
	if err := json.NewDecoder(resp.Body).Decode(&initSnap); err != nil {
		t.Fatal(err)
	}
	if initSnap.MaxQueueDepth != 500 || initSnap.TotalQueued != 0 || initSnap.TotalRunning != 0 {
		t.Fatalf("unexpected initial snapshot: %+v", initSnap)
	}

	// 2. Open persistent SSE /v1/queue/stream and verify live push upon POST /v1/jobs!
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/queue/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE headers: status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	eventsCh := make(chan queueStatusPayload, 16)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		var curEv string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event:") {
				curEv = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") && curEv == "queue_status" {
				var p queueStatusPayload
				if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &p) == nil {
					eventsCh <- p
				}
			}
		}
	}()

	// Initial frame arrives immediately with 0 queued.
	select {
	case ev := <-eventsCh:
		if ev.TotalQueued != 0 {
			t.Fatalf("first SSE frame total_queued=%d want 0", ev.TotalQueued)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial SSE queue_status frame")
	}

	// Submit a job -> SSE hub must push updated total_queued=1 in real time (< 1s)!
	subBody := []byte(`{"fqbn":"arduino:avr:uno","code":"void setup(){} void loop(){}"}`)
	subResp, err := http.Post(ts.URL+"/v1/jobs", "application/json", bytes.NewReader(subBody))
	if err != nil {
		t.Fatal(err)
	}
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusAccepted {
		t.Fatalf("submit status=%d want 202", subResp.StatusCode)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-eventsCh:
			if ev.TotalQueued == 1 && ev.Pools["avr"].Queued == 1 {
				return // Real-time SSE push verified!
			}
		case <-deadline:
			t.Fatal("timed out waiting for live SSE push with total_queued=1")
		}
	}
}
