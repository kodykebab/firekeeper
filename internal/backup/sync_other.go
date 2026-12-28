//go:build !linux

package backup

import "golang.org/x/sys/unix"

// syncFilesystem is only for tests on a developer machine.
func syncFilesystem(string) error { return unix.Sync() }
