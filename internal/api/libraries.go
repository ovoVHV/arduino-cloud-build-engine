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

// ScanLibrariesDir reads installed Arduino libraries from root for API and SEO pages.
func ScanLibrariesDir(root string) []LibraryInfo {
	return scanLibrariesDir(root)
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
	searchDir := filepath.Join(libDir, "src")
	if info, err := os.Stat(searchDir); err != nil || !info.IsDir() {
		searchDir = libDir
	}
	var headers []string
	headerSet := map[string]string{} // lowercase -> actual filename in searchDir
	if entries, err := os.ReadDir(searchDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			n := ent.Name()
			lower := strings.ToLower(n)
			if strings.HasSuffix(lower, ".h") || strings.HasSuffix(lower, ".hpp") {
				headers = append(headers, n)
				headerSet[lower] = n
			}
		}
	}
	sort.Strings(headers)

	// Build normalized base names and exact candidate header filenames (including *lib.h like U8g2lib.h / TimeLib.h,
	// as well as hyphen/platform-prefix-stripped names like ESP32-BLE-Gamepad -> BleGamepad.h).
	dirLow := strings.ToLower(dirName)
	dirTrim := strings.TrimSuffix(dirLow, "_library")
	propUnder := strings.ToLower(strings.ReplaceAll(propName, " ", "_"))
	propTrim := strings.TrimSuffix(propUnder, "_library")
	propCompact := strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(propName))
	dirCompact := strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(dirName))
	rawBases := []string{dirLow, dirTrim, propUnder, propTrim, propCompact, dirCompact}
	bases := make([]string, 0, len(rawBases)*2)
	for _, b := range rawBases {
		if b == "" {
			continue
		}
		bases = append(bases, b)
		for _, pfx := range []string{"esp32_", "esp32-", "esp32", "arduino_", "arduino-", "arduino"} {
			if rest := strings.TrimPrefix(b, pfx); rest != b && len(rest) >= 4 {
				bases = append(bases, rest)
			}
		}
	}
	candidates := make([]string, 0, len(bases)*4)
	candSet := make(map[string]bool, len(bases)*4)
	for _, b := range bases {
		if b == "" {
			continue
		}
		for _, suf := range []string{".h", ".hpp", "lib.h", "lib.hpp"} {
			c := b + suf
			if !candSet[c] {
				candSet[c] = true
				candidates = append(candidates, c)
			}
		}
	}

	// 1. Respect library.properties `includes=` when present, preferring headers that actually exist
	// in this library (so dependency headers listed first, e.g. ModbusADU.h in ModbusRTUComm, are skipped).
	if includesProp != "" {
		var incHeaders []string
		for _, part := range strings.Split(includesProp, ",") {
			h := strings.TrimSpace(part)
			low := strings.ToLower(h)
			if strings.HasSuffix(low, ".h") || strings.HasSuffix(low, ".hpp") {
				incHeaders = append(incHeaders, h)
			}
		}
		if len(incHeaders) > 0 {
			for _, h := range incHeaders {
				low := strings.ToLower(h)
				if actual, ok := headerSet[low]; ok && candSet[low] {
					return actual
				}
			}
			for _, h := range incHeaders {
				if actual, ok := headerSet[strings.ToLower(h)]; ok {
					return actual
				}
			}
			return incHeaders[0]
		}
	}

	if len(headers) == 0 {
		return ""
	}

	// 2. Exact match to directory/property name (including .hpp and *lib.h such as U8g2 -> U8g2lib.h).
	for _, cand := range candidates {
		if actual, ok := headerSet[cand]; ok {
			return actual
		}
	}

	// 3. Prefer public headers that start with a library base/token (e.g. U8g2* over MUIU8g2.h),
	// breaking ties by matching model-number suffixes from the library name (e.g. MCP23017 -> MCP23X17.h),
	// then shortest filename (e.g. DHT.h over DHT_U.h).
	modelSuffixes := extractNumericSuffixes(propName)
	var publicHeaders []string
	for _, h := range headers {
		low := strings.ToLower(h)
		if strings.Contains(low, "internal") || strings.Contains(low, "private") || strings.Contains(low, "config") {
			continue
		}
		publicHeaders = append(publicHeaders, h)
	}
	if len(publicHeaders) == 0 {
		return headers[0]
	}

	hasBasePrefix := func(h string) bool {
		low := strings.ToLower(h)
		stem := strings.TrimSuffix(strings.TrimSuffix(low, ".hpp"), ".h")
		for _, b := range bases {
			if len(b) >= 3 && strings.HasPrefix(stem, b) {
				return true
			}
		}
		return false
	}
	hasModelMatch := func(h string) bool {
		low := strings.ToLower(h)
		stem := strings.TrimSuffix(strings.TrimSuffix(low, ".hpp"), ".h")
		for _, num := range modelSuffixes {
			if strings.Contains(stem, num) {
				return true
			}
		}
		return false
	}

	best := publicHeaders[0]
	bestPref := hasBasePrefix(best)
	bestModel := hasModelMatch(best)
	for _, h := range publicHeaders[1:] {
		pref := hasBasePrefix(h)
		model := hasModelMatch(h)
		better := false
		if pref != bestPref {
			better = pref
		} else if len(h) != len(best) {
			better = len(h) < len(best)
		} else if model != bestModel {
			better = model
		}
		if better {
			best = h
			bestPref = pref
			bestModel = model
		}
	}
	return best
}

// extractNumericSuffixes extracts significant digit runs (and their last 2 digits for chip families
// like "MCP23017" -> "23017", "17") so family libraries prefer the matching device header.
func extractNumericSuffixes(name string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			s := cur.String()
			out = append(out, s)
			if len(s) >= 4 {
				out = append(out, s[len(s)-2:])
			}
		}
		cur.Reset()
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= '0' && c <= '9' {
			cur.WriteByte(c)
		} else {
			flush()
		}
	}
	flush()
	return out
}
