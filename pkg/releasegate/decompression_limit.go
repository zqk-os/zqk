package releasegate

import (
	"fmt"
	"io"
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
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}
