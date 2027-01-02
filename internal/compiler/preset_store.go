package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// One atomic snapshot per fixed preset, outside the sandbox and normal GC.
// Include the core tier only. Never snapshot sketch files or arbitrary paths.
var presetFiles = []string{"profile.json", "core.a", "bootloader.bin", "partitions.bin",
	"split/core/base.sym.elf", "split/core/base_segments.bin", "split/core/integrity.json",
	"split/core/meta.json", "split/core/overlay_entry.o", "split/core/overlay.ld",
	"build_opt.h", "file_opts"}

const maxSeedBytes = 64 << 20

var pchFiles = []string{"meta.json", "combo.h", "combo.h.gch"}
var pixelFiles = []string{"meta.json", "libAdafruit_NeoPixel.a"}
var oledFiles = []string{"meta.json", "libU8g2.a"}

func oledArchive(chip, dir string) bool {
	return chip == "esp32s3" && strings.HasPrefix(filepath.Base(dir), "esp32s3_U8g2_")
}

func (r *Runner) presetPath(chip string) string {
	if r.cfg.PresetDir == "" || (chip != "esp32s3" && chip != "esp32c3") {
		return ""
	}
	// A different SDK installation cannot displace the current core's snapshot.
	base := sha256.Sum256([]byte(r.cfg.BaseDir))
	return filepath.Join(r.cfg.PresetDir, fmt.Sprintf("%s-%x-v1.seed", chip, base[:8]))
}

func limitedRead(path string, limit int) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil, errors.New("invalid seed file")
	}
	return readSizedFile(path, st)
}

// These are completed compiler outputs. Allocate exactly once, and reject a
// short read, replacement or size change instead of caching partial contents.
func readSizedFile(path string, st os.FileInfo) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, st.Size())
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, errors.New("incomplete seed read")
	}
	got, err := f.Stat()
	if err != nil || !os.SameFile(st, got) || got.Size() != st.Size() || !got.ModTime().Equal(st.ModTime()) {
		return nil, errors.New("seed file changed during read")
	}
	return b, nil
}

var standardPresetFiles = []string{"profile.json", "core.a", "bootloader.bin", "partitions.bin", "build_opt.h", "file_opts"}

func (r *Runner) profileBundle(chip string) (string, []string) {
	path := r.presetPath(chip)
	if path != "" && !r.cfg.EnableSplitLink {
		return path + ".standard", standardPresetFiles
	}
	return path, presetFiles
}

// Snapshot only after a verified fast-path compile. Key includes the audited
// environment, compiler options, template digest and exact install prefix.
func (r *Runner) SavePreset(input *boards.NormalizedInput) error {
	path, files := r.profileBundle(input.Spec.Chip)
	if path == "" {
		return nil
	}
	if !r.CanWarmPreset(input.Spec.BaseFQBN) {
		return errors.New("unaudited preset")
	}
	unpin, err := r.pinRuntime()
	if err != nil {
		return err
	}
	defer unpin()
	opts, _ := splitBoardOptions(input.Spec.Chip, input.BoardOptions)
	normalized, err := boards.ValidateAndNormalize(input.Spec.BaseFQBN, opts, "", input.Files)
	if err != nil {
		return err
	}
	base, err := loadFastPathProfile(r.cfg.BaseDir, input.Spec)
	if err != nil {
		return err
	}
	key := r.dynamicProfileKey(base, r.cfg.BaseDir, normalized)
	root, tmp := r.resolveRuntimeCacheRoot()
	if tmp {
		return errors.New("cannot snapshot temporary cache")
	}
	return saveBundle(path, key, filepath.Join(root, "profiles", key), files)
}

