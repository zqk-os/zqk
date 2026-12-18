package ui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/cmd/zqk/state"
	"github.com/zqk-os/zqk/cmd/zqk/swarm"
	testcmd "github.com/zqk-os/zqk/cmd/zqk/test"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tui"
)

func TestUIDataPorts_CLIAdaptersWireCleanly(t *testing.T) {
	t.Parallel()

	ports := tui.DataPorts{
		State: state.NewTUIPort(),
		Swarm: swarm.NewTUIPort(),
		QA:    testcmd.NewTUIPort(),
	}
	m := tui.NewUIModelWithPorts(t.TempDir(), "state", ports)
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	sp := storage.NewNoopObjectStorage()

	assert.NotPanics(t, func() {
		m.RefreshMutations()
		m.RefreshAuditEvents()
		m.RefreshMetrics(ctx, sp, sec)
		m.RefreshSwarm(ctx, sp, sec)
		m.RefreshQA(ctx, sp, sec)
		_ = tui.Render(m)
	})
	assert.Equal(t, "⚡ CREATE", ports.State.FormatEventBadge("OBJECT_CREATION"))
}
