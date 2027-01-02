// acbe-bom-pack rewrites only immutable v3 manifests, never firmware or
// metadata. Run after all readers (including GC) support packed files.
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/manifestfile"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type packer struct {
	root, local    string
	store          *storage.LocalStore
	restore, apply bool
	cutoff         time.Time
	limit, count   int
	before, after  int64
}

func main() {
	var p packer
	flag.StringVar(&p.root, "storage-dir", "", "local object store root")
	flag.StringVar(&p.local, "bom-dir", "", "local manifest directory")
	flag.BoolVar(&p.apply, "apply", false, "replace verified files (default: dry run)")
	flag.BoolVar(&p.restore, "restore", false, "restore JSON regardless of age before downgrading")
	flag.IntVar(&p.limit, "limit", 0, "maximum files to change, 0 for all")
	age := flag.Duration("min-age", 6*time.Hour, "leave recent manifests unpacked")
	flag.Parse()
	if p.limit < 0 || *age < 0 || flag.NArg() != 0 {
		log.Fatal("invalid arguments")
	}
	p.cutoff = time.Now().Add(-*age)
	err := p.run()
	fmt.Printf("apply=%t restore=%t files=%d before=%d after=%d saved=%d\n",
		p.apply, p.restore, p.count, p.before, p.after, p.before-p.after)
	if err != nil {
		log.Fatal(err)
	}
}

func (p *packer) run() error {
	for _, dir := range []string{p.local, p.root, filepath.Join(p.root, ".tmp"), filepath.Join(p.root, "meta"), filepath.Join(p.root, "objects", "bom", "v3")} {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || !filepath.IsAbs(dir) || dir == "/" || real != dir {
			return fmt.Errorf("expected an existing absolute directory without symlinks: %q", dir)
		}
	}
	var err error
	p.store, err = storage.NewLocalStore(p.root)
	if err != nil {
		return err
	}
	for _, dir := range []string{p.local, filepath.Join(p.root, "objects", "bom", "v3")} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p.limit > 0 && p.count >= p.limit {
				return fs.SkipAll
			}
			if entry.IsDir() {
				if path != dir && (dir == p.local || filepath.Dir(path) != dir || len(entry.Name()) != 2) {
					return fs.SkipDir
				}
				return nil
			}
			digest, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok {
				return nil
			}
			key, err := storage.BoMObjectKey(digest)
			if err != nil || filepath.Base(key) != entry.Name() {
				return nil
			}
			if dir == p.local {
				key = ""
			} else if path != filepath.Join(p.root, "objects", key) {
				return fmt.Errorf("unexpected shard: %s", path)
			}
			if err := p.process(path, digest, key); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%s: %w", path, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *packer) process(path, digest, key string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || stat.Nlink != 1 || info.Size() > manifestfile.MaxSize {
		return errors.New("unsafe file type, links or size")
	}
	if !p.restore && (info.ModTime().After(p.cutoff) || info.Size() < 8192) {
		return nil
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	packed, err := manifestfile.Packed(src)
	src.Close()
	if err != nil || packed != p.restore {
		return err
	}
	raw, err := manifestfile.ReadFile(path)
	if err != nil {
		return err
	}
	if err := bom.VerifyRawManifest(digest, raw); err != nil {
		return err
	}
	if key != "" {
		meta, err := p.store.Head(context.Background(), key)
		if err != nil {
			return err
		}
		if meta.Size != int64(len(raw)) || meta.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
			return errors.New("object does not match metadata")
		}
	}
	data := raw
	if !p.restore {
		var buf bytes.Buffer
		z, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err != nil {
			return err
		}
		if _, err := z.Write(raw); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		data = buf.Bytes()
		if len(data) >= len(raw) {
			return nil
		}
	}
	if p.apply {
		if err := p.replace(path, info, data, raw); err != nil {
			return err
		}
	}
	p.count++
	p.before += info.Size()
	p.after += int64(len(data))
	return nil
}

func (p *packer) replace(path string, old fs.FileInfo, data, raw []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".bom-pack-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	stat := old.Sys().(*syscall.Stat_t)
	if err := tmp.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
		return err
	}
	if err := tmp.Chmod(old.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Chtimes(tmp.Name(), old.ModTime(), old.ModTime()); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	check, err := manifestfile.ReadFile(tmp.Name())
	if err != nil || !bytes.Equal(raw, check) {
		return errors.New("staged manifest failed round trip")
	}
	// Do all expensive work outside the publication gate. GC could have
	// removed or replaced this file meanwhile; never resurrect an old object.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	unlock, err := storage.BeginSweep(ctx, p.root)
	if err != nil {
		return err
	}
	defer unlock()
	now, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(old, now) || now.Sys().(*syscall.Stat_t).Ctim != stat.Ctim {
		return errors.New("manifest changed while staging")
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return parent.Sync()
}
