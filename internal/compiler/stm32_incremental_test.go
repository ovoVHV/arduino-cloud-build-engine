package compiler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestSTM32HeaderBoundaries(t *testing.T) {
	changed := [][]byte{[]byte("/Pulse.h")}
	for _, tc := range []struct {
		deps string
		want bool
	}{
		{"/work/sketch/Pulse.hpp /work/sketch/Pulse.h.backup.h", false},
		{"/work/sketch/Pulse.hpp /work/sketch/Pulse.h", true},
		{"/work/sketch/Pulse.h:\r\n", true},
		{"/work/sketch/Pulse.h \\\n /work/sketch/other.h", true},
	} {
		if mentionsChanged([]byte(tc.deps), changed) != tc.want {
			t.Errorf("incorrect dependency match: %q", tc.deps)
		}
	}
}

func TestSTM32IncrementalScopeAndDependencies(t *testing.T) {
	r := new(Runner)
	r.cfg.Sandbox.EnableBwrap = true
	r.cfg.Incremental = true
	files := map[string]string{"sketch.ino": "#include <SPI.h>\nvoid setup(){}\nvoid loop(){}", "app.h": "#define PIN 2", "app.cpp": "#include \"app.h\"\nint a(){return PIN;}", "other.c": "int b(){return 1;}"}
	in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, "", files)
	if err != nil {
		t.Fatal(err)
	}
	makeSession := func(owner string) *stm32Session { return r.stm32Session(owner, in, t.TempDir()) }
	if makeSession("a") != nil {
		t.Fatal("unaudited session")
	}
	r.BindEnvironment(boards.BluePillF103C8, "sdk1")
	if makeSession("") != nil {
		t.Fatal("anonymous sharing")
	}
	r.cfg.Sandbox.EnableBwrap = false
	if makeSession("a") != nil {
		t.Fatal("no sandbox")
	}
	r.cfg.Sandbox.EnableBwrap = true
	r.cfg.Incremental = false
	if makeSession("a") != nil {
		t.Fatal("disabled")
	}
	r.cfg.Incremental = true
	session := makeSession("a")
	const root = "sketches/ABC/"
	for name, data := range map[string]string{
		"sketch/app.cpp.o": "obj", "sketch/app.cpp.d": "/work/cache/sketches/ABC/sketch/app.cpp /work/cache/sketches/ABC/sketch/app.h",
		"sketch/other.c.o": "obj2", "sketch/other.c.d": "/work/cache/sketches/ABC/sketch/other.c",
		"sketch/app.cpp": "private text", "sketch/sketch.ino.cpp.o": "never", "sketch.ino.bin": "never", "build.options.json": "{}",
		"libraries/SPI/s.o": "spi", "libraries/SPI/s.d": "/opt/sdk/SPI.h", "core/sdk.d": "/opt/sdk/Core.h",
	} {
		path := filepath.Join(session.cache, root+name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	session.commit(context.Background())
	e := r.units.load(session.key)
	if e == nil || len(e.files) != 8 {
		t.Fatal("unexpected snapshot")
	}
	for _, name := range []string{"../escape.o", root + "sketch/app.cpp", root + "sketch.ino.bin", root + "sketch/sketch.ino.cpp.o"} {
		if session.allowed(filepath.FromSlash(name)) {
			t.Fatal(name)
		}
	}
	check := func(owner string, hit, app bool) {
		t.Helper()
		next := makeSession(owner)
		ok, err := next.restore()
		if ok != hit || err != nil {
			t.Fatalf("restore %t want %t: %v", ok, hit, err)
		}
		for name, want := range map[string]bool{"sketch/app.cpp.o": app, "sketch/other.c.o": hit, "libraries/SPI/s.o": hit, "sketch.ino.bin": false} {
			_, err := os.Stat(filepath.Join(next.cache, root+name))
			if (err == nil) != want {
				t.Fatalf("%s want %t: %v", name, want, err)
			}
		}
	}
	check("b", false, false)
	in.Files["sketch.ino"] += "\n// edit"
	check("a", true, true)
	in.Files["app.h"] = "#define PIN 3"
	check("a", true, false)
	in.Files["app.h"] = files["app.h"]
	in.Files["app.cpp"] += "\n// edit"
	check("a", true, false)
	in.Files["app.cpp"] = files["app.cpp"]
	in.Files["sketch.ino"] += "\n#include <Wire.h>"
	check("a", false, false)
	in.Files["sketch.ino"] = files["sketch.ino"]
	in.FullFQBN += ",usb=CDC"
	check("a", false, false)
	in.FullFQBN = boards.BluePillF103C8 + ":pnum=BLUEPILL_F103C8,upload_method=serialMethod"
	r.BindEnvironment(boards.BluePillF103C8, "sdk2")
	check("a", false, false)
	r.BindEnvironment(boards.BluePillF103C8, "sdk1")
	check("a", true, true)
	e.files[filepath.FromSlash(root+"sketch/app.cpp.o")].data[0] ^= 1
	check("a", false, false)
}
