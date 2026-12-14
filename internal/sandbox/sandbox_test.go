package sandbox

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBoundedLogWriterHardCapAndStreaming(t *testing.T) {
	var lines []string
	w := NewBoundedLogWriter(64, func(line string) {
		lines = append(lines, line)
	})

	payload := strings.Repeat("error: template recursion depth exceeded\n", 100)
	n, err := w.Write([]byte(payload))
	if err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if n != len(payload) {
		t.Fatalf("short write: %d != %d", n, len(payload))
	}
	w.FlushLine()

	if !w.Truncated() {
		t.Fatal("expected Truncated()=true when writing past 64-byte cap")
	}
	if w.TotalBytes() != int64(len(payload)) {
		t.Fatalf("TotalBytes=%d, want %d", w.TotalBytes(), len(payload))
	}
	if len(w.String()) > 128 {
		t.Fatalf("retained string exceeded memory cap: len=%d", len(w.String()))
	}
	if len(lines) != 100 {
		t.Fatalf("streamed lines=%d, want 100", len(lines))
	}
}

func TestBuildCommandWithBwrapAndCgroupV2(t *testing.T) {
	cfg := Config{
		BaseDir:        "/opt/arduino-cloud-bench",
		EnableBwrap:    true,
		EnableCgroupV2: true,
		UseCCache:      false,
	}
	cmd, unit := cfg.BuildCommand(context.Background(), ExecRequest{
		JobID:  "job/1234!esp32",
		JobDir: "/dev/shm/arduino-jobs/job-1234",
		Binary: "/opt/arduino-cloud-bench/bin/arduino-cli",
		Args:   []string{"compile", "--fqbn", "esp32:esp32:esp32", "--jobs", "1", "/work/sketch"},
		Limits: Limits{
			Timeout:     60 * time.Second,
			MemoryMaxMB: 1536,
			CPUQuotaPct: 100,
			TasksMax:    64,
		},
	})

	if !strings.HasPrefix(unit, "acbe-") || !strings.HasSuffix(unit, ".scope") {
		t.Fatalf("unexpected cgroup unit name: %q", unit)
	}
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"systemd-run --scope --quiet --collect",
		"-pMemoryMax=1536M",
		"-pMemorySwapMax=0",
		"-pCPUQuota=100%",
		"-pTasksMax=64",
		"bwrap --unshare-all --die-with-parent",
		"--bind /dev/shm/arduino-jobs/job-1234 /work",
		"/opt/arduino-cloud-bench/bin/arduino-cli compile --fqbn esp32:esp32:esp32 --jobs 1 /work/sketch",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("command missing %q:\nfull=%s", want, joined)
		}
	}
}

func TestBackgroundScopeKeepsForegroundHeadroom(t *testing.T) {
	for _, tc := range []struct {
		background bool
		request    int
		quota      string
	}{
		{true, 300, "100%"}, {true, 0, "100%"}, {true, 60, "60%"}, {false, 300, "300%"},
	} {
		cfg := Config{EnableCgroupV2: true, Background: tc.background}
		cmd, _ := cfg.BuildCommand(context.Background(), ExecRequest{JobID: "budget", Binary: "tool", Limits: Limits{CPUQuotaPct: tc.request}})
		args := strings.Join(cmd.Args, " ")
		if strings.Contains(args, "-pCPUWeight=10 ") != tc.background || !strings.Contains(args, "-pCPUQuota="+tc.quota+" ") {
			t.Fatalf("unexpected resource controls %s", args)
		}
	}
}
