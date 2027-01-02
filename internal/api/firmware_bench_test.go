package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

const (
	firmwareTestURL    = "/v1/jobs/job-firmware/firmware"
	firmwareTestAPIKey = "bench-secret-key"
)

func newFirmwareFixture(t testing.TB, payload []byte) (*Server, *storage.LocalStore, string, string) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.NewLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(8)
	t.Cleanup(func() { _ = broker.Close() })
	srv, err := NewServer(Config{
		Repo:     repo,
		Broker:   broker,
		Storage:  store,
		SpoolDir: t.TempDir(),
		APIKeys:  ParseAPIKeys("bench:" + firmwareTestAPIKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	key := "blobs/firmware.merged.bin"
	putFirmwareFixture(t, repo, store, "job-firmware", key, payload)
	return srv, store, root, key
}

func putFirmwareFixture(t testing.TB, repo jobs.Repository, store *storage.LocalStore, jobID, key string, payload []byte) {
	t.Helper()
	ctx := context.Background()
	meta, err := store.Put(ctx, key, bytes.NewReader(payload), storage.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repo.CreateJob(ctx, &jobs.Job{
		JobID: jobID, OwnerID: "key:bench", FullFQBN: "esp32:esp32:esp32s3", BaseFQBN: "esp32:esp32:esp32s3",
		ArchPool: boards.PoolESP32Xtensa, SourceFiles: map[string]string{"sketch.ino": "void setup(){} void loop(){}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := repo.ClaimJob(ctx, jobID, "bench-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CompleteJob(ctx, jobID, "bench-worker", claim.LeaseToken, jobs.CompletionResult{
		ArtifactKey: key, FirmwareName: "firmware.merged.bin", FirmwareSize: meta.Size, FirmwareSHA256: meta.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
}

type firmwareBenchResponse struct {
	header http.Header
	status int
}

func TestStaleESPFlasher(t *testing.T) {
	srv, _, _, _ := newFirmwareFixture(t, []byte("fixture"))
	for _, tc := range []struct {
		dest, protocol string
		status         int
	}{
		{"empty", "", 428}, {"empty", "segments-v1", 200}, {"document", "", 200},
	} {
		req := httptest.NewRequest("GET", firmwareTestURL, nil)
		req.Header.Set("X-API-Key", firmwareTestAPIKey)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", tc.dest)
		req.Header.Set("X-ACBE-ESP-Flash", tc.protocol)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestVerifiedFirmwareDownloadBufferAndSpool(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      int
		slots     int
		wantSpool bool
	}{
		{name: "small", size: 2048},
		{name: "large", size: 1204496},
		{name: "full_flash", size: fullFirmwareBuffer},
		{name: "no_free_slot", size: 2048, slots: firmwareBufferCount, wantSpool: true},
		{name: "no_free_full_slot", size: fullFirmwareBuffer, slots: fullFirmwareSlots, wantSpool: true},
		{name: "oversize", size: fullFirmwareBuffer + 1, wantSpool: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0x9e}, tc.size)
			srv, _, root, key := newFirmwareFixture(t, payload)
			if tc.slots > 0 {
				for i := 0; i < tc.slots; i++ {
					buf := srv.takeFirmwareBuffer(int64(tc.size))
					if buf == nil {
						t.Fatal("slot unavailable before exhausting buffer pool")
					}
					defer buf.release()
				}
				if buf := srv.takeFirmwareBuffer(int64(tc.size)); buf != nil {
					buf.release()
					t.Fatal("buffer pool exceeded slot limit")
				}
			}
			if !tc.wantSpool {
				// A buffered response succeeds even without a usable spool directory.
				srv.cfg.SpoolDir = filepath.Join(srv.cfg.SpoolDir, "nonexistent")
			}
			for _, corrupt := range []bool{false, true} {
				if corrupt {
					changed := bytes.Clone(payload)
					changed[0] ^= 1
					if err := os.WriteFile(filepath.Join(root, "objects", filepath.FromSlash(key)), changed, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					w := httptest.NewRecorder()
					req := httptest.NewRequest(method, firmwareTestURL, nil)
					req.Header.Set("X-API-Key", firmwareTestAPIKey)
					srv.ServeHTTP(w, req)
					if corrupt {
						if w.Code != http.StatusBadGateway || w.Header().Get("X-Firmware-SHA256") != "" {
							t.Fatalf("%s sent success or firmware metadata for corrupt object: %d", method, w.Code)
						}
						continue
					}
					if got := w.Header().Get("Content-Length"); w.Code != http.StatusOK || got != strconv.Itoa(tc.size) {
						t.Fatalf("%s: status=%d length=%q", method, w.Code, got)
					}
					if method == http.MethodGet && !bytes.Equal(w.Body.Bytes(), payload) || method == http.MethodHead && w.Body.Len() != 0 {
						t.Fatalf("%s: unexpected body (%d bytes)", method, w.Body.Len())
					}
				}
			}
			if tc.wantSpool {
				if entries, err := os.ReadDir(srv.cfg.SpoolDir); err != nil || len(entries) != 0 {
					t.Fatalf("spool cleanup: %v (%v)", entries, err)
				}
			}
		})
	}
}

func TestVerifiedFirmwareDownloadRejectsStoredLengthMismatch(t *testing.T) {
	payload := bytes.Repeat([]byte{0x9e}, fullFirmwareBuffer)
	srv, _, root, key := newFirmwareFixture(t, payload)
	srv.cfg.SpoolDir = filepath.Join(srv.cfg.SpoolDir, "nonexistent")
	path := filepath.Join(root, "objects", filepath.FromSlash(key))
	for _, size := range []int{len(payload) - 1, len(payload) + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			if err := os.Truncate(path, int64(size)); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, firmwareTestURL, nil)
			req.Header.Set("X-API-Key", firmwareTestAPIKey)
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusBadGateway || w.Header().Get("X-Firmware-SHA256") != "" {
				t.Fatalf("expected length rejection before firmware response: status=%d", w.Code)
			}
		})
	}
}

func TestFirmwareGzipCacheStillVerifiesStoredBytes(t *testing.T) {
	t.Run("buffer", func(t *testing.T) { testFirmwareGzipCache(t, 64<<10) })
	t.Run("spool", func(t *testing.T) { testFirmwareGzipCache(t, 4<<20) })
}

func testFirmwareGzipCache(t *testing.T, size int) {
	t.Helper()
	payload := bytes.Repeat([]byte{0x9e}, size)
	srv, _, root, key := newFirmwareFixture(t, payload)

	download := func(accept string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, firmwareTestURL, nil)
		req.Header.Set("X-API-Key", firmwareTestAPIKey)
		req.Header.Set("Accept-Encoding", accept)
		srv.ServeHTTP(w, req)
		return w
	}

	first := download("gzip")
	if first.Code != http.StatusOK || first.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("first gzip response status=%d", first.Code)
	}
	if first.Header().Get("Content-Length") != "" {
		t.Fatal("first download must not use a cached encoding")
	}
	second := download("gzip")
	if second.Code != http.StatusOK || second.Header().Get("Content-Length") != "" {
		t.Fatalf("second gzip response should populate the cache: status=%d headers=%v", second.Code, second.Header())
	}
	warm := download("br, GZIP;q=0.8")
	if warm.Code != http.StatusOK || warm.Header().Get("Content-Encoding") != "gzip" ||
		warm.Header().Get("Content-Length") != strconv.Itoa(first.Body.Len()) ||
		!bytes.Equal(warm.Body.Bytes(), first.Body.Bytes()) {
		t.Fatalf("gzip cache hit: status=%d headers=%v", warm.Code, warm.Header())
	}
	gr, err := gzip.NewReader(warm.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("decoded cached firmware differs from verified input: %v", err)
	}
	for _, accept := range []string{"gzip;q=0, br", "x-gzip", "br"} {
		w := download(accept)
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" ||
			w.Header().Get("Vary") != "Accept-Encoding" || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("expected identity response for %q: status=%d headers=%v", accept, w.Code, w.Header())
		}
	}

	payload[0] ^= 1
	if err := os.WriteFile(filepath.Join(root, "objects", filepath.FromSlash(key)), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	w := download("gzip")
	if w.Code != http.StatusBadGateway || w.Header().Get("Content-Encoding") != "" ||
		w.Header().Get("X-Firmware-SHA256") != "" {
		t.Fatalf("expected integrity failure with a warm gzip cache: status=%d headers=%v", w.Code, w.Header())
	}
}

func (w *firmwareBenchResponse) Header() http.Header         { return w.header }
func (w *firmwareBenchResponse) WriteHeader(status int)      { w.status = status }
func (w *firmwareBenchResponse) Write(p []byte) (int, error) { return len(p), nil }

func BenchmarkVerifiedFirmwareDownload(b *testing.B) {
	for _, tc := range []struct {
		name   string
		size   int
		gzip   bool
		unique bool
		http   bool
	}{
		{name: "small_raw", size: 2 << 10},
		{name: "merged_raw", size: 1204496},
		{name: "merged_gzip_warm", size: 1204496, gzip: true},
		{name: "merged_gzip_unique", size: 1204496, gzip: true, unique: true},
		{name: "loopback_merged_raw", size: 1204496, http: true},
		{name: "loopback_merged_gzip_warm", size: 1204496, gzip: true, http: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			payload := bytes.Repeat([]byte{0xff}, tc.size)
			_, _ = rand.New(rand.NewSource(1)).Read(payload[:tc.size/2])
			if file := os.Getenv("ACBE_BENCH_FIRMWARE"); file != "" {
				var err error
				payload, err = os.ReadFile(file)
				if err != nil {
					b.Fatal(err)
				}
				if len(payload) < 16<<10 {
					b.Fatal("ACBE_BENCH_FIRMWARE must be large enough for gzip")
				}
			}
			srv, store, _, _ := newFirmwareFixture(b, payload)
			urls := []string{firmwareTestURL}
			if tc.unique {
				// Revisit a digest only after enough requests to evict it.
				for i := 1; i < 16; i++ {
					id := "job-firmware-" + strconv.Itoa(i)
					payload[len(payload)-1] = byte(i)
					putFirmwareFixture(b, srv.cfg.Repo, store, id, "blobs/"+id+".bin", payload)
					urls = append(urls, "/v1/jobs/"+id+"/firmware")
				}
			}
			var request func(int)
			if tc.http {
				server := httptest.NewServer(srv)
				b.Cleanup(server.Close)
				client := server.Client()
				req, err := http.NewRequest(http.MethodGet, server.URL+firmwareTestURL, nil)
				if err != nil {
					b.Fatal(err)
				}
				req.Header.Set("X-API-Key", firmwareTestAPIKey)
				encoding := "identity"
				wantEncoding := ""
				if tc.gzip {
					encoding, wantEncoding = "gzip", "gzip"
				}
				req.Header.Set("Accept-Encoding", encoding)
				request = func(int) {
					resp, err := client.Do(req)
					if err != nil {
						b.Fatal(err)
					}
					n, err := io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != wantEncoding || !tc.gzip && n != int64(len(payload)) {
						b.Fatalf("download status=%d encoding=%q size=%d copy=%v", resp.StatusCode, resp.Header.Get("Content-Encoding"), n, err)
					}
				}
			} else {
				reqs := make([]*http.Request, 0, len(urls))
				for _, path := range urls {
					req := httptest.NewRequest(http.MethodGet, path, nil)
					req.Header.Set("X-API-Key", firmwareTestAPIKey)
					if tc.gzip {
						req.Header.Set("Accept-Encoding", "gzip")
					}
					reqs = append(reqs, req)
				}
				w := &firmwareBenchResponse{header: make(http.Header)}
				request = func(i int) {
					clear(w.header)
					w.status = 0
					srv.ServeHTTP(w, reqs[i%len(reqs)])
					if w.status != http.StatusOK || tc.gzip && w.header.Get("Content-Encoding") != "gzip" {
						b.Fatalf("firmware download status=%d encoding=%q", w.status, w.header.Get("Content-Encoding"))
					}
				}
			}
			if !tc.unique {
				request(0)
				request(0)
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				request(i)
			}
		})
	}
}
