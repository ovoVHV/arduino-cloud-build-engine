package compiler

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLibraryCacheVerifiesAndReplacesOutputs(t *testing.T) {
	for _, name := range []string{"object.o", "archive.a"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			final := filepath.Join(root, "library")
			path := filepath.Join(final, name)
			lib := &LibraryInfo{Key: "core:example", ContentHash: "source-hash"}
			meta := runtimeLibMeta{ContentHash: lib.ContentHash, DotALinkage: filepath.Ext(name) == ".a"}
			if meta.DotALinkage {
				meta.ArchivePath = path
			} else {
				meta.ObjFiles = []string{path}
			}
			publish := func() {
				t.Helper()
				stage, err := os.MkdirTemp(root, ".stage_")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(stage, name), []byte("good"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := publishRuntimeLibrary(context.Background(), stage, final, lib, meta, ""); err != nil {
					t.Fatal(err)
				}
				if _, ok := loadRuntimeLibArtifact(final, lib, ""); !ok {
					t.Fatal("healthy library not reused")
				}
			}
			publish()
			original, err := digestLibraryOutput(path)
			if err != nil {
				t.Fatal(err)
			}
			if validLibraryOutputs("", meta.DotALinkage, meta.ArchivePath, meta.ObjFiles, nil) {
				t.Fatal("accepted legacy metadata without hashes")
			}
			for _, body := range []string{"evil", "cut", ""} {
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				if _, ok := loadRuntimeLibArtifact(final, lib, ""); ok ||
					validLibraryOutputs("", meta.DotALinkage, meta.ArchivePath, meta.ObjFiles, []libraryFileDigest{original}) {
					t.Fatal("reused damaged linker input")
				}
				publish()
			}
		})
	}
}
