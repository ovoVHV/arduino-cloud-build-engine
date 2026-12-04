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
