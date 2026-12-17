package syscallutil

import (
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Portable flock / process helpers for product builds.
// TRACK: g13-windows-cross-compile (open-core)

const (
	LockEx = 2 // syscall.LOCK_EX on unix
	LockNB = 4 // syscall.LOCK_NB on unix
	LockUn = 8 // syscall.LOCK_UN on unix

	coordinatorMaxRetries = 4
)

// EWouldBlock is the portable would-block errno for non-blocking flock.
// On unix this matches syscall.EWOULDBLOCK / unix.EWOULDBLOCK.
var EWouldBlock = errWouldBlock()

// AcquireCoordinatorLock acquires a short-lived exclusive non-blocking flock on
// coordPath and verifies that the open descriptor still resolves to coordPath.
func AcquireCoordinatorLock(coordPath string, perm fileutil.FileMode) (*fileutil.File, bool) {
	for range coordinatorMaxRetries {
		f, err := fileutil.OpenFile(coordPath, fileutil.O_CREATE|fileutil.O_RDWR, perm)
		if err != nil {
			return nil, false
		}
		if err := FileFlock(f, LockEx|LockNB); err != nil {
			unlinked := !fileutil.SameInode(coordPath, f)
			_ = f.Close()
			if unlinked {
				continue
			}
			return nil, false
		}
		if !fileutil.SameInode(coordPath, f) {
			_ = FileFlock(f, LockUn)
			_ = f.Close()
			continue
		}
		return f, true
	}
	return nil, false
}

// ReleaseCoordinatorLock unlinks coordPath (while still holding flock if it resolves
// to f's inode) before unlocking and closing f.
func ReleaseCoordinatorLock(coordPath string, f *fileutil.File) {
	if f == nil {
		return
	}
	if fileutil.SameInode(coordPath, f) {
		_ = fileutil.Remove(coordPath)
	}
	_ = FileFlock(f, LockUn)
	_ = f.Close()
}
