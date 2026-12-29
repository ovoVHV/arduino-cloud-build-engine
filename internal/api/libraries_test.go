package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestBoardsSchemaAndLibrariesEndpoint(t *testing.T) {
	libRoot := t.TempDir()
	// Create two synthetic Arduino libraries
	ajDir := filepath.Join(libRoot, "ArduinoJson", "src")
	if err := os.MkdirAll(ajDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(libRoot, "ArduinoJson", "library.properties"), []byte("name=ArduinoJson\nversion=7.4.3\nauthor=Benoit Blanchon\nsentence=JSON library\narchitectures=*\nincludes=ArduinoJson.h\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ajDir, "ArduinoJson.h"), []byte("#pragma once\n"), 0o644)

	dhtDir := filepath.Join(libRoot, "DHT_sensor_library")
	if err := os.MkdirAll(dhtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dhtDir, "library.properties"), []byte("name=DHT sensor library\nversion=1.4.7\narchitectures=*\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dhtDir, "DHT.h"), []byte("#pragma once\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dhtDir, "DHT_U.h"), []byte("#pragma once\n"), 0o644)

	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Repo:         jobs.NewMemoryRepository(),
		Broker:       queue.NewMemoryBroker(16),
		Storage:      store,
		LibrariesDir: libRoot,
		WebHandler:   http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("WEB_UI_OK")) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Verify GET /v1/boards returns 7 boards with options + presets for ESP32s
	respB, err := http.Get(ts.URL + "/v1/boards")
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/boards failed: %v %v", respB, err)
	}
	defer respB.Body.Close()
	var boardsPayload struct {
		Boards []struct {
			BaseFQBN    string `json:"base_fqbn"`
			DisplayName string `json:"display_name"`
			Options     []any  `json:"options"`
			Presets     []any  `json:"presets"`
		} `json:"boards"`
	}
	if err := json.NewDecoder(respB.Body).Decode(&boardsPayload); err != nil {
		t.Fatal(err)
	}
	if len(boardsPayload.Boards) != 9 {
		t.Fatalf("expected 9 boards, got %d", len(boardsPayload.Boards))
	}
	for _, b := range boardsPayload.Boards {
		if b.DisplayName == "" {
			t.Errorf("board %s missing display_name", b.BaseFQBN)
		}
		if b.BaseFQBN == "esp32:esp32:esp32s3" && (len(b.Options) < 10 || len(b.Presets) < 3) {
			t.Errorf("esp32s3 missing expected options/presets: opts=%d presets=%d", len(b.Options), len(b.Presets))
		}
	}

	// 2. Verify GET /v1/libraries returns parsed headers
	respL, err := http.Get(ts.URL + "/v1/libraries")
	if err != nil || respL.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/libraries failed: %v %v", respL, err)
	}
	defer respL.Body.Close()
	var libPayload struct {
		Count     int           `json:"count"`
		Libraries []LibraryInfo `json:"libraries"`
	}
	if err := json.NewDecoder(respL.Body).Decode(&libPayload); err != nil {
		t.Fatal(err)
	}
	if libPayload.Count != 2 || len(libPayload.Libraries) != 2 {
		t.Fatalf("expected 2 libraries, got %+v", libPayload)
	}
	if libPayload.Libraries[0].Header != "ArduinoJson.h" || libPayload.Libraries[1].Header != "DHT.h" {
		t.Fatalf("unexpected library headers: %+v", libPayload.Libraries)
	}

	// 3. Verify unknown /v1/ route returns JSON 404 (not Web UI HTML)
	resp404, err := http.Get(ts.URL + "/v1/does-not-exist")
	if err != nil || resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown /v1/ route, got %v %v", resp404, err)
	}
	resp404.Body.Close()

	// 4. Verify root / serves WebHandler
	respWeb, err := http.Get(ts.URL + "/")
	if err != nil || respWeb.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %v %v", respWeb, err)
	}
	respWeb.Body.Close()
}

