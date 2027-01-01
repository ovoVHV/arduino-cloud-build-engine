package compiler

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Wrap only the pinned SDK's C/C++ compilation recipes. Keep discovery,
// generated headers, prototypes, linking and packaging under the CLI.
func (r *Runner) extendedUnits(in CompileInput, jobDir string, args []string) (*unitSession, []string) {
	spec := in.Input.Spec
	platform, ok := boards.ExtendedPlatform(spec.BaseFQBN)
	if !ok || !r.cfg.Incremental {
		return nil, args
	}
	dir := filepath.Join(r.cfg.BaseDir, spec.PlatSubdir, platform.Core)
	if _, err := os.Lstat(filepath.Join(dir, "platform.local.txt")); !os.IsNotExist(err) {
		return nil, args
	}
	data, err := limitedRead(filepath.Join(dir, "platform.txt"), 256<<10)
	if err != nil {
		return nil, args
	}
	recipes := extendedRecipes(string(data))
	if len(recipes) == 0 {
		return nil, args
	}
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

// Only accept the single-line, unambiguous forms in the audited platforms.
func extendedRecipes(data string) []string {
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
