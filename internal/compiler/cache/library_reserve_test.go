package cache

import (
	"testing"
	"time"
)

func TestLibraryReserveUnderPersistentDiskPressure(t *testing.T) {
	const mib = 1 << 20
	now := time.Now()
	for _, tc := range []struct {
		name    string
		used    int
		budget  int64
		entries []entry
		want    int64
	}{
		{"keep working set", 79, 6144, []entry{
			{group: "a/libs", bytes: 14 * mib, modified: now.Add(-2 * time.Hour)},
			{group: "b/libs", bytes: 80 * mib, modified: now.Add(-3 * time.Hour)},
		}, 0},
		{"one reserve across SDKs", 84, 6144, []entry{
			{group: "b/libs", bytes: 120 * mib, modified: now.Add(-2 * time.Hour)},
			{group: "a/libs", bytes: 160 * mib, modified: now.Add(-3 * time.Hour)},
		}, 160},
		{"scale to configured budget", 75, 128, []entry{
			{group: "a/libs", bytes: 8 * mib, modified: now.Add(-2 * time.Hour)},
			{group: "a/libs", bytes: 3 * mib, modified: now.Add(-3 * time.Hour)},
		}, 3},
		{"no custom or stale entries", 79, 6144, []entry{
			{group: "a/override-libs", bytes: 6 * mib, modified: now.Add(-2 * time.Hour)},
			{group: "a/pch", bytes: 40 * mib, modified: now.Add(-2 * time.Hour)},
			{group: "a/libs", bytes: 3 * mib, modified: now.Add(-25 * time.Hour)},
			{group: "a/libs", bytes: 7 * mib, modified: now.Add(-2 * time.Hour)},
		}, 49},
		{"hard budget wins", 79, 128, []entry{
			{group: "a/pch", bytes: 127 * mib, modified: now.Add(-time.Minute)},
			{group: "a/libs", bytes: 5 * mib, modified: now.Add(-2 * time.Hour)},
		}, 5},
		{"pressure wins", 85, 6144, []entry{
			{group: "a/libs", bytes: 4 * mib, modified: now.Add(-time.Hour)},
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := trim(tc.entries, Policy{Budget: tc.budget * mib}, Report{UsedPercent: tc.used, Sizes: map[string]int64{}}, 2<<30, now)
			if err != nil || r.Planned != tc.want*mib || r.Reclaimed != 0 {
				t.Fatalf("expected %d MiB planned, got %+v, err=%v", tc.want, r, err)
			}
		})
	}
}
