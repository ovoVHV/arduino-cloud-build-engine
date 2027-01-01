package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestUnitRetentionUnderPressure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		size  int
	}{
		{"record limit", unitRecords, 64},
		{"byte limit", 4, unitLimit / 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &unitSession{store: &unitStore{}, dir: t.TempDir()}
			write := func(name string, size int, when time.Time) {
				t.Helper()
				path := filepath.Join(u.dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, when, when); err != nil {
					t.Fatal(err)
				}
			}
			old := time.Now().Add(-time.Hour).Truncate(time.Second)
			stale := func(i int) string { return fmt.Sprintf("0/a/%032xR", i) }
			for i := 0; i < tc.count; i++ {
				write(stale(i), tc.size, old.Add(time.Duration(i)*time.Second))
			}
			u.commit()
			u.dir = t.TempDir()
			u.restore()
			touched := old.Add(10 * time.Minute)
			hit := filepath.Join(u.dir, stale(0))
			if err := os.Chtimes(hit, touched, touched); err != nil {
				t.Fatal(err)
			}
			const fresh = "f/f/0123456789abcdefR"
			write(fresh, tc.size, touched.Add(time.Second))
			write("f/f/0123456789abcdefM", 20, touched.Add(time.Second))
			write("f/f/0123456789abcdef0R", unitLimit+1, touched.Add(time.Second))
			u.commit()
			e := u.store.load(u.scope)
			if e == nil || len(e.files) != tc.count || e.bytes != tc.count*tc.size {
				t.Fatal("retained results outside the expected budget")
			}
			for _, name := range []string{stale(0), fresh} {
				if len(e.files[name].data) != tc.size {
					t.Fatalf("lost current result %s", name)
				}
			}
			if _, ok := e.files[stale(1)]; ok {
				t.Fatal("oldest untouched revision survived eviction")
			}
			u.dir = t.TempDir()
			u.scope[0]++
			u.restore()
			if files, err := os.ReadDir(u.dir); err != nil || len(files) != 0 {
				t.Fatal("restored another scope's cache")
			}
		})
	}
}

func TestCLIWorkingSetKeepsEarlySketchObjects(t *testing.T) {
	u := &unitSession{store: &unitStore{}, dir: t.TempDir()}
	// A sketch, Wire and 62 ESP32 core objects, followed by a second edit.
	const count = 68
	for i := 0; i < count; i++ {
		dir := filepath.Join(u.dir, fmt.Sprintf("%x", i%16), fmt.Sprintf("%x", i/16))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032xR", i)), []byte("object"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	u.commit()
	e := u.store.load(u.scope)
	if e == nil || len(e.files) != count {
		t.Fatal("core objects evicted the user's own translation units")
	}
}

func TestUnitScopeUsesCompilerProfile(t *testing.T) {
	key := func(owner, env, board, k, v string) [32]byte {
		opts := map[string]string{}
		if k != "" {
			opts[k] = v
		}
		input, err := boards.ValidateAndNormalize(board, opts, "void setup(){} void loop(){}", nil)
		if err != nil {
			t.Fatal(err)
		}
		return unitScope(owner, env, input)
	}
	const s3 = "esp32:esp32:esp32s3"
	const nano = "arduino:avr:nano"
	base := key("a", "sdk", s3, "", "")
	for k, v := range map[string]string{"UploadSpeed": "115200", "FlashSize": "8M", "EraseFlash": "all", "CPUFreq": "240"} {
		if key("a", "sdk", s3, k, v) != base {
			t.Errorf("%s invalidated unchanged units", k)
		}
	}
	if key("a", "sdk", nano, "cpu", "atmega328old") != key("a", "sdk", nano, "", "") {
		t.Fatal("Nano upload baud rate invalidated identical objects")
	}
	if key("b", "sdk", s3, "", "") == base || key("a", "sdk2", s3, "", "") == base ||
		key("a", "sdk", "esp32:esp32:esp32", "", "") == base || key("a", "sdk", s3, "CPUFreq", "80") == base ||
		key("a", "sdk", s3, "FlashMode", "dio") == base || key("a", "sdk", s3, "PSRAM", "opi") == base {
		t.Fatal("cross-profile unit reuse")
	}
}

func TestSketchUnitCommand(t *testing.T) {
	const bin = "/toolchain/g++"
	args := []string{"-c", "/work/sketch/sketch.ino.cpp", "-o", "/work/out/sketch.ino.cpp.o"}
	var disabled *unitSession
	if got := disabled.sketchCommand(bin, args, ""); got != formatShellCmd(bin, args) {
		t.Fatalf("disabled: %s", got)
	}
	u := &unitSession{dir: ".units-example"}
	pchArgs := append([]string{"-include", "/sdk/core.h"}, args...)
	if got := u.sketchCommand(bin, pchArgs, "/sdk/core.h"); got != formatShellCmd(bin, pchArgs) || u.seq != 0 {
		t.Fatalf("PCH: %s", got)
	}
	main := u.sketchCommand(bin, args, "")
	for _, want := range []string{"CCACHE_NODIRECT=1", "CCACHE_CONFIGPATH=/dev/null", "CCACHE_STATSLOG=/work/.units-example/hits.1 ", "/usr/bin/ccache " + formatShellCmd(bin, args)} {
		if !strings.Contains(main, want) {
			t.Fatalf("missing %s in %s", want, main)
		}
	}
	if strings.Contains(main, "CCACHE_SLOPPINESS") {
		t.Fatal("relaxed validation")
	}
	if other := u.command(bin, []string{"-c", "module.cpp"}); !strings.Contains(other, "/hits.2 ") || u.seq != 2 {
		t.Fatalf("unit accounting: %s", other)
	}
}

func TestSoloSketchCacheEligibility(t *testing.T) {
	files := map[string]string{"sketch.ino": "void setup(){} void loop(){}"}
	if cacheSoloSketch(files, "") {
		t.Fatal("tiny sketch entered ccache")
	}
	for _, name := range []string{"config.h", "sprites.hpp", "other.ino"} {
		files[name] = strings.Repeat("a", minSoloBytes-len(files["sketch.ino"]))
		if !cacheSoloSketch(files, "") || cacheSoloSketch(files, "/sdk/core.h") {
			t.Fatalf("wrong eligibility for %s", name)
		}
		delete(files, name)
	}
	files["sketch.ino"] = strings.Repeat("a", minSoloBytes)
	if !cacheSoloSketch(files, "") {
		t.Fatal("large single file excluded")
	}
}

func TestZeroUnitsSkipsUnitCache(t *testing.T) {
	r := new(Runner)
	r.cfg.Incremental = true
	r.cfg.Sandbox.EnableBwrap = true
	if u := r.beginUnits(CompileInput{OwnerID: "owner"}, t.TempDir(), 0); u != nil {
		t.Fatal("zero compilation units entered ccache")
	}
}