func TestDetectPrimaryHeaderPrefersCanonicalEntrypoints(t *testing.T) {
	libRoot := t.TempDir()

	// 1. U8g2: must pick U8g2lib.h instead of alphabetically earlier MUIU8g2.h
	u8Src := filepath.Join(libRoot, "U8g2", "src")
	if err := os.MkdirAll(u8Src, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(libRoot, "U8g2", "library.properties"), []byte("name=U8g2\nversion=2.36.19\n"), 0o644)
	for _, h := range []string{"MUIU8g2.h", "U8g2lib.h", "U8x8lib.h"} {
		_ = os.WriteFile(filepath.Join(u8Src, h), []byte("#pragma once\n"), 0o644)
	}

	// 2. ModbusRTUComm: includes lists dependency ModbusADU.h first, must prefer own ModbusRTUComm.h
	mSrc := filepath.Join(libRoot, "ModbusRTUComm", "src")
	if err := os.MkdirAll(mSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(libRoot, "ModbusRTUComm", "library.properties"), []byte("name=ModbusRTUComm\nincludes=ModbusADU.h, ModbusRTUComm.h\n"), 0o644)
	_ = os.WriteFile(filepath.Join(mSrc, "ModbusRTUComm.h"), []byte("#pragma once\n"), 0o644)

	// 3. Adafruit MCP23017 Arduino Library: must prefer Adafruit_MCP23X17.h over Adafruit_MCP23X08.h
	mcpSrc := filepath.Join(libRoot, "Adafruit_MCP23017_Arduino_Library", "src")
	if err := os.MkdirAll(mcpSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(libRoot, "Adafruit_MCP23017_Arduino_Library", "library.properties"), []byte("name=Adafruit MCP23017 Arduino Library\n"), 0o644)
	for _, h := range []string{"Adafruit_MCP23X08.h", "Adafruit_MCP23X17.h", "Adafruit_MCP23XXX.h"} {
		_ = os.WriteFile(filepath.Join(mcpSrc, h), []byte("#pragma once\n"), 0o644)
	}

	// 4. modbus-esp8266: must keep concise Modbus.h instead of platform-specific ModbusIP_ESP8266.h
	mbSrc := filepath.Join(libRoot, "modbus-esp8266", "src")
	if err := os.MkdirAll(mbSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(libRoot, "modbus-esp8266", "library.properties"), []byte("name=modbus-esp8266\n"), 0o644)
	for _, h := range []string{"Modbus.h", "ModbusIP_ESP8266.h", "ModbusRTU.h"} {
		_ = os.WriteFile(filepath.Join(mbSrc, h), []byte("#pragma once\n"), 0o644)
	}

	// 5. ESP32-BLE-Gamepad: must prefer BleGamepad.h over shorter BleSInput.h / BleXInput.h
	bgDir := filepath.Join(libRoot, "ESP32-BLE-Gamepad")
	if err := os.MkdirAll(bgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(bgDir, "library.properties"), []byte("name=ESP32-BLE-Gamepad\nversion=0.9.1\narchitectures=esp32\n"), 0o644)
	for _, h := range []string{"BleConnectionStatus.h", "BleGamepad.h", "BleSInput.h", "BleXInput.h"} {
		_ = os.WriteFile(filepath.Join(bgDir, h), []byte("#pragma once\n"), 0o644)
	}

	libs := scanLibrariesDir(libRoot)
	got := map[string]string{}
	for _, l := range libs {
		got[l.Name] = l.Header
	}
	want := map[string]string{
		"U8g2":                              "U8g2lib.h",
		"ModbusRTUComm":                     "ModbusRTUComm.h",
		"Adafruit MCP23017 Arduino Library": "Adafruit_MCP23X17.h",
		"modbus-esp8266":                    "Modbus.h",
		"ESP32-BLE-Gamepad":                 "BleGamepad.h",
	}
	for name, wantHdr := range want {
		if got[name] != wantHdr {
			t.Errorf("library %q: got header %q, want %q", name, got[name], wantHdr)
		}
	}
}
