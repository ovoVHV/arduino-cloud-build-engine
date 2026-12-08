package compiler

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupStaleWorkDirsPreservesRuntimeCacheAndUnrelated(t *testing.T) {
	tmp := t.TempDir()
	r, err := NewRunner(RunnerConfig{BaseDir: t.TempDir(), TmpBase: tmp})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	_ = os.Mkdir(filepath.Join(tmp, "job_stale1"), 0o755)
	_ = os.Mkdir(filepath.Join(tmp, "libbuild-foo"), 0o755)
	_ = os.Mkdir(filepath.Join(tmp, "dynprof-abc"), 0o755)
	_ = os.Mkdir(filepath.Join(tmp, ".fastpath-runtime"), 0o755)
	_ = os.Mkdir(filepath.Join(tmp, "unrelated_user_dir"), 0o755)

	// Fresh dirs should NOT be removed when maxAge=1h
	if n := r.CleanupStaleWorkDirs(time.Hour); n != 0 {
		t.Fatalf("expected 0 removed for fresh dirs with maxAge=1h, got %d", n)
	}
	// Startup purge (maxAge=0) removes ONLY job_*, libbuild-*, dynprof-*
	if n := r.CleanupStaleWorkDirs(0); n != 3 {
		t.Fatalf("expected 3 removed with maxAge=0, got %d", n)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".fastpath-runtime")); err != nil {
		t.Fatal(".fastpath-runtime must never be deleted")
	}
	if _, err := os.Stat(filepath.Join(tmp, "unrelated_user_dir")); err != nil {
		t.Fatal("unrelated_user_dir must never be deleted")
	}
}

func TestCleanupDeadWorkerDirsPreservesLiveSiblingAndReapsDeadPID(t *testing.T) {
	parent := t.TempDir()
	origAlive := isProcessAliveFunc
	defer func() { isProcessAliveFunc = origAlive }()
	isProcessAliveFunc = func(pid int) bool { return pid == 4242 }

	liveDir := filepath.Join(parent, "w-4242")
	deadDir := filepath.Join(parent, "w-99999")
	freshLegacy := filepath.Join(parent, "job_fresh_sibling")
	oldLegacy := filepath.Join(parent, "job_old_orphan")
	hidden := filepath.Join(parent, ".fastpath-runtime")
	for _, d := range []string{liveDir, deadDir, freshLegacy, oldLegacy, hidden} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(oldLegacy, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	removed := CleanupDeadWorkerDirs(parent, 10*time.Minute)
	if removed != 2 {
		t.Fatalf("expected 2 removed (dead PID dir + old legacy dir), got %d", removed)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatal("live sibling worker dir w-4242 must NOT be deleted")
	}
	if _, err := os.Stat(freshLegacy); err != nil {
		t.Fatal("fresh legacy job dir must NOT be deleted")
	}
	if _, err := os.Stat(hidden); err != nil {
		t.Fatal(".fastpath-runtime must NOT be deleted")
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("dead worker dir w-99999 should be removed, err=%v", err)
	}
	if _, err := os.Stat(oldLegacy); !os.IsNotExist(err) {
		t.Fatalf("old legacy dir should be removed, err=%v", err)
	}
}
