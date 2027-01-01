package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPressureOnlyTrimsRebuildableIdleEntries(t *testing.T) {
	root := filepath.Join(t.TempDir(), "precompiled-cores", "fastpath-runtime")
	add := func(path string, age time.Duration) string {
		dir := filepath.Join(root, path)
		if e := os.MkdirAll(dir, 0755); e != nil {
			t.Fatal(e)
		}
		file := filepath.Join(dir, "meta.json")
		if e := os.WriteFile(file, []byte("{}"), 0644); e != nil {
			t.Fatal(e)
		}
		ts := time.Now().Add(-age)
		os.Chtimes(file, ts, ts)
		os.Chtimes(dir, ts, ts)
		return dir
	}
	old := add("pch/esp32_hot_deadbeef12345678", time.Hour*5)
	recent := add("pch/esp32_cold_aa12345678aabbcc", time.Minute)
	unrelated := add("firmware/esp32_0123456789012345", time.Hour*24)
	unknown := add("pch/not-a-cache", time.Hour*24)
	link := filepath.Join(root, "pch", "esp32_fake_aa12345678aabbcc")
	if e := os.Symlink(unrelated, link); e != nil {
		t.Fatal(e)
	}
	unlock, e := Pin(root)
	if e != nil {
		t.Fatal(e)
	}
	pol := Policy{Budget: 1, Apply: true}
	if _, e = Sweep([]string{root}, pol); e == nil {
		t.Fatal("swept during build")
	}
	unlock()
	pol.Apply = false
	if report, e := Sweep([]string{root, root}, pol); e != nil || report.Planned != 2 || report.Reclaimed != 0 {
		t.Fatal(report, e)
	}
	pol.Apply = true
	if report, e := Sweep([]string{root}, pol); e != nil || report.Reclaimed != 2 {
		t.Fatal(report, e)
	}
	if _, e := os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("old PCH retained")
	}
	for _, path := range []string{recent, unrelated, unknown, link} {
		if _, e := os.Stat(path); e != nil {
			t.Fatal(path, e)
		}
	}
	if _, e = Sweep([]string{filepath.Dir(root)}, pol); e == nil {
		t.Fatal("accepted toolchain root")
	}
}
func TestEmergencyGrace(t *testing.T) {
	now := time.Now()
	candidates := []entry{{group: "pch", modified: now.Add(-18 * time.Minute), bytes: 10}, {group: "pch", modified: now.Add(-2 * time.Minute), bytes: 10}}
	for _, test := range []struct {
		used int
		want int64
	}{{75, 0}, {85, 0}, {90, 10}} {
		r, e := trim(candidates, Policy{}, Report{UsedPercent: test.used, Sizes: map[string]int64{}}, 10, now)
		if e != nil || r.Planned != test.want {
			t.Fatal(r, e)
		}
	}
}

func TestSweepNeverOvershootsBatchLimit(t *testing.T) {
	now := time.Now()
	entries := []entry{{group: "pch", modified: now.Add(-3 * time.Hour), bytes: 510 << 20}, {group: "libs", modified: now.Add(-2 * time.Hour), bytes: 20 << 20}, {group: "libs", modified: now.Add(-90 * time.Minute), bytes: 2 << 20}}
	r, e := trim(entries, Policy{}, Report{UsedPercent: 78, Sizes: map[string]int64{}}, 900<<20, now)
	if e != nil || r.Planned != 512<<20 || r.Files != 2 {
		t.Fatal(r, e)
	}
}

func TestSweepBoundsEntryChurn(t *testing.T) {
	var tiny []entry
	for i := 0; i < 150; i++ {
		tiny = append(tiny, entry{group: "libs", bytes: 2})
	}
	r, e := trim(tiny, Policy{}, Report{UsedPercent: 77, Sizes: map[string]int64{}}, 1<<20, time.Now())
	if e != nil || r.Files != 96 || r.Planned != 192 {
		t.Fatal(r, e)
	}
}

func TestSweepEvictsPCHBeforeOlderLibs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "precompiled-cores", "fastpath-runtime")
	add := func(rel string, size int, age time.Duration) string {
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := filepath.Join(dir, "meta.json")
		if err := os.WriteFile(meta, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		blob := filepath.Join(dir, "blob.bin")
		if err := os.WriteFile(blob, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		for _, p := range []string{meta, blob, dir} {
			_ = os.Chtimes(p, ts, ts)
		}
		return dir
	}

	// Lib archive is OLDER (6h) and tiny (2 KiB); PCH is NEWER (2h) and large (64 KiB).
	// Budget allows keeping libs if PCH is evicted first.
	oldLib := add("libs/esp32_ESP8266Audio_0123456789abcdef", 2048, 6*time.Hour)
	newerPCH := add("pch/esp32_core_U8g2_fedcba9876543210", 65536, 2*time.Hour)

	pol := Policy{Budget: 8192, Apply: true}
	// This case exercises budget ordering alone. The test host may already
	// exceed the disk target, in which case Sweep must reclaim more than 8 KiB.
	items, err := inspect(root)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := trim(items, pol, Report{UsedPercent: 70, Sizes: map[string]int64{}}, 0, time.Now())
	if err != nil {
		t.Fatalf("trim failed: %v", err)
	}
	if rep.Files != 1 || rep.Reclaimed < 65536 {
		t.Fatalf("expected only PCH reclaimed, got %+v", rep)
	}
	if _, err := os.Stat(newerPCH); !os.IsNotExist(err) {
		t.Fatalf("expected PCH evicted, stat err=%v", err)
	}
	if _, err := os.Stat(oldLib); err != nil {
		t.Fatalf("expected older shared lib archive preserved, stat err=%v", err)
	}
}

func TestSweepFreshPCHDoesNotBlockOldLibEmergencyTrim(t *testing.T) {
	now := time.Now()
	entries := []entry{
		{group: "pch", modified: now.Add(-5 * time.Minute), bytes: 100 << 20},
		{group: "libs", modified: now.Add(-4 * time.Hour), bytes: 4 << 20},
	}
	r, err := trim(entries, Policy{}, Report{UsedPercent: 86, Sizes: map[string]int64{}}, 4<<20, now)
	if err != nil || r.Files != 1 || r.Planned != 4<<20 {
		t.Fatalf("expected old lib trimmed when fresh PCH is inside grace window, got %+v err=%v", r, err)
	}
}
