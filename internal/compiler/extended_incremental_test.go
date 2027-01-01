package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtendedRecipes(t *testing.T) {
	const c = `recipe.c.o.pattern="{compiler.path}{compiler.c.cmd}" {compiler.c.flags} -o "{object_file}" "{source_file}"`
	const cpp = `recipe.cpp.o.pattern="{compiler.path}{compiler.cpp.cmd}" -DCPU={build.f_cpu} "{source_file}" -o "{object_file}"`
	const both = "# pinned platform\r\n" + cpp + "\r\nrecipe.S.o.pattern=unrelated\r\n" + c
	if got := extendedRecipes(both); len(got) != 2 || got[0] != c || got[1] != cpp {
		t.Fatalf("altered command: %q", got)
	}
	for _, unsupported := range []string{
		c, cpp, both + "\n" + c, both + "\nrecipe.cpp.o.pattern = custom",
		both + "\\\ncontinued", strings.Replace(both, "{compiler.path}", "/custom/", 1),
		strings.Replace(both, "{source_file}", "other.cpp", 1),
	} {
		if extendedRecipes(unsupported) != nil {
			t.Errorf("unsupported recipe accepted: %q", unsupported)
		}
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
