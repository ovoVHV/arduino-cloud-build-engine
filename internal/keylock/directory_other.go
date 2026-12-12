//go:build !linux && !darwin && !freebsd

package keylock

import "context"

const CrossProcess = false

var local Stripes

func Directory(ctx context.Context, path string, _ bool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mu := local.For(path)
	mu.Lock()
	return mu.Unlock, nil
}
