package compiler

import (
	"strings"
	"testing"
)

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
