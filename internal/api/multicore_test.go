package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestMultiCoreBoardSchemaValidationAndIdempotencyIsolation(t *testing.T) {
	cores, err := boards.ParseESP32CoreVersions("3.3.13,4.0.0")
	if err != nil {
		t.Fatalf("ParseESP32CoreVersions: %v", err)
	}
	repo := jobs.NewMemoryRepository()
	broker := queue.NewMemoryBroker(32)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:              repo,
		Broker:            broker,
		Storage:           store,
		SessionSecret:     "multicore-secret-0123456789abcdef",
		ESP32CoreVersions: cores,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	client := newTestCookieClient(t)

	// 1. /v1/boards exposes core_versions on ESP32 and omits on AVR.
	resp, err := client.Get(ts.URL + "/v1/boards")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/boards failed: status=%v err=%v", resp.StatusCode, err)
	}
	var bDoc struct {
		Boards []struct {
			BaseFQBN           string              `json:"base_fqbn"`
			DefaultCoreVersion string              `json:"default_core_version"`
			CoreVersions       []boards.CoreOption `json:"core_versions"`
		} `json:"boards"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&bDoc)
	_ = resp.Body.Close()

	seenESP, seenAVR := false, false
	for _, b := range bDoc.Boards {
		if b.BaseFQBN == "esp32:esp32:esp32" {
			seenESP = true
			if b.DefaultCoreVersion != "3.3.13" || len(b.CoreVersions) != 2 {
				t.Fatalf("unexpected ESP32 core schema: default=%q cores=%+v", b.DefaultCoreVersion, b.CoreVersions)
			}
		}
		if b.BaseFQBN == "arduino:avr:uno" {
			seenAVR = true
			if b.DefaultCoreVersion != "" || len(b.CoreVersions) != 0 {
				t.Fatalf("AVR board should not expose ESP32 core_versions: %+v", b)
			}
		}
	}
	if !seenESP || !seenAVR {
		t.Fatalf("missing expected boards seenESP=%v seenAVR=%v", seenESP, seenAVR)
	}

	post := func(payload, idemp string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/jobs", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if idemp != "" {
			req.Header.Set("Idempotency-Key", idemp)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&doc)
		_ = r.Body.Close()
		return r, doc
	}

	// 2. Empty core_version on ESP32 defaults to 3.3.13.
	rDef, dDef := post(`{"fqbn":"esp32:esp32:esp32","code":"void setup(){} void loop(){}"}`, "k-core-1")
	if rDef.StatusCode != http.StatusAccepted || dDef["core_version"] != "3.3.13" {
		t.Fatalf("expected default core_version=3.3.13, got status=%d doc=%v", rDef.StatusCode, dDef)
	}

	// 3. Reusing the same Idempotency-Key with core_version=4.0.0 MUST return 409 Conflict!
	rConf, dConf := post(`{"fqbn":"esp32:esp32:esp32","core_version":"4.0.0","code":"void setup(){} void loop(){}"}`, "k-core-1")
	if rConf.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when core_version differs under same Idempotency-Key, got %d (%v)", rConf.StatusCode, dConf)
	}

	// 4. Explicit core_version=4.0.0 with new key succeeds.
	r4, d4 := post(`{"fqbn":"esp32:esp32:esp32","core_version":"4.0.0","code":"void setup(){} void loop(){}"}`, "k-core-2")
	if r4.StatusCode != http.StatusAccepted || d4["core_version"] != "4.0.0" {
		t.Fatalf("expected core_version=4.0.0, got status=%d doc=%v", r4.StatusCode, d4)
	}

	// 5. Unknown core_version returns 400 Bad Request.
	rBad, _ := post(`{"fqbn":"esp32:esp32:esp32","core_version":"9.9.9","code":"void setup(){} void loop(){}"}`, "")
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown ESP32 core_version, got %d", rBad.StatusCode)
	}
	rBadAVR, _ := post(`{"fqbn":"arduino:avr:uno","core_version":"4.0.0","code":"void setup(){} void loop(){}"}`, "")
	if rBadAVR.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported AVR core_version, got %d", rBadAVR.StatusCode)
	}
}
