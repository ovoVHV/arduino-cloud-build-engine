package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSketchHeadPreservesOrderAndLines(t *testing.T) {
	const start = "#line 1 \"sketch.ino\"\n"
	const prefix = start + "// board\r\n#include <Arduino.h>\n#include \"my.h\"\n#include <Heavy.h> // display\n\n"
	for _, rest := range []string{
		"int n = __LINE__;\n", "#if DISPLAY\n#include <Other.h>\n#endif\n",
		"#include NAME\n", "// next\\\n#include <Other.h>\n", "#define MODE 1\n",
		"#include \"../outside.h\"\n", "#line 1 \"Other.ino\"\n", "/* block\n*/\n",
	} {
		head, tail := sketchHead(prefix + rest)
		if head != prefix || tail != "#line 6 \"sketch.ino\"\n"+rest {
			t.Fatalf("unexpected boundary: %q / %q", head, tail)
		}
	}
	for _, src := range []string{"#include <X.h>\nint n;", prefix, start + "#define MODE 1\n"} {
		if head, _ := sketchHead(src); head != "" {
			t.Fatalf("unexpected prefix: %q", head)
		}
	}
}

func TestSketchHeadScopeAndInvalidation(t *testing.T) {
	t.Setenv("ACBE_MAX_PCH_CACHE_MB", "512")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Heavy.h"), make([]byte, avrHeavyPCHHeaderThreshold), 0600); err != nil {
		t.Fatal(err)
	}
	lib := &LibraryInfo{Scope: "user", Key: "user:Heavy", IncludeDir: dir, Headers: map[string]bool{"Heavy.h": true}, ContentHash: "one"}
	args := []string{"-w", "-c", "-Os", headCPP, "-o", headObject}
	scope := [32]byte{1}
	src := "#line 1 \"sketch.ino\"\n#include \"local.h\"\n#include <Heavy.h>\nint n = 1;\n" + strings.Repeat(" ", minSoloBytes)
	files := map[string]string{"sketch.ino": src, "local.h": "#include \"nested.h\"", "nested.h": "#define VALUE 1", "ui.cpp": "int ui;"}
	plan := func() *headPlan {
		p, _ := planHead(scope, "g++", args, src, files, []*LibraryInfo{lib})
		return p
	}
	p := plan()
	if p == nil {
		t.Fatal("eligible prefix rejected")
	}
	files["ui.cpp"] = "int changed;"
	src += "int m;\n"
	if got := plan(); got == nil || got.key != p.key {
		t.Fatal("unrelated object or body edit invalidated the prefix")
	}
	for _, mutate := range []func(){
		func() { scope[0]++ },
		func() { args[2] = "-O3" },
		func() { files["nested.h"] += "\n" },
		func() { lib.ContentHash = "two" },
		func() { src = strings.Replace(src, "#include", "// new\n#include", 1) },
	} {
		old := plan()
		mutate()
		if got := plan(); got == nil || got.key == old.key {
			t.Fatal("prefix reused across changed inputs")
		}
	}
	for _, extra := range []string{"__has_include", "__BASE_FILE__", "include_next", "/work/"} {
		src += extra
		if plan() != nil {
			t.Fatalf("accepted %q", extra)
		}
		src = strings.TrimSuffix(src, extra)
	}
	src = strings.Replace(src, "Heavy.h", "Small.h", 1)
	if plan() != nil {
		t.Fatal("a library only linked by another translation unit must not qualify")
	}
}

func TestSketchHeadDependencies(t *testing.T) {
	p := headPlan{headers: map[string]string{"local.h": ""}}
	const start = "head: /work/sketch/.prefix.h /work/sketch/local.h \\\n "
	if !p.validDeps([]byte(start+"/sdk/data/tools/avr/../include/avr/io.h /sdk/user/lib/a.h\n"), "/sdk") {
		t.Fatal("valid cross compiler paths rejected")
	}
	for _, name := range []string{"/sdk/data/../../x", "/sdk/user/../data/x", "/sdk/user2/x", "/work/sketch/ui.cpp", "/work/sketch/missing.h", "/tmp/a.h", "/sdk/user/a\\ b"} {
		if p.validDeps([]byte(start+name), "/sdk") {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestSketchHeadLease(t *testing.T) {
	var s headStore
	var wg sync.WaitGroup
	key := [32]byte{1}
	tmp := t.TempDir()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, headGCH), []byte("snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if !s.reserve(key) {
		t.Fatal("cannot reserve")
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.reserve([32]byte{2}) || s.lease(key, tmp) != "" {
				t.Error("admitted second producer or incomplete snapshot")
			}
		}()
	}
	wg.Wait()
	s.finish(key, dir, 100*time.Millisecond)
	lease := s.lease(key, tmp)
	if lease == "" || s.lease([32]byte{2}, tmp) != "" || s.reserve(key) {
		t.Fatal("invalid private lease")
	}
	if !s.reserve([32]byte{2}) {
		t.Fatal("second slot unavailable")
	}
	s.finish([32]byte{2}, t.TempDir(), 100*time.Millisecond)
	if s.reserve([32]byte{3}) {
		t.Fatal("snapshot limit exceeded")
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	b, err := os.ReadFile(filepath.Join(lease, headGCH))
	if err != nil || string(b) != "snapshot" || s.lease(key, tmp) != "" {
		t.Fatal("expiry must prevent new readers without invalidating existing ones")
	}
}

func TestSketchHeadFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux sandbox wrapper")
	}
	job := t.TempDir()
	p := headPlan{bin: "/bin/false", args: []string{headCPP, "-o", headObject}}
	if cmd := p.command(job, "/missing", "int n;", "original"); !strings.HasSuffix(cmd, " original") {
		t.Fatalf("unexpected wrapper: %s", cmd)
	}
	// Rejection must propagate the original command's arguments, stderr and status.
	out, err := exec.Command("/bin/sh", filepath.Join(job, ".tail", "compile"),
		"/bin/sh", "-c", "echo \"$1\" >&2; exit 7", "gcc", "sketch.ino:12: error: invalid expression").CombinedOutput()
	if err == nil || err.(*exec.ExitError).ExitCode() != 7 || string(out) != "sketch.ino:12: error: invalid expression\n" {
		t.Fatalf("original diagnostics lost: %q %v", out, err)
	}
	if got := p.command(job, "/missing", "int n;", "original"); got != "original" {
		t.Fatal("staging failure must bypass wrapper")
	}
}
