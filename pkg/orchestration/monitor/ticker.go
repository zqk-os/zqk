package monitor

import (
	"fmt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// OmniTicker renders agent status to the terminal using ANSI formatting.
type OmniTicker struct{}

func NewOmniTicker() *OmniTicker {
	return &OmniTicker{}
}

func (t *OmniTicker) Render(activeAgents []string) {
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	if logger == nil {
		return
	}
	logger.LogInfo("\033[H\033[2J") // Clear screen (simplified)
	logger.LogInfo("=== Mission Control ===")
	logger.LogInfo(fmt.Sprintf("Time: %s", zqktime.NowRFC3339UTC()))
	logger.LogInfo("Active Personas:")
	for _, a := range activeAgents {
		logger.LogInfo(fmt.Sprintf("  • %s", a))
	}
}
