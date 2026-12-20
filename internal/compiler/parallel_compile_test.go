package compiler

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestEmitParallelCompileCommands_LPTOrdering(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, sz int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, sz), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	small := mk("small.cpp", 100)
	huge := mk("huge.cpp", 50000)
	med := mk("med.cpp", 4000)

	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	units := []compileUnitCmd{
		{SourcePath: small, Command: "echo small"},
		{SourcePath: huge, Command: "echo huge"},
		{SourcePath: med, Command: "echo med"},
	}
	if err := emitParallelCompileCommands(&script, dir, dir, "lpt", units, 3); err != nil {
		t.Fatalf("emitParallelCompileCommands: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, ".cmds_lpt.nul"))
	if err != nil {
		t.Fatalf("read .cmds_lpt.nul: %v", err)
	}
	parts := bytes.Split(bytes.TrimSuffix(raw, []byte{0}), []byte{0})
	if len(parts) != 3 {
		t.Fatalf("got %d commands, want 3", len(parts))
	}
	got := []string{string(parts[0]), string(parts[1]), string(parts[2])}
	want := []string{"echo huge", "echo med", "echo small"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("LPT order mismatch at %d: got %v want %v", i, got, want)
		}
	}
}

func TestEmitParallelCompileCommands_SingleUnitInline(t *testing.T) {
	dir := t.TempDir()
	var script strings.Builder
	err := emitParallelCompileCommands(&script, dir, dir, "one", []compileUnitCmd{
		{Command: "echo only"},
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(script.String()) != "echo only" {
		t.Fatalf("single unit should emit inline command, got %q", script.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".cmds_one.nul")); !os.IsNotExist(err) {
		t.Fatalf("single unit should not create .cmds_*.nul")
	}
}

func TestEmitParallelCompileCommands_ExecAndFailFast(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("POSIX shell execution test runs on Linux")
	}
	dir := t.TempDir()

	// 1. All succeed in parallel
	var okScript strings.Builder
	okScript.WriteString("#!/bin/sh\nset -e\n")
	units := []compileUnitCmd{
		{SizeHint: 300, Command: "echo a > " + shellSingleQuote(filepath.Join(dir, "a.out"))},
		{SizeHint: 200, Command: "echo b > " + shellSingleQuote(filepath.Join(dir, "b.out"))},
		{SizeHint: 100, Command: "echo c > " + shellSingleQuote(filepath.Join(dir, "c.out"))},
	}
	if err := emitParallelCompileCommands(&okScript, dir, dir, "ok", units, 3); err != nil {
		t.Fatal(err)
	}
	shPath := filepath.Join(dir, "ok.sh")
	if err := os.WriteFile(shPath, []byte(okScript.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/sh", shPath).CombinedOutput(); err != nil {
		t.Fatalf("ok.sh failed: %v\n%s", err, out)
	}
	for _, fn := range []string{"a.out", "b.out", "c.out"} {
		if _, err := os.Stat(filepath.Join(dir, fn)); err != nil {
			t.Fatalf("missing output %s: %v", fn, err)
		}
	}

	// 2. Failure stops cleanly without noisy xargs status-255 stderr lines
	var failScript strings.Builder
	failScript.WriteString("#!/bin/sh\nset -e\n")
	failUnits := []compileUnitCmd{
		{SizeHint: 300, Command: "echo 'sketch.ino:1: error: boom' >&2; exit 1"},
		{SizeHint: 200, Command: "sleep 0.2; echo should_skip > " + shellSingleQuote(filepath.Join(dir, "late.out"))},
		{SizeHint: 100, Command: "echo should_not_run > " + shellSingleQuote(filepath.Join(dir, "later.out"))},
	}
	if err := emitParallelCompileCommands(&failScript, dir, dir, "fail", failUnits, 2); err != nil {
		t.Fatal(err)
	}
	failSh := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(failSh, []byte(failScript.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", failSh).CombinedOutput()
	if err == nil {
		t.Fatalf("expected fail.sh to exit non-zero")
	}
	outStr := string(out)
	if !strings.Contains(outStr, "sketch.ino:1: error: boom") {
		t.Fatalf("missing compiler stderr diagnostic: %q", outStr)
	}
	if strings.Contains(outStr, "status 255") || strings.Contains(outStr, "xargs:") {
		t.Fatalf("unexpected xargs noise in stderr: %q", outStr)
	}
}

func TestParallelCompileBudget_LoadAware(t *testing.T) {
	load := 1
	r := &Runner{
		cfg: RunnerConfig{
			Load: func() int { return load },
		},
	}
	wSolo, qSolo := r.parallelCompileBudget(10)
	if wSolo < 2 || qSolo < 200 {
		t.Fatalf("solo budget too low: workers=%d quota=%d", wSolo, qSolo)
	}

	load = 4
	wBusy, _ := r.parallelCompileBudget(10)
	if wBusy > wSolo {
		t.Fatalf("busy budget (%d) should not exceed solo (%d)", wBusy, wSolo)
	}

	load = 1
	r.activeSubBuilds.Store(3)
	wSub, _ := r.parallelCompileBudget(10)
	if wSub > 2 {
		t.Fatalf("sub-build contention should throttle internal workers, got %d", wSub)
	}
	r.activeSubBuilds.Store(0)

	bg := &Runner{cfg: RunnerConfig{Sandbox: sandbox.Config{Background: true}}}
	wBg, qBg := bg.parallelCompileBudget(10)
	if wBg > 2 || qBg > 200 {
		t.Fatalf("background budget should stay polite: workers=%d quota=%d", wBg, qBg)
	}
}
