package sandbox

import (
	"bytes"
	"sync"
)

const (
	DefaultMaxLogBytes  = 256 * 1024 // 256 KiB hard RAM cap per compile job
	DefaultMaxLineBytes = 4096       // 4 KiB cap per streamed log line
)

// BoundedLogWriter is a thread-safe io.Writer that strictly bounds retained
// compiler output in memory while optionally emitting lines in real time.
// Unlike bytes.Buffer, pathological multi-gigabyte compiler error floods cannot
// exhaust Worker RAM.
type BoundedLogWriter struct {
	mu           sync.Mutex
	maxBytes     int
	maxLineBytes int
	onLine       func(string)

	buf        bytes.Buffer
	lineBuf    []byte
	totalBytes int64
	truncated  bool
}

// NewBoundedLogWriter creates a BoundedLogWriter with strict memory bounds.
func NewBoundedLogWriter(maxBytes int, onLine func(string)) *BoundedLogWriter {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}
	return &BoundedLogWriter{
		maxBytes:     maxBytes,
		maxLineBytes: DefaultMaxLineBytes,
		onLine:       onLine,
	}
}

func (w *BoundedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n := len(p)
	w.totalBytes += int64(n)

	// Retain up to maxBytes in memory.
	remaining := w.maxBytes - w.buf.Len()
	if remaining > 0 {
		if n <= remaining {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:remaining])
			w.truncated = true
		}
	} else if n > 0 {
		w.truncated = true
	}

	// Stream complete lines if callback is registered (each line strictly capped).
	if w.onLine != nil {
		for _, b := range p {
			if b == '\n' {
				line := string(w.lineBuf)
				w.lineBuf = w.lineBuf[:0]
				w.onLine(line)
				continue
			}
			if b == '\r' {
				continue
			}
			if len(w.lineBuf) < w.maxLineBytes {
				w.lineBuf = append(w.lineBuf, b)
			}
		}
	}

	return n, nil
}

// FlushLine emits any trailing partial line when the subprocess exits.
func (w *BoundedLogWriter) FlushLine() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.onLine != nil && len(w.lineBuf) > 0 {
		line := string(w.lineBuf)
		w.lineBuf = w.lineBuf[:0]
		w.onLine(line)
	}
}

func (w *BoundedLogWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.truncated {
		return w.buf.String() + "\n... [output truncated at memory cap] ..."
	}
	return w.buf.String()
}

func (w *BoundedLogWriter) TotalBytes() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.totalBytes
}

func (w *BoundedLogWriter) Truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.truncated
}
