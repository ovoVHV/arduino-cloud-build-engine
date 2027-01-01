package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestCLIRecipeDir(t *testing.T) {
	for _, id := range []string{"arduino:avr:nano", "esp32:esp32:esp32c3", boards.BluePillF103C8, boards.Pico} {
		in, err := boards.ValidateAndNormalize(id, nil, "void setup(){} void loop(){}", nil)
		if err != nil {
			t.Fatal(err)
		}
		base := t.TempDir()
		root := filepath.Join(base, in.Spec.PlatSubdir)
		if p, ok := boards.ExtendedPlatform(id); ok {
			if cliRecipeDir(base, in.Spec) != filepath.Join(root, p.Core) {
				t.Fatal("lost pinned extended core")
			}
			continue
		}
		if cliRecipeDir(base, in.Spec) != "" {
			t.Fatal("missing platform accepted")
		}
		dir := filepath.Join(root, "1.2.3")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		want := dir
		if id == boards.BluePillF103C8 {
			want = ""
		}
		if got := cliRecipeDir(base, in.Spec); got != want {
			t.Fatalf("%s: got %q, want %q", id, got, want)
		}
		if err := os.Mkdir(filepath.Join(root, "1.2.4"), 0755); err != nil {
			t.Fatal(err)
		}
		if cliRecipeDir(base, in.Spec) != "" {
			t.Fatal("ambiguous SDK accepted")
		}
	}
}

func TestCLIRecipes(t *testing.T) {
	const c = `recipe.c.o.pattern="{compiler.path}{compiler.c.cmd}" {compiler.c.flags} -o "{object_file}" "{source_file}"`
	const cpp = `recipe.cpp.o.pattern="{compiler.path}{compiler.cpp.cmd}" -DCPU={build.f_cpu} "{source_file}" -o "{object_file}"`
	const both = "# pinned platform\r\n" + cpp + "\r\nrecipe.S.o.pattern=unrelated\r\n" + c
	if got := parseCLIRecipes(both); len(got) != 2 || got[0] != c || got[1] != cpp {
		t.Fatalf("altered command: %q", got)
	}
	for _, unsupported := range []string{
		c, cpp, both + "\n" + c, both + "\nrecipe.cpp.o.pattern = custom",
		both + "\\\ncontinued", strings.Replace(both, "{compiler.path}", "/custom/", 1),
		strings.Replace(both, "{source_file}", "other.cpp", 1),
	} {
		if parseCLIRecipes(unsupported) != nil {
			t.Errorf("unsupported recipe accepted: %q", unsupported)
		}
	}
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("platform.txt", both)
	if len(cliRecipes(dir, false)) != 2 {
		t.Fatal("stock recipes missing")
	}
	write("platform.local.txt", c)
	if cliRecipes(dir, true) != nil {
		t.Fatal("partial override mixed with stock flags")
	}
	override := strings.ReplaceAll(both, " -o ", " -g0 -o ")
	write("platform.local.txt", override)
	if cliRecipes(dir, false) != nil {
		t.Fatal("accepted local overrides on non-ESP32 platform")
	}
	if got := cliRecipes(dir, true); len(got) != 2 || !strings.Contains(got[0], "-g0") || !strings.Contains(got[1], "-g0") {
		t.Fatal("ESP32 effective recipe flags not preserved")
	}
}

func TestCLIUnitAccounting(t *testing.T) {
	u := &unitSession{dir: t.TempDir(), store: &unitStore{}}
	const stats = "# /work/cache/foo.cpp\npreprocessed_cache_hit\n# /work/cache/bar.c\npreprocessed_cache_miss\ncache_miss\ncalled_for_preprocessing\n"
	if err := os.WriteFile(filepath.Join(u.dir, "hits"), []byte(stats), 0600); err != nil {
		t.Fatal(err)
	}
	if hits := u.commit(); hits != 1 || u.seq != 2 || u.store.bytes != 0 {
		t.Fatalf("wrong counters or stats stored as objects: %d/%d, %d bytes", hits, u.seq, u.store.bytes)
	}
}
