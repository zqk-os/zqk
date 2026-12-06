package ticker_test

import (
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
)

func TestActivityTicker_DisplayOpenFileErrorLogsGracefully(t *testing.T) {
	// Point ZQK_PROJECT_ROOT to a fresh empty tempdir without .zqk/logs
	// so OpenFile fails cleanly and hits the error-logging return branch.
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())

	at := ticker.NewActivityTicker()
	at.Tick("PER-TEST", "WS-EDGE-001")
	at.Display(5 * time.Second)

	status := at.GetStatus()
	if len(status) != 1 {
		t.Fatalf("expected 1 active agent after Display error, got %d", len(status))
	}
}
