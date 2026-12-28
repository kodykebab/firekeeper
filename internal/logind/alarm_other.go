//go:build !linux

package logind

import "time"

// alarm exists only on Linux.
type alarm struct{}

func (alarm) set(time.Time) error { return nil }
