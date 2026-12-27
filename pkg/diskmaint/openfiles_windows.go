//go:build windows

package diskmaint

import "syscall"

func currentUID() int { return -1 }

func currentPID() int { return syscall.Getpid() }

// ownerUID cannot be determined on Windows; procfs scanning is unused there.
func ownerUID(string) (int, bool) { return 0, false }
