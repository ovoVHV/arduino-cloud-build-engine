// Package manifestfile reads immutable BoM JSON in either its original or
// background-packed form. All public lengths and checksums refer to JSON.
package manifestfile

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"os"
)

// Only pack manifests within this limit. Plain legacy files remain readable.
const MaxSize = 64 << 20

func Packed(f *os.File) (bool, error) {
	var magic [2]byte
	_, err := f.ReadAt(magic[:], 0)
	if err == io.EOF {
		return false, nil
	}
	return magic == [2]byte{0x1f, 0x8b}, err
}

func Open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	packed, err := Packed(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !packed {
		return f, nil
	}
	buf := bufio.NewReader(f)
	z, err := gzip.NewReader(buf)
	if err != nil {
		f.Close()
		return nil, err
	}
	z.Multistream(false)
	return &reader{file: f, buf: buf, z: z, left: MaxSize}, nil
}

type reader struct {
	file *os.File
	buf  *bufio.Reader
	z    *gzip.Reader
	left int
}

func (r *reader) Read(p []byte) (int, error) {
	// Read one extra byte at the limit to distinguish overflow from a valid
	// stream whose checksum and EOF are delivered on the next Read.
	if len(p) > r.left+1 {
		p = p[:r.left+1]
	}
	n, err := r.z.Read(p)
	if n > r.left {
		return 0, errors.New("packed manifest exceeds size limit")
	}
	r.left -= n
	if err == io.EOF {
		if _, tail := r.buf.Peek(1); tail != io.EOF {
			return n, errors.New("trailing or unreadable bytes after packed manifest")
		}
	}
	return n, err
}

func (r *reader) Close() error {
	return errors.Join(r.z.Close(), r.file.Close())
}

func ReadFile(path string) ([]byte, error) {
	f, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
