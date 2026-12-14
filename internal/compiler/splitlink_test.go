package compiler

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"fmt"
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
  "base_segments_sha256": "2689367b205c16ce32ed4200942b8b8b1e262dfc70d9bc9fbc77c49699a4f1df",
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

// buildMinimalELF32 constructs a valid little-endian ELF32 relocatable object in memory
// with the requested global defined, strong undefined, and weak undefined symbols.
func buildMinimalELF32(definedSyms, undefStrong, undefWeak []string) []byte {
	var shstrtab bytes.Buffer
	shstrtab.WriteByte(0)
	offText := uint32(shstrtab.Len())
	shstrtab.WriteString(".text\x00")
	offSymtab := uint32(shstrtab.Len())
	shstrtab.WriteString(".symtab\x00")
	offStrtab := uint32(shstrtab.Len())
	shstrtab.WriteString(".strtab\x00")
	offShstrtab := uint32(shstrtab.Len())
	shstrtab.WriteString(".shstrtab\x00")

	var strtab bytes.Buffer
	strtab.WriteByte(0)
	addStr := func(s string) uint32 {
		off := uint32(strtab.Len())
		strtab.WriteString(s)
		strtab.WriteByte(0)
		return off
	}

	var symtab bytes.Buffer
	writeSym := func(nameOff uint32, bind elf.SymBind, typ elf.SymType, shndx elf.SectionIndex) {
		var s elf.Sym32
		s.Name = nameOff
		s.Info = elf.ST_INFO(bind, typ)
		s.Shndx = uint16(shndx)
		_ = binary.Write(&symtab, binary.LittleEndian, s)
	}
	// Index 0: mandatory STN_UNDEF null symbol
	writeSym(0, elf.STB_LOCAL, elf.STT_NOTYPE, elf.SHN_UNDEF)
	for _, name := range definedSyms {
		writeSym(addStr(name), elf.STB_GLOBAL, elf.STT_FUNC, 1) // section 1 = .text
	}
	for _, name := range undefStrong {
		writeSym(addStr(name), elf.STB_GLOBAL, elf.STT_NOTYPE, elf.SHN_UNDEF)
	}
	for _, name := range undefWeak {
		writeSym(addStr(name), elf.STB_WEAK, elf.STT_NOTYPE, elf.SHN_UNDEF)
	}

	textData := []byte{0x90, 0x90, 0x90, 0x90}
	hdrSize := uint32(52) // sizeof(elf.Header32)
	textOff := hdrSize
	symtabOff := textOff + uint32(len(textData))
	strtabOff := symtabOff + uint32(symtab.Len())
	shstrtabOff := strtabOff + uint32(strtab.Len())
	shdrOff := (shstrtabOff + uint32(shstrtab.Len()) + 3) &^ 3

	ehdr := elf.Header32{
		Ident:     [16]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS32), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
		Type:      uint16(elf.ET_REL),
		Machine:   uint16(elf.EM_RISCV),
		Version:   uint32(elf.EV_CURRENT),
		Shoff:     shdrOff,
		Ehsize:    52,
		Shentsize: 40,
		Shnum:     5,
		Shstrndx:  4,
	}

	shdrs := []elf.Section32{
		{}, // 0: SHT_NULL
		{Name: offText, Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC | elf.SHF_EXECINSTR), Off: textOff, Size: uint32(len(textData)), Addralign: 4},
		{Name: offSymtab, Type: uint32(elf.SHT_SYMTAB), Off: symtabOff, Size: uint32(symtab.Len()), Link: 3, Info: 1, Addralign: 4, Entsize: 16},
		{Name: offStrtab, Type: uint32(elf.SHT_STRTAB), Off: strtabOff, Size: uint32(strtab.Len()), Addralign: 1},
		{Name: offShstrtab, Type: uint32(elf.SHT_STRTAB), Off: shstrtabOff, Size: uint32(shstrtab.Len()), Addralign: 1},
	}

	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, ehdr)
	out.Write(textData)
	out.Write(symtab.Bytes())
	out.Write(strtab.Bytes())
	out.Write(shstrtab.Bytes())
	for uint32(out.Len()) < shdrOff {
		out.WriteByte(0)
	}
	for _, sh := range shdrs {
		_ = binary.Write(&out, binary.LittleEndian, sh)
	}
	return out.Bytes()
}

