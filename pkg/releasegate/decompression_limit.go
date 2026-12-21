package releasegate

import (
	"fmt"
	"io"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const maxDecompressedArchiveBytes = 1 << 30

type cappedArchiveReader struct {
	r         io.Reader
	remaining int64
}

func (c *cappedArchiveReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		var probe [1]byte
		n, err := c.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("decompressed archive exceeds %d bytes", maxDecompressedArchiveBytes)
		}
		return 0, err
	}
	return fileutil.ReadCapped(c.r, p, &c.remaining)
}
