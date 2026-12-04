//go:build !windows

package utils

import "os"

// AtomicReplaceFile atomically replaces destination with source.
func AtomicReplaceFile(source, destination string) error {
	return atomicReplaceFile(source, destination)
}

func atomicReplaceFile(source, destination string) error {
	return os.Rename(source, destination)
}
