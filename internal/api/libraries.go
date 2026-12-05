package api

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// LibraryInfo describes an installed user/classroom Arduino library exposed via GET /v1/libraries.
type LibraryInfo struct {
	Dir           string   `json:"dir"`
	Name          string   `json:"name"`
	Version       string   `json:"version,omitempty"`
	Author        string   `json:"author,omitempty"`
	Sentence      string   `json:"sentence,omitempty"`
	Category      string   `json:"category,omitempty"`
	Architectures []string `json:"architectures,omitempty"`
	Header        string   `json:"header"`
}

type libraryCatalog struct {
	dir string
	ttl time.Duration

	mu        sync.Mutex
	cachedAt  time.Time
	cachedOut []LibraryInfo
}

func newLibraryCatalog(dir string) *libraryCatalog {
	return &libraryCatalog{dir: strings.TrimSpace(dir), ttl: 30 * time.Second}
}

func (c *libraryCatalog) List() []LibraryInfo {
	if c == nil || c.dir == "" {
		return []LibraryInfo{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cachedOut != nil && time.Since(c.cachedAt) < c.ttl {
		out := make([]LibraryInfo, len(c.cachedOut))
		copy(out, c.cachedOut)
		return out
	}

	libs := scanLibrariesDir(c.dir)
	c.cachedOut = libs
	c.cachedAt = time.Now()
	out := make([]LibraryInfo, len(libs))
	copy(out, libs)
	return out
}

func scanLibrariesDir(root string) []LibraryInfo {
	entries, err := os.ReadDir(root)
	if err != nil {
		return []LibraryInfo{}
	}
	out := make([]LibraryInfo, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		libDir := filepath.Join(root, ent.Name())
		props := parseLibraryProperties(filepath.Join(libDir, "library.properties"))
		name := props["name"]
		if name == "" {
			name = ent.Name()
		}
		var archs []string
		if raw := strings.TrimSpace(props["architectures"]); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				if p := strings.TrimSpace(part); p != "" {
					archs = append(archs, p)
				}
			}
		}
		header := detectPrimaryHeader(libDir, ent.Name(), name, props["includes"])
		if header == "" {
			continue
		}
		out = append(out, LibraryInfo{
			Dir:           ent.Name(),
			Name:          name,
			Version:       props["version"],
			Author:        props["author"],
			Sentence:      props["sentence"],
			Category:      props["category"],
			Architectures: archs,
			Header:        header,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func parseLibraryProperties(path string) map[string]string {
	res := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return res
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		res[k] = v
	}
	return res
}

func detectPrimaryHeader(libDir, dirName, propName, includesProp string) string {
	if includesProp != "" {
		for _, part := range strings.Split(includesProp, ",") {
			h := strings.TrimSpace(part)
			if strings.HasSuffix(strings.ToLower(h), ".h") || strings.HasSuffix(strings.ToLower(h), ".hpp") {
				return h
			}
		}
	}

	searchDir := filepath.Join(libDir, "src")
	if info, err := os.Stat(searchDir); err != nil || !info.IsDir() {
		searchDir = libDir
	}
	entries, err := os.ReadDir(searchDir)
	if err != nil {
		return ""
	}
	var headers []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		n := ent.Name()
		lower := strings.ToLower(n)
		if strings.HasSuffix(lower, ".h") || strings.HasSuffix(lower, ".hpp") {
			headers = append(headers, n)
		}
	}
	if len(headers) == 0 {
		return ""
	}
	sort.Strings(headers)

	// 1. Exact match to directory name or normalized property name (including stripping "_Library" suffix)
	dirTrim := strings.TrimSuffix(strings.ToLower(dirName), "_library")
	propUnder := strings.ToLower(strings.ReplaceAll(propName, " ", "_"))
	propTrim := strings.TrimSuffix(propUnder, "_library")
	candidates := []string{
		strings.ToLower(dirName) + ".h",
		dirTrim + ".h",
		propUnder + ".h",
		propTrim + ".h",
		strings.ToLower(strings.ReplaceAll(propName, " ", "")) + ".h",
	}
	for _, cand := range candidates {
		for _, h := range headers {
			if strings.ToLower(h) == cand {
				return h
			}
		}
	}

	// 2. Prefer shortest public-looking header (e.g. "DHT.h" over "DHT_U.h")
	best := headers[0]
	for _, h := range headers {
		low := strings.ToLower(h)
		if strings.Contains(low, "internal") || strings.Contains(low, "private") || strings.Contains(low, "config") {
			continue
		}
		if len(h) < len(best) {
			best = h
		}
	}
	return best
}
