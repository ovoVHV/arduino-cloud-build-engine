package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestCLIOnlyForeignArchivesNewer(t *testing.T) {
	built := time.Now().Add(-time.Hour)
	for _, path := range []string{
		"", "platform.txt", "cores/esp32/main.cpp", "libraries/WiFi/src/WiFi.h",
		"libraries/WiFi/src/esp32c3/libWiFi.a", "libraries/WiFi/src/unknown/libWiFi.a",
		"libraries/WiFi/src/esp32s2/other.a", "libraries/WiFi/src/esp32s2/other.h",
	} {
		root := t.TempDir()
		write := func(name string) {
			t.Helper()
			file := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if path != "" {
			write(path)
		}
		write("libraries/WiFi/src/esp32s2/libWiFi.a")
		for _, dir := range []string{root, filepath.Join(root, "libraries"), filepath.Join(root, "libraries", "WiFi")} {
			if err := os.Chtimes(dir, built, built); err != nil {
				t.Fatal(err)
			}
		}
		if got := onlyForeignArchivesNewer(root, "esp32c3", built.Add(time.Minute)); got != (path == "") {
			t.Fatalf("unexpected eligibility %v with %q", got, path)
		}
		if onlyForeignArchivesNewer(root, "esp32c3", time.Now().Add(time.Hour)) {
			t.Fatal("unnecessary staging for a fresh core")
		}
	}
}

func TestCLIStagesOnlyAuditedDefaultCore(t *testing.T) {
	const board = "esp32:esp32:esp32c3"
	in, err := boards.ValidateAndNormalize(board, nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	r := new(Runner)
	r.cfg.BaseDir = t.TempDir()
	const key = "esp32_esp32_esp32c3_example"
	root := filepath.Join(r.cfg.BaseDir, "precompiled-cores")
	core := filepath.Join(root, "cores", key, "core.a")
	profile := filepath.Join(root, "fastpath", in.Spec.ProfileKey(), "profile.json")
	platform := filepath.Join(r.cfg.BaseDir, in.Spec.PlatSubdir, "4.0.0")
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := FastPathProfile{SchemaVersion: 2, BaseFQBN: board, FullFQBN: board, Chip: in.Spec.Chip, CompilerBin: "c++", LinkerBin: "ld", LinkArgs: []string{core}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write(profile, raw)
	write(filepath.Join(platform, "libraries", "WiFi", "src", "esp32c6", "libWiFi.a"), []byte("other"))
	write(core, []byte("verified"))
	changed := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(platform, "libraries", "WiFi", "src", "esp32c6", "libWiFi.a"), changed, changed); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		tmp := t.TempDir()
		r.stageCLICore(in, platform, tmp)
		path := filepath.Join(tmp, "cores", key, "core.a")
		b, err := os.ReadFile(path)
		if want {
			if err != nil || string(b) != "verified" {
				t.Fatalf("not staged: %s %v", b, err)
			}
			write(path, []byte("job"))
			if original, err := os.ReadFile(core); err != nil || string(original) != "verified" {
				t.Fatal("job modified the SDK")
			}
		} else if !os.IsNotExist(err) {
			t.Fatal("unexpected core")
		}
	}
	check(false)
	r.BindEnvironment(board, "audited")
	check(true)
	in.FullFQBN += ":CPUFreq=80"
	check(false)
}
