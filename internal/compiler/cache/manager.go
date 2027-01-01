// Package cache coordinates regenerable runtime artifacts. Firmware, source,
// BoMs, databases and static toolchains are intentionally outside its namespace.
package cache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

type Report struct {
	UsedPercent               int
	Bytes, Planned, Reclaimed int64
	Files                     int
	Sizes                     map[string]int64
	DryRun                    bool
}
type Policy struct {
	Budget, PCHLimit, OverrideLimit int64
	Apply                           bool
}
type entry struct {
	path, group string
	bytes       int64
	modified    time.Time
	costly      bool
}

// Old manifests have no timings; use the archive size as a fallback.
func costlyArchive(path string, size int64) bool {
	if size >= 8<<20 || legacyHeavy.MatchString(filepath.Base(path)) {
		return true
	}
	var cost struct {
		BuildMS int64 `json:"build_ms"`
		Units   int   `json:"units"`
	}
	data, err := os.ReadFile(filepath.Join(path, "meta.json"))
	return err == nil && json.Unmarshal(data, &cost) == nil && (cost.BuildMS >= 4000 || cost.Units >= 32)
}

var key = regexp.MustCompile(`^(avr(_mega|_nano)?|esp32(s[23]|c[356])?)_[a-zA-Z0-9_.-]*[0-9a-f]{16,20}$`)
var displayPCH = regexp.MustCompile(`^(avr_nano|esp32(s3|c3)?)_core_U8g2_[0-9a-f]{16}$`)
var legacyHeavy = regexp.MustCompile(`_(U8g2|lvgl|FastLED)_[0-9a-f]{20}$`)
var kinds = map[string]string{"pch": "meta.json", "libs": "meta.json", "profiles": "profile.json", "override-libs": "meta.json"}

func Pin(root string) (func(), error) { return lock(root, false) }
func Pressure(root string) bool       { used, _, err := usage(root); return err == nil && used >= 85 }
func safeDir(path string) bool        { fi, err := os.Lstat(path); return err == nil && fi.IsDir() }
func inspect(root string) ([]entry, error) {
	var items []entry
	for kind, marker := range kinds {
		parent := filepath.Join(root, kind)
		if !safeDir(parent) {
			continue
		}
		dirs, err := os.ReadDir(parent)
		if err != nil {
			return nil, err
		}
		for _, dir := range dirs {
			if !dir.IsDir() || !key.MatchString(dir.Name()) {
				continue
			}
			path := filepath.Join(parent, dir.Name())
			meta, e := os.Lstat(filepath.Join(path, marker))
			if e != nil || !meta.Mode().IsRegular() {
				continue
			}
			item := entry{path: path, group: parent, modified: meta.ModTime()}
			err = filepath.WalkDir(path, func(p string, de os.DirEntry, e error) error {
				if e != nil {
					return e
				}
				fi, e := de.Info()
				if e != nil {
					return e
				}
				if !fi.IsDir() && !fi.Mode().IsRegular() {
					return fmt.Errorf("unexpected special file")
				}
				if fi.ModTime().After(item.modified) {
					item.modified = fi.ModTime()
				}
				if fi.Mode().IsRegular() {
					item.bytes += fi.Size()
				}
				return nil
			})
			if err == nil {
				if kind == "libs" && meta.Size() <= 64<<10 {
					item.costly = costlyArchive(path, item.bytes)
				} else if kind == "pch" {
					item.costly = displayPCH.MatchString(dir.Name())
				}
				items = append(items, item)
			}
		}
	}
	return items, nil
}

func Sweep(roots []string, policy Policy) (Report, error) {
	report := Report{Sizes: map[string]int64{"pch": 0, "profiles": 0, "libs": 0, "override-libs": 0}, DryRun: !policy.Apply}
	var all []entry
	var excess int64
	seen := map[string]bool{}
	for _, root := range roots {
		if seen[root] {
			continue
		}
		seen[root] = true
		real, err := filepath.EvalSymlinks(root)
		if err != nil || real != root || filepath.Base(root) != "fastpath-runtime" || filepath.Base(filepath.Dir(root)) != "precompiled-cores" || !safeDir(root) {
			return report, fmt.Errorf("invalid cache root")
		}
		unlock, err := lock(root, true)
		if err != nil {
			return report, err
		}
		defer unlock()
		used, want, err := usage(root)
		if err != nil {
			return report, err
		}
		report.UsedPercent = max(report.UsedPercent, used)
		if used >= 75 {
			excess = max(excess, want)
		}
		items, err := inspect(root)
		if err != nil {
			return report, err
		}
		all = append(all, items...)
	}
	return trim(all, policy, report, excess, time.Now())
}

