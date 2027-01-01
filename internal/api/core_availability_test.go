package api

import (
	"context"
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

type offlineCore struct{ *queue.MemoryBroker }

func (b offlineCore) CoreOffline(_ context.Context, pool boards.ArchPool, core string) bool {
	return pool == boards.PoolESP32Xtensa && core == "4.0.0"
}

func TestOfflineCoreDoesNotStrandJobs(t *testing.T) {
	repo := jobs.NewMemoryRepository()
	broker := offlineCore{queue.NewMemoryBroker(8)}
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cores, _ := boards.ParseESP32CoreVersions("4.0.0,3.3.13")
	srv, err := NewServer(Config{Repo: repo, Broker: broker, Storage: store, ESP32CoreVersions: cores, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		suffix string
		status int
	}{
		{"", 503}, {`,"core_version":"3.3.13"`, 202},
	} {
		req := httptest.NewRequest("POST", "/v1/jobs", strings.NewReader(`{"fqbn":"esp32:esp32:esp32s3","code":"void setup(){} void loop(){}"`+tc.suffix+"}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		if w.Code == http.StatusServiceUnavailable {
			entries, err := repo.ListPendingOutbox(context.Background(), time.Now().Add(time.Minute), 100)
			if err != nil || len(entries) != 0 || w.Header().Get("Retry-After") == "" {
				t.Fatal("offline core queued", err)
			}
		}
	}
}
