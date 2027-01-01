package compiler

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// PrepareBluePillPresets runs offline only. Keep the menu matrix linear: never
// take inputs from build jobs or expand the cartesian product of board options.
func (r *Runner) PrepareBluePillPresets(ctx context.Context) error {
	digest, err := r.bluePillDigest()
	if err != nil {
		return err
	}
	if r.cfg.PresetDir == "" {
		return errors.New("missing private STM32 preset directory")
	}
	menus, _ := boards.OptionsSchema(boards.BluePillF103C8)
	options := []map[string]string{nil}
	for _, menu := range menus {
		if menu.Key == "opt" {
			for _, choice := range menu.Choices {
				options = append(options, map[string]string{"opt": choice.Value})
			}
		}
	}
	for _, wire := range []bool{false, true} {
		for _, opts := range options {
			if err := ctx.Err(); err != nil {
				return err
			}
			start := time.Now()
			seed := &bluePillSeed{digest: digest, wire: wire}
			if err := r.prepareBluePillSeed(ctx, seed, opts, true); err != nil {
				return fmt.Errorf("STM32 %v Wire=%t: %w", opts, wire, err)
			}
			log.Printf("STM32 preset %s Wire=%t files=%d duration=%s", seed.fqbn, wire, len(seed.files), time.Since(start))
		}
	}
	// Build a separate default for Wire first encountered in a later .cpp.
	// The SrcWrapper and Wire search paths must never be interchanged.
	late := &bluePillSeed{digest: digest, wire: true, lateWire: true}
	if err := r.prepareBluePillSeed(ctx, late, nil, true); err != nil {
		return fmt.Errorf("STM32 late Wire: %w", err)
	}
	return nil
}

func (r *Runner) bluePillPreset(s *bluePillSeed) (string, string) {
	key := fmt.Sprintf("stm32-v1|%q|%q|%q|%t", r.cfg.BaseDir, s.digest, s.fqbn, s.wire)
	if s.lateWire {
		key += "|srcwrapper-first"
	}
	return filepath.Join(r.cfg.PresetDir, fmt.Sprintf("stm32-%x.seed", sha256.Sum256([]byte(key)))), key
}

// Bind the entire compressed file map (including paths) to this exact SDK,
// target and library graph. Publish only complete files by atomic rename.
func (r *Runner) saveBluePillSeed(s *bluePillSeed) error {
	path, key := r.bluePillPreset(s)
	if err := os.MkdirAll(r.cfg.PresetDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(r.cfg.PresetDir, ".stm32-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	sum := sha256.New()
	io.WriteString(sum, key)
	w := gzip.NewWriter(io.MultiWriter(f, sum))
	if err := json.NewEncoder(w).Encode(s.files); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if _, err := f.Write(sum.Sum(nil)); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (r *Runner) loadBluePillSeed(s *bluePillSeed) bool {
	if r.cfg.PresetDir == "" {
		return false
	}
	path, key := r.bluePillPreset(s)
	data, err := limitedRead(path, maxSeedBytes)
	if err != nil || len(data) <= sha256.Size {
		return false
	}
	payload := data[:len(data)-sha256.Size]
	sum := sha256.New()
	io.WriteString(sum, key)
	sum.Write(payload)
	if !bytes.Equal(data[len(payload):], sum.Sum(nil)) {
		return false
	}
	rd, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return false
	}
	defer rd.Close()
	raw, err := io.ReadAll(io.LimitReader(rd, maxSeedBytes+1))
	var files map[string][]byte
	if err != nil || len(raw) > maxSeedBytes || json.Unmarshal(raw, &files) != nil || len(files) == 0 || len(files) > bluePillSeedFiles {
		return false
	}
	left := bluePillSeedBytes
	for name, b := range files {
		left -= len(b)
		if left < 0 || !s.sdkFile(name) {
			return false
		}
	}
	s.files = files
	return true
}
