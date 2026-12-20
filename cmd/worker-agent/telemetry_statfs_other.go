//go:build !linux

package main

func readFSUsage(string) (float64, int) {
	return 0, 0
}
