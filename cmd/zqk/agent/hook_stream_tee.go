package agent

import (
	"io"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/observer"
)

const hookStreamTeeFlushTimeout = 200 * time.Millisecond

func flushHookStreamTee() {
	observer.FlushDefaultStreamTee(hookStreamTeeFlushTimeout)
}

func teeHookStreamEvent(projectRoot string, ev observer.StreamEvent, start time.Time) {
	if ev.DurationMs == 0 && !start.IsZero() {
		ev.DurationMs = time.Since(start).Milliseconds()
	}
	observer.TeeHookEvent(projectRoot, ev)
}

func prepareHookVendorCommand(cmd *cobra.Command, fallbackVendor, fallbackRoot string) (io.Reader, io.Writer, string, string) {
	in, out := commandIO(cmd)
	v, pr := resolveHookVendorAndProjectRoot(cmd, fallbackVendor, fallbackRoot)
	return in, out, v, pr
}