// evictPriority orders regenerable cache tiers from largest/cheapest-to-rebuild first
// to tiny/expensive shared library archives last:
//
//	0: override-libs (per-sketch custom configs) & pch (50-188 MiB .gch rebuilt asynchronously)
//	1: profiles (dynamic board-option profiles)
//	2: libs (tiny 0.1-4 MiB shared .a archives costing 10-80s of blocking foreground compile)
func evictPriority(kind string) int {
	switch kind {
	case "override-libs", "pch":
		return 0
	case "profiles":
		return 1
	case "libs":
		return 2
	default:
		return 1
	}
}

func trim(all []entry, p Policy, r Report, excess int64, now time.Time) (Report, error) {
	groups := map[string]int64{}
	var costlyPCHBytes int64
	for _, e := range all {
		if e.costly && filepath.Base(e.group) == "pch" {
			costlyPCHBytes += e.bytes
		}
		r.Bytes += e.bytes
		r.Sizes[filepath.Base(e.group)] += e.bytes
		groups[e.group] += e.bytes
	}
	var overBudget, reserve int64
	if p.Budget > 0 {
		overBudget = max(0, r.Bytes-p.Budget)
		excess = max(excess, overBudget)
		// The SDK alone can exceed the disk target. Don't sweep every shared
		// archive on each hourly cooldown when clearing the cache cannot help.
		// This allowance is global across cores and never overrides the budget.
		if r.UsedPercent >= 75 && r.UsedPercent < 85 {
			reserve = min(256<<20, p.Budget/16)
		}
	}
	libBytes := r.Sizes["libs"]
	age, limit := time.Hour, int64(512<<20)
	if r.UsedPercent >= 85 {
		age = 30 * time.Minute
		limit = 1024 << 20
	}
	if r.UsedPercent >= 90 {
		age = 15 * time.Minute
		limit = 2048 << 20
	}
	sort.Slice(all, func(i, j int) bool {
		pi := evictPriority(filepath.Base(all[i].group))
		pj := evictPriority(filepath.Base(all[j].group))
		if pi != pj {
			return pi < pj
		}
		if all[i].costly != all[j].costly {
			return !all[i].costly
		}
		return all[i].modified.Before(all[j].modified)
	})
	for _, e := range all {
		// Bound churn even when the cache contains thousands of tiny libraries.
		if r.Files >= 96 || r.Planned >= limit {
			break
		}
		if e.modified.After(now.Add(-age)) {
			continue
		}
		kind := filepath.Base(e.group)
		over := (kind == "pch" && p.PCHLimit > 0 && groups[e.group] > p.PCHLimit) || (kind == "override-libs" && p.OverrideLimit > 0 && groups[e.group] > p.OverrideLimit)
		if e.bytes > limit-r.Planned || (!over && r.Planned >= excess) {
			continue
		}
		// Covers the six-hour refresh interval, without bypassing either limit.
		if kind == "pch" && e.costly && !over && reserve > 0 && r.Planned >= overBudget &&
			costlyPCHBytes <= min(1024<<20, p.Budget/5) && e.modified.After(now.Add(-8*time.Hour)) {
			continue
		}
		if kind == "libs" && reserve > 0 && r.Planned >= overBudget {
			// One shared cap across all SDKs, not an additional per-board allowance.
			keep, ttl := reserve, 24*time.Hour
			if e.costly {
				keep, ttl = min(384<<20, p.Budget/10), 7*24*time.Hour
			}
			if libBytes <= keep && e.modified.After(now.Add(-ttl)) {
				continue
			}
		}
		if p.Apply {
			if !safeDir(e.path) || filepath.Dir(e.path) != e.group {
				return r, fmt.Errorf("cache tree changed")
			}
			if err := os.RemoveAll(e.path); err != nil {
				return r, err
			}
			r.Reclaimed += e.bytes
		}
		groups[e.group] -= e.bytes
		if kind == "libs" {
			libBytes -= e.bytes
		} else if kind == "pch" && e.costly {
			costlyPCHBytes -= e.bytes
		}
		r.Planned += e.bytes
		r.Files++
	}
	return r, nil
}
