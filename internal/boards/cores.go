package boards

import (
	"fmt"
	"regexp"
	"strings"
)

// CoreOption describes one selectable Arduino platform core version exposed by /v1/boards.
type CoreOption struct {
	Version   string `json:"version"`
	Label     string `json:"label"`
	Summary   string `json:"summary,omitempty"`
	IsDefault bool   `json:"is_default,omitempty"`
}

var validCoreVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9]+)?$`)

// IsValidCoreVersion reports whether ver is a clean semantic platform version string.
func IsValidCoreVersion(ver string) bool {
	return validCoreVersionRe.MatchString(strings.TrimSpace(ver))
}

func describeESP32Core(ver string, isDefault bool) CoreOption {
	opt := CoreOption{
		Version:   ver,
		Label:     "ESP32 Core " + ver,
		IsDefault: isDefault,
	}
	switch {
	case strings.HasPrefix(ver, "3."):
		opt.Summary = "经典 BLE / 强生态兼容"
	case strings.HasPrefix(ver, "4."):
		opt.Summary = "IDF 6 · 新 BLE.h / Matter"
	default:
		opt.Summary = "ESP32 Arduino Core"
	}
	return opt
}

// DefaultESP32Core matches the single SDK installed by deploy/scripts/prepare-worker-env.sh.
const DefaultESP32Core = "4.0.0"

// ParseESP32CoreVersions parses a comma-separated list of ESP32 core versions
// (e.g. "3.3.13,4.0.0"). The first valid entry becomes the default core version.
func ParseESP32CoreVersions(spec string) ([]CoreOption, error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return nil, nil
	}
	seen := make(map[string]bool)
	var out []CoreOption
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		if !IsValidCoreVersion(v) {
			return nil, fmt.Errorf("boards: invalid ESP32 core version %q", v)
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, describeESP32Core(v, len(out) == 0))
	}
	return out, nil
}