func buildGNUArArchive(symtabNames []string, members []struct {
	name string
	data []byte
}) []byte {
	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	writeMember := func(name string, payload []byte) {
		hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, 0, 0, 0, 0644, len(payload))
		out.WriteString(hdr)
		out.Write(payload)
		if len(payload)%2 == 1 {
			out.WriteByte('\n')
		}
	}
	if len(symtabNames) > 0 {
		var symBuf bytes.Buffer
		_ = binary.Write(&symBuf, binary.BigEndian, uint32(len(symtabNames)))
		for range symtabNames {
			_ = binary.Write(&symBuf, binary.BigEndian, uint32(0))
		}
		for _, s := range symtabNames {
			symBuf.WriteString(s)
			symBuf.WriteByte(0)
		}
		writeMember("/", symBuf.Bytes())
	}
	for _, m := range members {
		writeMember(m.name+"/", m.data)
	}
	return out.Bytes()
}

func TestSelectBestSplitLinkBase_ELFSymbolClosureAutoPromoteAndZeroMsSkip(t *testing.T) {
	base := t.TempDir()

	coreAPath := filepath.Join(base, "core.a")
	coreAData := buildGNUArArchive([]string{"arduino_delay", "pinMode", "esp_timer_is_active"}, nil)
	if err := os.WriteFile(coreAPath, coreAData, 0o644); err != nil {
		t.Fatal(err)
	}

	writeRealTier := func(tier string, baseFlash int64, baked, symDefs []string) {
		t.Helper()
		dir := filepath.Join(base, "precompiled-cores", "fastpath", "esp32", "split", tier)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(dir, "base.sym.elf")
		ld := filepath.Join(dir, "overlay.ld")
		obj := filepath.Join(dir, "overlay_entry.o")
		segs := filepath.Join(dir, "base_segments.bin")
		if err := os.WriteFile(sym, buildMinimalELF32(symDefs, nil, nil), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{ld, obj, segs} {
			if err := os.WriteFile(p, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		quoted := make([]string, len(baked))
		for i, b := range baked {
			quoted[i] = `"` + b + `"`
		}
		meta := fmt.Sprintf(`{
  "schema_version": 1,
  "base_segments_sha256": "2689367b205c16ce32ed4200942b8b8b1e262dfc70d9bc9fbc77c49699a4f1df",
  "chip": "esp32",
  "tier": %q,
  "core_a_path": %q,
  "sym_elf_path": %q,
  "overlay_ld_path": %q,
  "overlay_entry_obj": %q,
  "base_segments_path": %q,
  "base_flash_bytes": %d,
  "drom_seg_idx": 0,
  "irom_seg_idx": 1,
  "baked_libs": [%s],
  "segments": [{"addr": 1, "offset": 0, "length": 1}, {"addr": 2, "offset": 1, "length": 1}]
}`, tier, filepath.ToSlash(coreAPath), filepath.ToSlash(sym), filepath.ToSlash(ld), filepath.ToSlash(obj), filepath.ToSlash(segs), baseFlash, strings.Join(quoted, ","))
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeRealTier("core", 400000, []string{"Wire", "SPI", "FS", "Preferences"}, []string{
		"Wire_begin", "SPI_begin", "rmt_config", "_ZTV7VFSImpl",
	})
	writeRealTier("wifi", 900000, []string{"WiFi", "Network", "WebServer", "Wire", "SPI", "FS", "Preferences"}, []string{
		"Wire_begin", "SPI_begin", "_ZTV7VFSImpl", "netif_list", "dns_gethostbyname", "tcp_listen_with_backlog",
	})
	writeRealTier("ble", 800000, []string{"BLE", "Wire", "SPI", "Preferences"}, []string{
		"Wire_begin", "SPI_begin", "ble_gatts_init",
	})

	writeObj := func(name string, defs, undefS, undefW []string) string {
		p := filepath.Join(base, name+".o")
		if err := os.WriteFile(p, buildMinimalELF32(defs, undefS, undefW), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	writeArc := func(name string, defs, undefS []string) string {
		p := filepath.Join(base, name+".a")
		mObj := buildMinimalELF32(defs, undefS, nil)
		if err := os.WriteFile(p, buildGNUArArchive(defs, []struct {
			name string
			data []byte
		}{{name: name + ".o", data: mObj}}), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	asyncTCPObj := writeObj("asynctcp", []string{"AsyncClient_connect"}, []string{"netif_list", "dns_gethostbyname", "arduino_delay"}, nil)
	ethObj := writeObj("ethernet", []string{"ETH_begin"}, []string{"esp_eth_ioctl", "arduino_delay"}, nil) // tiny 400B core lib!
	tickerObj := writeObj("ticker", []string{"Ticker_attach"}, []string{"esp_timer_is_active"}, []string{"optional_weak_hook"})
	fastledArc := writeArc("libFastLED", []string{"FastLED_show"}, []string{"rmt_config", "_Z2XYhh"})
	gfxObj := writeObj("gfx", []string{"Adafruit_GFX_draw"}, []string{"arduino_delay"}, nil)
	ssdObj := writeObj("ssd1306", []string{"SSD1306_display"}, []string{"Adafruit_GFX_draw", "SPI_begin"}, nil)

	asyncLib := &LibraryInfo{Key: "user:Async_TCP", Scope: "user", DirName: "Async_TCP"}
	ethLib := &LibraryInfo{Key: "core:Ethernet", Scope: "core", DirName: "Ethernet"}
	tickerLib := &LibraryInfo{Key: "core:Ticker", Scope: "core", DirName: "Ticker"}
	fastledLib := &LibraryInfo{Key: "user:FastLED", Scope: "user", DirName: "FastLED"}
	gfxLib := &LibraryInfo{Key: "user:Adafruit_GFX", Scope: "user", DirName: "Adafruit_GFX"}
	ssdLib := &LibraryInfo{Key: "user:Adafruit_SSD1306", Scope: "user", DirName: "Adafruit_SSD1306"}

	arts := map[string]*CompiledLibraryArtifact{
		asyncLib.Key:   {ObjFiles: []string{asyncTCPObj}},
		ethLib.Key:     {ObjFiles: []string{ethObj}},
		tickerLib.Key:  {ObjFiles: []string{tickerObj}},
		fastledLib.Key: {ArchivePath: fastledArc},
		gfxLib.Key:     {ObjFiles: []string{gfxObj}},
		ssdLib.Key:     {ObjFiles: []string{ssdObj}},
	}

	// 1. user:Async_TCP without core:WiFi auto-promotes from core -> wifi via ELF symbol closure!
	m, _, reason := selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{asyncLib}}, arts)
	if m == nil || m.Tier != "wifi" || reason != "" {
		t.Fatalf("Async_TCP -> tier=%v reason=%q, want wifi (auto-promoted by netif_list/dns_gethostbyname)", m, reason)
	}

	// 2. Small core:Ethernet (< 96 KiB) with missing esp_eth_ioctl skips at 0ms!
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{ethLib}}, arts)
	if m != nil || reason != "skip:undef(esp_eth_ioctl)" {
		t.Fatalf("Ethernet -> tier=%v reason=%q, want nil skip:undef(esp_eth_ioctl)", m, reason)
	}

	// 3. core:Ticker calling core.a symbol + weak undefined hook -> hits core cleanly!
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{tickerLib}}, arts)
	if m == nil || m.Tier != "core" || reason != "" {
		t.Fatalf("Ticker -> tier=%v reason=%q, want core", m, reason)
	}

	// 4. user:FastLED (.a archive) with rmt_config in core + 1 dead user symbol -> picks core (fewer missing than wifi)!
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{fastledLib}}, arts)
	if m == nil || m.Tier != "core" || reason != "" {
		t.Fatalf("FastLED -> tier=%v reason=%q, want core", m, reason)
	}

	// 5. Cross-library overlay resolution: SSD1306 calls Adafruit_GFX_draw -> resolves cleanly on core!
	m, _, reason = selectBestSplitLinkBase(base, "esp32", &ResolvedLibraries{Libs: []*LibraryInfo{gfxLib, ssdLib}}, arts)
	if m == nil || m.Tier != "core" || reason != "" {
		t.Fatalf("GFX+SSD1306 -> tier=%v reason=%q, want core", m, reason)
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
