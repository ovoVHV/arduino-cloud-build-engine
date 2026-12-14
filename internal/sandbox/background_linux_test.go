package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveBackgroundCgroup(t *testing.T) {
	if os.Getenv("ACBE_TEST_CPU_LIMIT") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	cfg := Config{Background: true, EnableCgroupV2: true}
	cg, ok := createDirectCgroup("preset-check", cfg.scopeLimits(Limits{CPUQuotaPct: 300}))
	if !ok {
		t.Fatal("cannot create cgroup")
	}
	defer cg.cleanup()
	defer cg.closeFD()
	for name, want := range map[string]string{"cpu.max": "100000 100000", "cpu.weight": "10"} {
		b, err := os.ReadFile(filepath.Join(cg.dir, name))
		if err != nil || strings.TrimSpace(string(b)) != want {
			t.Fatalf("%s = %q: %v", name, b, err)
		}
	}
}
