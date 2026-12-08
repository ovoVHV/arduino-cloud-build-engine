package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

const (
	firmwareBufferCount = 8
	fullFirmwareSlots   = 4
	smallFirmwareBuffer = 16 << 10
	largeFirmwareBuffer = 2 << 20
	fullFirmwareBuffer  = 4 << 20
	firmwareGzipEntries = 8
	maxCachedGzipBytes  = 1 << 20
)

var firmwareGzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// Slots are reserved until the response ends. Reuse the last released buffer first.
type firmwareBufferPool struct {
	mu   sync.Mutex
	data [firmwareBufferCount][]byte
	used int
}

func (p *firmwareBufferPool) take(limit int) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used == limit {
		return nil, false
	}
	data := p.data[p.used]
	p.data[p.used] = nil
	p.used++
	return data, true
}

type firmwareBuffer struct {
	data []byte
	size int
	pool *firmwareBufferPool
}

func (s *Server) takeFirmwareBuffer(size int64) *firmwareBuffer {
	if size <= 0 || size > fullFirmwareBuffer {
		return nil
	}
	pool, capacity := &s.firmwareSmallBuffers, smallFirmwareBuffer
	limit := firmwareBufferCount
	switch {
	case size > largeFirmwareBuffer:
		pool, capacity, limit = &s.firmwareFullBuffers, fullFirmwareBuffer, fullFirmwareSlots
	case size > smallFirmwareBuffer:
		pool, capacity = &s.firmwareLargeBuffers, largeFirmwareBuffer
	}
	data, ok := pool.take(limit)
	if !ok {
		return nil
	}
	if data == nil {
		data = make([]byte, 0, capacity)
	}
	return &firmwareBuffer{data: data[:0], size: int(size), pool: pool}
}

func (b *firmwareBuffer) Write(p []byte) (int, error) {
	if len(p) > b.size-len(b.data) {
		return 0, storage.ErrCorruptObject
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *firmwareBuffer) ReadFrom(r io.Reader) (int64, error) {
	start := len(b.data)
	n, err := io.ReadFull(r, b.data[start:b.size])
	b.data = b.data[:start+n]
	if err != nil {
		return int64(n), err
	}
	// The verifying reader checks the digest and exact size when it reaches EOF.
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
		if err == nil {
			err = storage.ErrCorruptObject
		}
		return int64(n), err
	}
	return int64(n), nil
}

func (b *firmwareBuffer) release() {
	p := b.pool
	p.mu.Lock()
	p.used--
	p.data[p.used] = b.data[:0]
	p.mu.Unlock()
}

type firmwareGzipEntry struct {
	sha  string
	data []byte
}

type firmwareGzipCache struct {
	mu       sync.RWMutex
	entries  [firmwareGzipEntries]firmwareGzipEntry
	next     int
	seen     [firmwareGzipEntries]string
	nextSeen int
}

func (c *firmwareGzipCache) copyTo(sha string, dst *firmwareBuffer) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, entry := range c.entries {
		if entry.sha == sha {
			_, err := dst.Write(entry.data)
			return err == nil
		}
	}
	return false
}

// Skip allocating a cache entry for a firmware requested only once.
func (c *firmwareGzipCache) shouldCapture(sha string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		if entry.sha == sha {
			return false
		}
	}
	for _, seen := range c.seen {
		if seen == sha {
			return true
		}
	}
	c.seen[c.nextSeen] = sha
	c.nextSeen = (c.nextSeen + 1) % len(c.seen)
	return false
}

func (c *firmwareGzipCache) insert(sha string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		if entry.sha == sha {
			return
		}
	}
	c.entries[c.next] = firmwareGzipEntry{sha: sha, data: data}
	c.next = (c.next + 1) % len(c.entries)
}

// Capture the compressed representation while streaming it to the client.
type firmwareGzipCapture struct {
	data  []byte
	limit int
}

func (c *firmwareGzipCapture) Write(p []byte) (int, error) {
	size := len(c.data) + len(p)
	if size > c.limit {
		c.limit = 0
		c.data = nil
		return len(p), nil
	}
	if size > cap(c.data) {
		next := make([]byte, len(c.data), min(c.limit, max(size, 2*cap(c.data))))
		copy(next, c.data)
		c.data = next
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

func acceptsFirmwareGzip(h http.Header) bool {
	for _, value := range h.Values("Accept-Encoding") {
		for _, encoding := range strings.Split(value, ",") {
			name, params, hasParams := strings.Cut(encoding, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			if !hasParams {
				return true
			}
			key, value, ok := strings.Cut(params, "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err == nil && q > 0 && q <= 1 {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) writeFirmwareGzip(w http.ResponseWriter, src io.Reader, sha string, cached []byte, captureLimit int) {
	w.Header().Set("Content-Encoding", "gzip")
	if cached != nil {
		w.Header().Set("Content-Length", strconv.Itoa(len(cached)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cached)
		return
	}
	w.WriteHeader(http.StatusOK)

	var dst io.Writer = w
	var snapshot *firmwareGzipCapture
	if captureLimit > 0 {
		snapshot = &firmwareGzipCapture{limit: captureLimit}
		dst = io.MultiWriter(w, snapshot)
	}
	gz := firmwareGzipWriters.Get().(*gzip.Writer)
	gz.Reset(dst)
	_, copyErr := io.Copy(gz, src)
	closeErr := gz.Close()
	gz.Reset(io.Discard)
	firmwareGzipWriters.Put(gz)
	if snapshot != nil && snapshot.data != nil && copyErr == nil && closeErr == nil {
		s.firmwareGzipCache.insert(sha, snapshot.data)
	}
}
