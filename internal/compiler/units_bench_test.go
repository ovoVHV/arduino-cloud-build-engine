package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkUnitCommit(b *testing.B) {
	for _, tc := range []struct{ files, size int }{{3, 8192}, {64, 65536}} {
		b.Run(fmt.Sprintf("%dx%d", tc.files, tc.size), func(b *testing.B) {
			u := &unitSession{store: &unitStore{}, dir: b.TempDir()}
			dir := filepath.Join(u.dir, "a", "b")
			if err := os.MkdirAll(dir, 0700); err != nil {
				b.Fatal(err)
			}
			data := make([]byte, tc.size)
			for i := 0; i < tc.files; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032xR", i)), data, 0600); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				u.commit()
			}
			b.StopTimer()
			if got := u.store.load(u.scope); got == nil || got.bytes != tc.files*tc.size {
				b.Fatal("incomplete cache entry")
			}
		})
	}
}