// Hash the key, lengths and file contents together. Stream the large PCH
// instead of materializing a full second copy of it in the worker heap.
// A zero length is valid; one plus the length distinguishes missing files.
func saveBundle(path, key, source string, names []string) error {
	if readBundle(path, key, "", names) == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".seed-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	sum := sha256.New()
	w := io.MultiWriter(f, sum)
	if _, err = io.WriteString(w, key+"\n"); err != nil {
		return err
	}
	left := int64(maxSeedBytes)
	for _, name := range names {
		p := filepath.Join(source, name)
		st, e := os.Lstat(p)
		if os.IsNotExist(e) && (name == "build_opt.h" || name == "file_opts") {
			if err := binary.Write(w, binary.BigEndian, uint64(0)); err != nil {
				return err
			}
			continue
		}
		if e != nil {
			return e
		}
		if !st.Mode().IsRegular() || st.Size() > left {
			return errors.New("bad seed entry")
		}
		left -= st.Size()
		if err := binary.Write(w, binary.BigEndian, uint64(st.Size()+1)); err != nil {
			return err
		}
		src, e := os.Open(p)
		if e != nil {
			return e
		}
		_, err = io.CopyN(w, src, st.Size())
		src.Close()
		if err != nil {
			return err
		}
	}
	if _, err = f.Write(sum.Sum(nil)); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readBundle(path, key, dst string, names []string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	src := io.TeeReader(f, sum)
	b := make([]byte, len(key)+1)
	if _, err = io.ReadFull(src, b); err != nil || string(b) != key+"\n" {
		return errors.New("different preset")
	}
	left := uint64(maxSeedBytes)
	for _, name := range names {
		var n uint64
		if err = binary.Read(src, binary.BigEndian, &n); err != nil {
			return err
		}
		if n == 0 && (name == "build_opt.h" || name == "file_opts") {
			continue
		}
		if n == 0 || n-1 > left {
			return errors.New("invalid seed length")
		}
		n--
		left -= n
		if dst == "" {
			if _, err = io.CopyN(io.Discard, src, int64(n)); err != nil {
				return err
			}
			continue
		}
		p := filepath.Join(dst, name)
		if err = os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return err
		}
		out, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			return e
		}
		_, err = io.CopyN(out, src, int64(n))
		e = out.Close()
		if err != nil {
			return err
		}
		if e != nil {
			return e
		}
	}
	digest, err := io.ReadAll(io.LimitReader(f, sha256.Size+1))
	if err != nil || !bytes.Equal(digest, sum.Sum(nil)) {
		return errors.New("seed digest mismatch")
	}
	return nil
}

func restoreBundle(path, key, dest string, names []string) bool {
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return false
	}
	if _, err := os.Stat(path); err != nil {
		return false
	}
	if os.MkdirAll(filepath.Dir(dest), 0755) != nil {
		return false
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".restore-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tmp)
	if readBundle(path, key, tmp, names) != nil {
		return false
	}
	return os.Rename(tmp, dest) == nil
}

func (r *Runner) restorePreset(chip, key, dest string) bool {
	path, files := r.profileBundle(chip)
	if path == "" || !restoreBundle(path, key, dest, files) {
		return false
	}
	invalidateSplitTierListCache(filepath.Join(dest, "split"))
	log.Printf("preset %s restored verified profile (split=%t)", chip, r.cfg.EnableSplitLink)
	return true
}

func (r *Runner) auxSeed(chip, dir string, save bool) error {
	if dir == "" || r.cfg.PresetDir == "" {
		return nil
	}
	kind := filepath.Base(filepath.Dir(dir))
	names := pchFiles
	switch kind {
	case "libs":
		names = pixelFiles
		if oledArchive(chip, dir) {
			names = oledFiles
			kind = "libs.u8g2"
		}
	case "pch":
	default:
		return nil
	}
	path := r.presetPath(chip)
	digest, ok := r.environment.Load("esp32:esp32:" + chip)
	if path == "" || !ok {
		return nil
	}
	key := fmt.Sprintf("%v/%s", digest, filepath.Base(dir))
	path += "." + kind
	if save {
		return saveBundle(path, key, dir, names)
	}
	if restoreBundle(path, key, dir, names) {
		log.Printf("preset %s restored verified %s", chip, kind)
	}
	return nil
}
