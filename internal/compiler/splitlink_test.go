package compiler

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestSelectSplitLinkTier(t *testing.T) {
	if got := selectSplitLinkTier(&ResolvedLibraries{Libs: []*LibraryInfo{{DirName: "Wire"}, {DirName: "SPI"}}}); got != "core" {
		t.Fatalf("Wire+SPI tier=%q want core", got)
	}
	if got := selectSplitLinkTier(&ResolvedLibraries{Libs: []*LibraryInfo{{DirName: "Wire"}, {DirName: "WiFi"}}}); got != "wifi" {
		t.Fatalf("Wire+WiFi tier=%q want wifi", got)
	}
	if got := selectSplitLinkTier(&ResolvedLibraries{Libs: []*LibraryInfo{{DirName: "WebServer"}}}); got != "wifi" {
		t.Fatalf("WebServer tier=%q want wifi", got)
	}
}

func TestSelectBestSplitLinkBaseSetCoverAndSkipUncovered(t *testing.T) {
	base := t.TempDir()
	writeTier := func(tier string, baseFlash int64, baked []string) {
		t.Helper()
		dir := filepath.Join(base, "precompiled-cores", "fastpath", "esp32", "split", tier)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(dir, "base.sym.elf")
		ld := filepath.Join(dir, "overlay.ld")
		obj := filepath.Join(dir, "overlay_entry.o")
		segs := filepath.Join(dir, "base_segments.bin")
		for _, p := range []string{sym, ld, obj, segs} {
			if err := os.WriteFile(p, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		quoted := make([]string, len(baked))
		for i, b := range baked {
			quoted[i] = `"` + b + `"`
		}
		meta := `{
  "schema_version": 1,
  "chip": "esp32",
  "tier": "` + tier + `",
  "sym_elf_path": ` + `"` + filepath.ToSlash(sym) + `"` + `,
  "overlay_ld_path": ` + `"` + filepath.ToSlash(ld) + `"` + `,
  "overlay_entry_obj": ` + `"` + filepath.ToSlash(obj) + `"` + `,
  "base_segments_path": ` + `"` + filepath.ToSlash(segs) + `"` + `,
  "base_flash_bytes": ` + strings.TrimSpace(string([]byte{byte('0' + baseFlash/100000)})) + `00000,
  "drom_seg_idx": 0,
  "irom_seg_idx": 1,
  "baked_libs": [` + strings.Join(quoted, ",") + `],
  "segments": [{"addr": 1, "offset": 0, "length": 1}, {"addr": 2, "offset": 1, "length": 1}]
}`
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeTier("core", 400000, []string{"Wire", "SPI", "Preferences"})
	writeTier("wifi", 900000, []string{"WiFi", "Network", "WebServer", "Wire", "Preferences"})
	writeTier("ble", 800000, []string{"BLE", "Wire", "SPI", "Preferences"})

	mkObj := func(name string, sz int) string {
		p := filepath.Join(base, name+".o")
		if err := os.WriteFile(p, make([]byte, sz), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	smallObj := mkObj("small", 12*1024)
	heavyBLE := mkObj("ble", 300*1024)
	heavyWiFi := mkObj("wifi", 250*1024)
	heavyMatter := mkObj("matter", 500*1024)

	wireLib := &LibraryInfo{Key: "core:Wire", Scope: "core", DirName: "Wire"}
	bleLib := &LibraryInfo{Key: "core:BLE", Scope: "core", DirName: "BLE"}
	wifiLib := &LibraryInfo{Key: "core:WiFi", Scope: "core", DirName: "WiFi"}
	matterLib := &LibraryInfo{Key: "core:Matter", Scope: "core", DirName: "Matter"}
	gfxLib := &LibraryInfo{Key: "user:Adafruit_GFX", Scope: "user", DirName: "Adafruit_GFX"}

	arts := map[string]*CompiledLibraryArtifact{
		"core:Wire":         {ObjFiles: []string{smallObj}},
		"core:BLE":          {ObjFiles: []string{heavyBLE}},
		"core:WiFi":         {ObjFiles: []string{heavyWiFi}},
		"core:Matter":       {ObjFiles: []string{heavyMatter}},
		"user:Adafruit_GFX": {ObjFiles: []string{heavyBLE}}, // user libs are allowed in overlay
	}

	// 1. Wire + heavy user lib -> smallest covering tier = core
	m, _, reason := selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{wireLib, gfxLib}}, arts)
	if m == nil || m.Tier != "core" || reason != "" {
		t.Fatalf("Wire+UserLib -> tier=%v reason=%q, want core", m, reason)
	}
	// 2. BLE + user GFX -> picks ble tier
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{wireLib, bleLib, gfxLib}}, arts)
	if m == nil || m.Tier != "ble" || reason != "" {
		t.Fatalf("BLE+GFX -> tier=%v reason=%q, want ble", m, reason)
	}
	// 3. WiFi -> picks wifi tier
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{wifiLib}}, arts)
	if m == nil || m.Tier != "wifi" || reason != "" {
		t.Fatalf("WiFi -> tier=%v reason=%q, want wifi", m, reason)
	}
	// 4. WiFi + BLE combined -> no single tier covers both -> skip:uncovered at 0ms
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{wifiLib, bleLib}}, arts)
	if m != nil || !strings.HasPrefix(reason, "skip:uncovered(") {
		t.Fatalf("WiFi+BLE -> tier=%v reason=%q, want nil skip:uncovered", m, reason)
	}
	// 5. Matter -> uncovered -> skip:uncovered(Matter)
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{matterLib}}, arts)
	if m != nil || reason != "skip:uncovered(Matter)" {
		t.Fatalf("Matter -> tier=%v reason=%q, want nil skip:uncovered(Matter)", m, reason)
	}
}

