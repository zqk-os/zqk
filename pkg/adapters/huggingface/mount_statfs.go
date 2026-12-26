//go:build linux || darwin

package huggingface

import "syscall"

// statfsAvailableBytes returns the filesystem statistics for path and the available bytes.
func statfsAvailableBytes(path string) (syscall.Statfs_t, int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return st, 0, err
	}
	avail := int64(st.Bavail) * int64(st.Bsize) //nolint:gosec // G115: filesystem block sizes fit comfortably in int64
	return st, avail, nil
}
