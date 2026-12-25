package storage

import (
	"io"

	"github.com/zqk-os/zqk/pkg/logging"
)

func closeCloserOrLog(c io.Closer) {
	if c == nil {
		return
	}
	if err := c.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func removeRuntimeDeltaOrLog(projectRoot, kind, id string) {
	if err := RemoveRuntimeDeltaCurrentState(projectRoot, kind, id); err != nil {
		logging.LogSwallowedError(err)
	}
}
