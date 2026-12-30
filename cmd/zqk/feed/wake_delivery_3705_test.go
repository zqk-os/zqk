package feed

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestFeedWake_ExplicitTCPAndRequireDeliveryBoundaries(t *testing.T) {
	t.Run("explicit_tcp_unreachable_exits_nonzero_under_notify", func(t *testing.T) {
		tempDir, cleanup := setupFeedTestProject(t)
		defer cleanup()
		provider, err := storage.NewFileObjectStorageForTest(tempDir)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, tempDir, provider)
		seedFeedSupportObjects(t, provider)

		require.NoError(t, datacell.WriteAgentChatChannelConfig(tempDir, datacell.AgentChatChannelConfig{
			SchemaVersion: datacell.AgentChatChannelSchemaVersion,
			Enabled:       true,
			DeliveryMode:  datacell.DeliveryModeNotify,
		}))

		// Find an unused loopback port so dial fails immediately.
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, lErr)
		closedAddr := ln.Addr().String()
		require.NoError(t, ln.Close())

		_, execErr := executeFeedCommand(t, tempDir, provider, "wake", "--tcp", closedAddr, "--message", "probe")
		require.Error(t, execErr)
		assert.Contains(t, execErr.Error(), closedAddr)
	})

	t.Run("explicit_tcp_under_log_delivery_mode_exits_nonzero", func(t *testing.T) {
		tempDir, cleanup := setupFeedTestProject(t)
		defer cleanup()
		provider, err := storage.NewFileObjectStorageForTest(tempDir)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, tempDir, provider)
		seedFeedSupportObjects(t, provider)

		_, execErr := executeFeedCommand(t, tempDir, provider, "wake", "--tcp", "127.0.0.1:8443", "--message", "probe")
		require.Error(t, execErr)
		assert.Contains(t, execErr.Error(), "delivery_mode=log")
		assert.Contains(t, execErr.Error(), "--no-wake")
	})

	t.Run("require_delivery_exits_nonzero_when_log_only_and_allows_no_wake", func(t *testing.T) {
		tempDir, cleanup := setupFeedTestProject(t)
		defer cleanup()
		provider, err := storage.NewFileObjectStorageForTest(tempDir)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, tempDir, provider)
		seedFeedSupportObjects(t, provider)

		_, execErr := executeFeedCommand(t, tempDir, provider, "wake", "--require-delivery", "--message", "probe")
		require.Error(t, execErr)
		assert.Contains(t, execErr.Error(), "delivery_mode=log")

		// --no-wake explicitly opts into append-only log mode.
		_, noWakeErr := executeFeedCommand(t, tempDir, provider, "wake", "--no-wake", "--require-delivery", "--message", "append only")
		require.NoError(t, noWakeErr)
	})
}
