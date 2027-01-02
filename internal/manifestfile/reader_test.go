package manifestfile

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPackedIntegrity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.json")
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write([]byte("test"))
	z.Close()
	data := buf.Bytes()
	bad := bytes.Clone(data)
	bad[len(bad)-8] ^= 1
	for _, damaged := range [][]byte{data[:3], data[:len(data)-1], bad, append(bytes.Clone(data), 0), append(bytes.Clone(data), data...)} {
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFile(path); err == nil {
			t.Fatal("accepted damaged or concatenated stream")
		}
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{3, 4} {
		f, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		f.(*reader).left = size
		_, err = io.Copy(io.Discard, f)
		f.Close()
		if (err != nil) != (size < 4) {
			t.Fatalf("size cap %d: %v", size, err)
		}
	}
}
