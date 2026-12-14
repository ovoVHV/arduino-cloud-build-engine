//go:build !linux

package cache

import "errors"

func lock(_ string, exclusive bool) (func(), error) {
	if exclusive {
		return nil, errors.New("requires linux directory locks")
	}
	return func() {}, nil
}
func usage(string) (int, int64, error) { return 0, 0, errors.New("requires linux statfs") }
