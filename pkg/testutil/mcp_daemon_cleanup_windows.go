//go:build windows

package testutil

func reapIfDirectChild(_ int) bool { return false }
