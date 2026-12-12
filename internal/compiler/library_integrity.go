package compiler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/keylock"
)

type libraryFileDigest struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Always read the actual linker input, even when mtime and size are unchanged.
func digestLibraryOutput(path string) (libraryFileDigest, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return libraryFileDigest{}, fmt.Errorf("invalid library artifact %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return libraryFileDigest{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n != info.Size() {
		return libraryFileDigest{}, fmt.Errorf("incomplete library artifact %s", path)
	}
	return libraryFileDigest{filepath.Base(path), n, hex.EncodeToString(h.Sum(nil))}, nil
}

func libraryOutputs(archive bool, path string, objects []string) []string {
	if archive && path != "" && len(objects) == 0 {
		return []string{path}
	}
	if !archive && path == "" {
		return objects
	}
	return nil
}

func validLibraryOutputs(dir string, archive bool, path string, objects []string, want []libraryFileDigest) bool {
	files := libraryOutputs(archive, path, objects)
	if len(files) == 0 || len(files) != len(want) {
		return false
	}
	for i, file := range files {
		if dir != "" && filepath.Dir(file) != filepath.Clean(dir) {
			return false
		}
		if got, err := digestLibraryOutput(file); err != nil || got != want[i] {
			return false
		}
	}
	return true
}

func publishRuntimeLibrary(ctx context.Context, stage, final string, lib *LibraryInfo, meta runtimeLibMeta, bind string) (*CompiledLibraryArtifact, error) {
	for _, path := range libraryOutputs(meta.DotALinkage, meta.ArchivePath, meta.ObjFiles) {
		digest, err := digestLibraryOutput(filepath.Join(stage, filepath.Base(path)))
		if err != nil {
			return nil, err
		}
		meta.Artifacts = append(meta.Artifacts, digest)
	}
	if len(meta.Artifacts) == 0 {
		return nil, fmt.Errorf("no library artifacts for %s", lib.Key)
	}
	raw, err := json.Marshal(&meta)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "meta.json"), raw, 0o644); err != nil {
		return nil, err
	}

	// Compile in parallel; serialize only the recheck and replacement across workers.
	unlock, err := keylock.Directory(ctx, filepath.Dir(final), true)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if art, ok := loadRuntimeLibArtifact(final, lib, bind); ok {
		return art, nil
	}
	// A nonempty corrupt directory would otherwise block every future rename.
	if _, err := os.Lstat(final); err == nil {
		quarantine := stage + ".invalid"
		if err := os.Rename(final, quarantine); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		defer os.RemoveAll(quarantine)
	}
	err = os.Rename(stage, final)
	art, ok := loadRuntimeLibArtifact(final, lib, bind)
	if !ok {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("library %s failed post-publication verification", lib.Key)
	}
	art.FromCache = err != nil // another worker may have won the rename
	return art, nil
}
