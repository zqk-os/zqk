//go:build !windows

package operational

import (
	"golang.org/x/sys/unix"
)

// fillVolumeStats sets snap.Volume using statfs(2). This is the same class of information as
// df(1) for the mount containing path, without spawning a subprocess or parsing text.
func fillVolumeStats(snap *FilesystemProjectSnapshot, path string) {
	if snap == nil || path == emptyValue {
		return
	}
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return
	}
	// Bsize is signed on Linux. A negative block size cannot be represented as an
	// unsigned byte count, so leave the volume unavailable, as when statfs fails.
	bs, ok := unsignedBlockSize(st.Bsize)
	if !ok {
		return
	}
	v := &FilesystemVolumeStats{
		Source:          "statfs",
		BlockSizeBytes:  bs,
		BlocksTotal:     st.Blocks,
		BlocksFree:      st.Bfree,
		BlocksAvailable: st.Bavail,
	}
	v.TotalBytes = st.Blocks * bs
	v.FreeBytes = st.Bfree * bs
	v.AvailableBytes = st.Bavail * bs
	snap.Volume = v
}

// statfsBlockSize is the set of Bsize field types used by unix.Statfs_t.
type statfsBlockSize interface {
	~int32 | ~int64 | ~uint32 | ~uint64
}

// unsignedBlockSize converts a statfs block size to uint64 and reports whether
// the value is representable. The type parameter keeps the negative check valid
// on platforms where Bsize is unsigned.
func unsignedBlockSize[T statfsBlockSize](size T) (uint64, bool) {
	if size < 0 {
		return 0, false
	}
	return uint64(size), true
}
