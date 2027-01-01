package compiler

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// The main worker has a separate audited SDK root for each core version.
// Do not guess which recipe the CLI would pick from an ambiguous installation.
func cliRecipeDir(baseDir string, spec boards.Spec) string {
	root := filepath.Join(baseDir, spec.PlatSubdir)
	if platform, ok := boards.ExtendedPlatform(spec.BaseFQBN); ok {
		return filepath.Join(root, platform.Core)
	}
	// STM32's persisted CLI seeds require unchanged customBuildProperties.
	if spec.ArchPool != boards.PoolAVR && !spec.ArchPool.IsESP32() {
		return ""
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || !boards.IsValidCoreVersion(entries[0].Name()) {
		return ""
	}
	return filepath.Join(root, entries[0].Name())
}

// Wrap only the pinned SDK's C/C++ compilation recipes. Keep discovery,
// generated headers, prototypes, linking and packaging under the CLI.
func (r *Runner) prepareCLIIncremental(in CompileInput, jobDir, cacheDir string, args []string) (*unitSession, []string) {
	if !r.cfg.Incremental || !r.cfg.Sandbox.EnableBwrap || in.StandardLink {
		return nil, args
	}
	for name := range in.Input.Files {
		if strings.EqualFold(name, "build_opt.h") {
			return nil, args
		}
	}
	dir := cliRecipeDir(r.cfg.BaseDir, in.Input.Spec)
	if dir == "" {
		return nil, args
	}
	recipes := cliRecipes(dir, in.Input.Spec.ArchPool.IsESP32())
	if len(recipes) == 0 {
		return nil, args
	}
	r.stageCLICore(in.Input, dir, cacheDir)
	u := r.beginUnits(in, jobDir, len(recipes))
	if u == nil {
		return nil, args
	}
	for _, recipe := range recipes {
		key, value, _ := strings.Cut(recipe, "=")
		args = append(args, "--build-property", key+"="+u.prefix("hits")+value)
	}
	return u, args
}

func cliRecipes(dir string, esp32 bool) []string {
	path := filepath.Join(dir, "platform.txt")
	local := filepath.Join(dir, "platform.local.txt")
	if st, err := os.Lstat(local); err == nil {
		// Both audited ESP32 cores replace the full pair of recipes. Never
		// fall back to the stock flags when an override is incomplete.
		if !esp32 || !st.Mode().IsRegular() {
			return nil
		}
		path = local
	} else if !os.IsNotExist(err) {
		return nil
	}
	data, err := limitedRead(path, 256<<10)
	if err != nil {
		return nil
	}
	return parseCLIRecipes(string(data))
}

// Only accept the single-line, unambiguous forms in the audited platforms.
func parseCLIRecipes(data string) []string {
	lines := strings.Split(data, "\n")
	var recipes []string
	for _, lang := range []string{"c", "cpp"} {
		key := "recipe." + lang + ".o.pattern"
		prefix := key + `="{compiler.path}{compiler.` + lang + `.cmd}" `
		var recipe string
		for _, line := range lines {
			line = strings.TrimSpace(line)
			name, _, _ := strings.Cut(line, "=")
			if strings.TrimSpace(name) != key {
				continue
			}
			if recipe != "" || !strings.HasPrefix(line, prefix) || strings.HasSuffix(line, "\\") ||
				!strings.Contains(line, `"{source_file}"`) || !strings.Contains(line, `"{object_file}"`) {
				return nil
			}
			recipe = line
		}
		if recipe == "" {
			return nil
		}
		recipes = append(recipes, recipe)
	}
	return recipes
}
