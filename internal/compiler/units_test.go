package compiler

import (
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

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

func TestSketchOnlySkipsUnitCache(t *testing.T) {
	r := new(Runner)
	r.cfg.Incremental = true
	r.cfg.Sandbox.EnableBwrap = true
	if u := r.beginUnits(CompileInput{OwnerID: "owner"}, t.TempDir(), 0); u != nil {
		t.Fatal("single compilation unit entered ccache")
	}
}
