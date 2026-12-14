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
