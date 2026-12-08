package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
)

func TestHandoffRunningOverseer_ShutsDownManualInstance(t *testing.T) {
	root := t.TempDir()
	server := overseer.NewIPCServer(overseer.SocketPath(root), nil)
	server.SetShutdownHandler(func() { _ = server.Stop() })
	require.NoError(t, server.Start())
	t.Cleanup(func() { _ = server.Stop() })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, handoffRunningOverseer(ctx, root))
	require.False(t, overseer.NewIPCClient(overseer.SocketPath(root)).IsRunning())
}