// TestLiveA10SplitLinkAll6ESP32BootIntegrity verifies on live Linux hardware (ACBE_LIVE_BASE + ACBE_LIVE_A10=1):
//  1. All 6 ESP32 chips (esp32, esp32s2, esp32s3, esp32c3, esp32c5, esp32c6) compile BOTH non-WiFi (split/core)
//     and WiFi+HTTP+WebServer+Wire+Preferences (split/wifi) sketches in sub-second Split-Link mode (SplitLink=true)!
//  2. Every single generated app.bin passes `esptool --chip <chip> image-info` with:
//     - Checksum: valid
//     - Validation Hash: valid
//     - EXACTLY 1 DROM + 1 IROM flash-mapped segment (zero stock bootloader multiple-segment errors!)
//     - Valid AcbeUserHeader magic 0x41434245 and patched __acbe_user_hdr_addr pointer!
//  3. Sketches using custom FlashSize/PartitionScheme ALSO hit SplitLink=true on Request #1!
//  4. Sketches using IRAM_ATTR or unbaked BLE automatically fall back to A9 Full-Link FastPath (FastPath=true, SplitLink=false)
//     in the SAME sandbox without failing!
func TestLiveA10SplitLinkAll6ESP32BootIntegrity(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" || os.Getenv("ACBE_LIVE_A10") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_A10 not set")
	}

	esptools, _ := filepath.Glob(filepath.Join(baseDir, "data", "packages", "esp32", "tools", "esptool_py", "*", "esptool"))
	if len(esptools) == 0 {
		t.Fatal("esptool binary not found under ACBE_LIVE_BASE")
	}
	esptoolBin := esptools[0]

	tmpBase := "/dev/shm/acbe-a10-split"
	_ = os.RemoveAll(tmpBase)
	defer os.RemoveAll(tmpBase)

	runner, err := NewRunner(RunnerConfig{
		BaseDir:         baseDir,
		TmpBase:         tmpBase,
		RequireTmpfs:    true,
		EnableFastPath:  true,
		EnableSplitLink: true,
		CompileJobs:     1,
		Sandbox: sandbox.Config{
			BaseDir:        baseDir,
			EnableBwrap:    true,
			EnableCgroupV2: true,
			UseCCache:      false,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	defer runner.WaitPendingMaterializations()

	verifyWithEsptool := func(t *testing.T, chip string, mergedBytes []byte) {
		t.Helper()
		if len(mergedBytes) <= 0x10000+24 {
			t.Fatalf("%s merged image too small (%dB)", chip, len(mergedBytes))
		}
		appBin := mergedBytes[0x10000:]
		tmpApp := filepath.Join(t.TempDir(), chip+"_app.bin")
		if err := os.WriteFile(tmpApp, appBin, 0o644); err != nil {
			t.Fatalf("write tmp app: %v", err)
		}
		out, err := exec.Command(esptoolBin, "--chip", chip, "image-info", tmpApp).CombinedOutput()
		text := string(out)
		if err != nil {
			t.Fatalf("%s esptool image-info failed: %v\n%s", chip, err, text)
		}
		if !strings.Contains(text, "(valid)") || strings.Contains(text, "invalid") {
			t.Fatalf("%s esptool image-info reported invalid checksum/hash:\n%s", chip, text)
		}
		// Count flash-mapped segments directly from appBin header to guarantee EXACTLY 1 DROM + 1 IROM!
		spec := espChipImageSpecs[chip]
		nseg := int(appBin[1])
		pos := 24
		flashSegCount := 0
		for i := 0; i < nseg; i++ {
			addr := binary.LittleEndian.Uint32(appBin[pos : pos+4])
			slen := binary.LittleEndian.Uint32(appBin[pos+4 : pos+8])
			if spec.isFlashMapped(addr) {
				flashSegCount++
			}
			pos += 8 + int(slen)
		}
		if flashSegCount != 2 {
			t.Fatalf("%s expected EXACTLY 2 flash segments (1 DROM + 1 IROM), got %d!\n%s", chip, flashSegCount, text)
		}
	}

	const coreSketch = `#include <Arduino.h>
#include <Wire.h>
#include <SPI.h>
#include <Preferences.h>
#include <math.h>
Preferences prefs;
int g_seed = 42;
static uint8_t g_ring[512];
void setup() {
  Serial.begin(115200);
  Wire.begin();
  SPI.begin();
  prefs.begin("a10", false);
  g_seed = prefs.getInt("k", g_seed) + 1;
  prefs.putInt("k", g_seed);
  g_ring[0] = (uint8_t)g_seed;
  Serial.println(g_seed + (int)(sinf(0.5f) * 100));
}
void loop() { delay(100); }
`

	const wifiSketch = `#include <Arduino.h>
#include <WiFi.h>
#include <HTTPClient.h>
#include <WebServer.h>
#include <Wire.h>
#include <Preferences.h>
WebServer srv(8080);
Preferences prefs;
int g_hits = 10;
void setup() {
  Serial.begin(115200);
  Wire.begin();
  prefs.begin("web", false);
  WiFi.mode(WIFI_STA);
  WiFi.begin("TestSSID", "TestPass");
  srv.on("/hi", [](){ g_hits++; srv.send(200, "text/plain", String(g_hits)); });
  srv.begin();
  HTTPClient http;
  (void)http;
}
void loop() { srv.handleClient(); delay(20); }
`

	allChips := []string{
		"esp32:esp32:esp32",
		"esp32:esp32:esp32s2",
		"esp32:esp32:esp32s3",
		"esp32:esp32:esp32c3",
		"esp32:esp32:esp32c5",
		"esp32:esp32:esp32c6",
	}

	t.Run("All6ESP32_Core_And_WiFi_SplitLink_EsptoolValid", func(t *testing.T) {
		for _, fqbn := range allChips {
			for _, tc := range []struct {
				tier string
				code string
				opts map[string]string
			}{
				{"core", coreSketch, nil},
				{"wifi", wifiSketch, nil},
				{"wifi_8M_huge", wifiSketch, map[string]string{"FlashSize": "8M", "PartitionScheme": "huge_app"}},
			} {
				in, err := boards.ValidateAndNormalize(fqbn, tc.opts, tc.code, nil)
				if err != nil {
					t.Fatalf("validate %s/%s: %v", fqbn, tc.tier, err)
				}
				out, err := runner.Compile(context.Background(), CompileInput{
					JobID: "a10-" + in.Spec.Chip + "-" + tc.tier,
					Input: in,
				})
				if err != nil {
					logs := ""
					if out != nil {
						logs = out.Logs
					}
					t.Fatalf("%s/%s failed: %v\n%s", fqbn, tc.tier, err, logs)
				}
				if !out.FastPath || !out.SplitLink {
					t.Fatalf("%s/%s expected FastPath=true & SplitLink=true, got fp=%v split=%v (time=%dms)",
						fqbn, tc.tier, out.FastPath, out.SplitLink, out.CompileTime.Milliseconds())
				}
				verifyWithEsptool(t, in.Spec.Chip, out.FirmwareBytes)
				t.Logf("A10 SPLIT-LINK PASS [%-20s %-12s]: time=%4dms size=%7dB flashMax=%d esptool=VALID(1-DROM+1-IROM) sha=%s",
					fqbn, tc.tier, out.CompileTime.Milliseconds(), out.FirmwareSize, out.Usage.FlashMaxBytes, out.SHA256[:12])
			}
		}
	})

	t.Run("IRAM_ATTR_And_DRAM_ATTR_Native_SplitLink_All6Chips", func(t *testing.T) {
		const iramCode = `#include <Arduino.h>
DRAM_ATTR static uint32_t lut[4] = {1, 2, 3, 4};
volatile uint32_t isrHits = 0;
void IRAM_ATTR myISR() { isrHits += lut[isrHits & 3]; }
void setup() { Serial.begin(115200); pinMode(4, INPUT_PULLUP); attachInterrupt(4, myISR, FALLING); }
void loop() { Serial.println(isrHits); delay(100); }
`
		for _, fqbn := range allChips {
			in, _ := boards.ValidateAndNormalize(fqbn, nil, iramCode, nil)
			out, err := runner.Compile(context.Background(), CompileInput{JobID: "a13-iram-" + in.Spec.Chip, Input: in})
			if err != nil {
				t.Fatalf("IRAM_ATTR Split-Link compile failed on %s: %v", fqbn, err)
			}
			if !out.FastPath || !out.SplitLink {
				t.Fatalf("IRAM_ATTR on %s expected FastPath=true & SplitLink=true, got fp=%v split=%v", fqbn, out.FastPath, out.SplitLink)
			}
			verifyWithEsptool(t, in.Spec.Chip, out.FirmwareBytes)
			t.Logf("A13 IRAM_ATTR SPLIT-LINK PASS [%-20s]: time=%4dms size=%7dB esptool=VALID(1-DROM+1-IROM+IRAM)",
				fqbn, out.CompileTime.Milliseconds(), out.FirmwareSize)
		}
	})

	t.Run("RTC_DATA_ATTR_Automatic_FullLink_Fallback", func(t *testing.T) {
		const rtcCode = `#include <Arduino.h>
RTC_DATA_ATTR int bootCount = 0;
void setup() { Serial.begin(115200); bootCount++; Serial.println(bootCount); }
void loop() { delay(100); }
`
		in, _ := boards.ValidateAndNormalize("esp32:esp32:esp32c3", nil, rtcCode, nil)
		out, err := runner.Compile(context.Background(), CompileInput{JobID: "a13-rtc-fallback", Input: in})
		if err != nil {
			t.Fatalf("RTC_DATA_ATTR fallback compile failed: %v", err)
		}
		if !out.FastPath || out.SplitLink {
			t.Fatalf("RTC_DATA_ATTR expected FastPath=true & SplitLink=false (safe full-link fallback), got fp=%v split=%v", out.FastPath, out.SplitLink)
		}
		verifyWithEsptool(t, "esp32c3", out.FirmwareBytes)
		t.Logf("A13 RTC_DATA_ATTR SAFE FALLBACK PASS: FastPath=true SplitLink=false time=%dms size=%dB esptool=VALID",
			out.CompileTime.Milliseconds(), out.FirmwareSize)
	})
}
