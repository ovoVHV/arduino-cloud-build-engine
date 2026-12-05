package compiler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestResolveLibraryOwnDepsCombinationIndependentAndInvalidatesOnRealDepChange(t *testing.T) {
	base := t.TempDir()
	userLibs := filepath.Join(base, "user", "libraries")

	writeLib := func(dir, props, hdrName, hdrBody, cppName, cppBody string) {
		t.Helper()
		root := filepath.Join(userLibs, dir)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(root, "library.properties"), []byte(props), 0o644)
		_ = os.WriteFile(filepath.Join(root, hdrName), []byte(hdrBody), 0o644)
		if cppName != "" {
			_ = os.WriteFile(filepath.Join(root, cppName), []byte(cppBody), 0o644)
		}
	}

	// LibDep: real dependency of LibMain
	writeLib("LibDep", "name=LibDep\narchitectures=*\n", "LibDep.h", "#pragma once\nint depVal();\n", "LibDep.cpp", "#include \"LibDep.h\"\nint depVal(){return 1;}\n")
	// LibMain: depends on LibDep
	writeLib("LibMain", "name=LibMain\narchitectures=*\ndepends=LibDep\n", "LibMain.h", "#pragma once\n#include <LibDep.h>\nint mainVal();\n", "LibMain.cpp", "#include \"LibMain.h\"\nint mainVal(){return depVal()+1;}\n")
	// LibUnrelated: totally unrelated library in user/libraries
	writeLib("LibUnrelated", "name=LibUnrelated\narchitectures=*\n", "LibUnrelated.h", "#pragma once\nint otherVal();\n", "LibUnrelated.cpp", "#include \"LibUnrelated.h\"\nint otherVal(){return 9;}\n")

	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	prof := &FastPathProfile{Chip: "esp32s3"}

	reg1, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	libMain := reg1.pickBestLibrary("LibMain.h")
	if libMain == nil {
		t.Fatal("LibMain not found")
	}
	inc1, hash1, err := ResolveLibraryOwnDeps(libMain, prof, spec, reg1)
	if err != nil {
		t.Fatal(err)
	}
	if len(inc1) != 2 {
		t.Fatalf("expected exactly 2 include flags (LibMain + LibDep), got %v", inc1)
	}

	// Mutating LibUnrelated MUST NOT change LibMain's ownDepHash!
	_ = os.WriteFile(filepath.Join(userLibs, "LibUnrelated", "LibUnrelated.h"), []byte("#pragma once\nint otherVal2();\n"), 0o644)
	reg2, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	_, hash2, err := ResolveLibraryOwnDeps(reg2.pickBestLibrary("LibMain.h"), prof, spec, reg2)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 {
		t.Fatalf("LibMain dep hash changed when unrelated library changed: %s != %s", hash1, hash2)
	}

	// Mutating LibDep (real dependency) MUST immediately invalidate LibMain's ownDepHash!
	_ = os.WriteFile(filepath.Join(userLibs, "LibDep", "LibDep.h"), []byte("#pragma once\nint depVal(); // changed\n"), 0o644)
	reg3, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	_, hash3, err := ResolveLibraryOwnDeps(reg3.pickBestLibrary("LibMain.h"), prof, spec, reg3)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == hash3 {
		t.Fatalf("LibMain dep hash FAILED to invalidate when real dependency LibDep.h changed: %s", hash3)
	}
}
