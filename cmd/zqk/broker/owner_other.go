//go:build windows

package broker

import "os"

func ownerUIDFromFileInfo(_ os.FileInfo) (uid int, known bool) {
	return -1, false
}
