// Package keylock bounds the number of mutexes retained by immutable stores.
package keylock

import (
	"hash/maphash"
	"sync"
)

var seed = maphash.MakeSeed()

// Stripes needs no initialization. Collisions serialize unrelated writes.
type Stripes [256]sync.Mutex

func (s *Stripes) For(key string) *sync.Mutex {
	return &s[maphash.String(seed, key)%uint64(len(s))]
}
