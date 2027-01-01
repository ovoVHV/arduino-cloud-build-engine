package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

const (
	maxQueueStreamSubscribers = 512
	defaultQueueHubPoll       = 400 * time.Millisecond
)

type queueStatusPayload struct {
	TimestampMS   int64                                   `json:"ts"`
	MaxQueueDepth int                                     `json:"max_queue_depth"`
	TotalQueued   int                                     `json:"total_queued"`
	TotalRunning  int                                     `json:"total_running"`
	Pools         map[boards.ArchPool]jobs.PoolQueueStats `json:"pools"`
}

func queueTotals(stats map[boards.ArchPool]jobs.PoolQueueStats) (queued, running int) {
	for _, pool := range stats {
		queued += pool.Queued
		running += pool.Running
	}
	return
}

func (s *Server) buildQueueStatusSnapshot(ctx context.Context) (queueStatusPayload, string, error) {
	pools := map[boards.ArchPool]jobs.PoolQueueStats{
		boards.PoolAVR:         {},
		boards.PoolESP32RISCV:  {},
		boards.PoolESP32Xtensa: {},
	}
	if s.cfg.EnableExtended {
		pools[boards.PoolExtended] = jobs.PoolQueueStats{}
	}
	if s.cfg.EnableSTM32 {
		pools[boards.PoolSTM32] = jobs.PoolQueueStats{}
	}
	if obs, ok := s.cfg.Repo.(jobs.QueueObserver); ok {
		stats, err := obs.QueueStats(ctx)
		if err != nil {
			return queueStatusPayload{}, "", err
		}
		for k, v := range stats {
			pools[k] = v
		}
	}
	totQ, totR := queueTotals(pools)
	snap := queueStatusPayload{
		TimestampMS:   s.nowFunc().UnixMilli(),
		MaxQueueDepth: s.cfg.MaxQueueDepth,
		TotalQueued:   totQ,
		TotalRunning:  totR,
		Pools:         pools,
	}
	// Deterministic key over counts only so unchanged ticks don't spam clients.
	sig := fmt.Sprintf("%d:%d|%d:%d|%d:%d|%d:%d|%d:%d",
		pools[boards.PoolExtended].Queued, pools[boards.PoolExtended].Running,
		pools[boards.PoolSTM32].Queued, pools[boards.PoolSTM32].Running,
		pools[boards.PoolAVR].Queued, pools[boards.PoolAVR].Running,
		pools[boards.PoolESP32RISCV].Queued, pools[boards.PoolESP32RISCV].Running,
		pools[boards.PoolESP32Xtensa].Queued, pools[boards.PoolESP32Xtensa].Running,
	)
	return snap, sig, nil
}

// queueStreamHub fans out live cluster queue/running snapshots to all connected Web IDE tabs
// using a single shared poller (zero DB queries when 0 tabs are connected; <400ms latency +
// instant wake-up on job submit/cancel).
type queueStreamHub struct {
	srv          *Server
	pollInterval time.Duration

	mu       sync.Mutex
	subs     map[chan []byte]struct{}
	running  bool
	closed   bool
	closeCh  chan struct{}
	notifyCh chan struct{}
	lastSig  string
	lastJSON []byte
}

func newQueueStreamHub(srv *Server, pollInterval time.Duration) *queueStreamHub {
	if pollInterval <= 0 {
		pollInterval = defaultQueueHubPoll
	}
	return &queueStreamHub{
		srv:          srv,
		pollInterval: pollInterval,
		subs:         make(map[chan []byte]struct{}),
		closeCh:      make(chan struct{}),
		notifyCh:     make(chan struct{}, 1),
	}
}

func (h *queueStreamHub) Close() {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		close(h.closeCh)
		for ch := range h.subs {
			delete(h.subs, ch)
			close(ch)
		}
	}
	h.mu.Unlock()
}

func (h *queueStreamHub) Notify() {
	select {
	case h.notifyCh <- struct{}{}:
	default:
	}
}

func (h *queueStreamHub) subscribe() (chan []byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) >= maxQueueStreamSubscribers {
		return nil, false
	}
	ch := make(chan []byte, 4)
	h.subs[ch] = struct{}{}
	if !h.running {
		h.running = true
		go h.runLoop()
	}
	return ch, true
}

func (h *queueStreamHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *queueStreamHub) pollAndBroadcast(force bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	snap, sig, err := h.srv.buildQueueStatusSnapshot(ctx)
	cancel()
	if err != nil {
		return
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if !force && sig == h.lastSig && len(h.lastJSON) > 0 {
		return
	}
	h.lastSig = sig
	h.lastJSON = raw
	for ch := range h.subs {
		select {
		case ch <- raw:
		default:
			// Drop stale frame if subscriber is backed up; enqueue newest frame if room.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- raw:
			default:
			}
		}
	}
}

func (h *queueStreamHub) runLoop() {
	ticker := time.NewTicker(h.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-h.closeCh:
			h.mu.Lock()
			h.running = false
			h.mu.Unlock()
			return
		case <-h.notifyCh:
			h.pollAndBroadcast(false)
		case <-ticker.C:
			h.mu.Lock()
			empty := len(h.subs) == 0 || h.closed
			if empty {
				h.running = false
				h.lastSig = ""
				h.lastJSON = nil
				h.mu.Unlock()
				return
			}
			h.mu.Unlock()
			h.pollAndBroadcast(false)
		}
	}
}

func (s *Server) notifyQueueChange() {
	s.qStatsMu.Lock()
	s.qStatsAt = time.Time{}
	s.qStatsMu.Unlock()
	if s.queueHub != nil {
		s.queueHub.Notify()
	}
}

func (s *Server) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	snap, _, err := s.buildQueueStatusSnapshot(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "queue stats temporarily unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleQueueStreamSSE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	ch, ok := s.queueHub.subscribe()
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "queue stream subscriber limit reached")
		return
	}
	defer s.queueHub.unsubscribe(ch)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Send immediate initial snapshot right away so the browser flips to LIVE on first byte.
	if initSnap, _, err := s.buildQueueStatusSnapshot(r.Context()); err == nil {
		if raw, err := json.Marshal(initSnap); err == nil {
			_, _ = fmt.Fprintf(w, "retry: 2000\nevent: queue_status\ndata: %s\n\n", raw)
			flusher.Flush()
		}
	} else {
		_, _ = fmt.Fprintf(w, "retry: 2000\n\n")
		flusher.Flush()
	}

	keepaliveDur := s.cfg.SSEKeepalive
	if keepaliveDur <= 0 {
		keepaliveDur = 15 * time.Second
	}
	keepalive := time.NewTicker(keepaliveDur)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.queueHub.closeCh:
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "event: queue_status\ndata: %s\n\n", msg)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprintf(w, "event: heartbeat\ndata: {\"ts\":%d}\n\n", s.nowFunc().UnixMilli())
			flusher.Flush()
		}
	}
}
