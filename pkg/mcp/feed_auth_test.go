package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFeedAuth_MCPChatAndFeedToolsFailClosed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion:         datacell.AgentChatChannelSchemaVersion,
		Enabled:               true,
		DeliveryMode:          datacell.DeliveryModeLog,
		FeedID:                "AGF-mcp-auth",
		ContractSchemaVersion: "1",
	}))
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(root)

	t.Run("negative_adversarial_boundary_unauthenticated_and_guest_rejected", func(t *testing.T) {
		before := countMCPFeedRows(t, eventsPath)
		unauthSrv := NewServer()
		unauthSrv.SetProjectRoot(root)
		guestCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewGuestSecurityContext())

		for _, ctx := range []context.Context{context.Background(), guestCtx} {
			_, err := HandleChatInject(ctx, unauthSrv, map[string]any{"message": "spoof", objects.FieldKeyAgentID: "worker-a"}, root)
			require.Error(t, err)
			_, err = HandleFeedRead(ctx, unauthSrv, map[string]any{objects.FieldKeyAgentID: "worker-a"})
			require.Error(t, err)
			_, err = HandleFeedWake(ctx, unauthSrv, map[string]any{"message": "spoof", objects.FieldKeyAgentID: "worker-a", "no_wake": true})
			require.Error(t, err)
			_, err = unauthSrv.handleObserverRequestGuidanceTool(ctx, map[string]any{"query": "help"})
			require.Error(t, err)
			_, err = HandleObserverRequestGuidance(ctx, root, map[string]any{"query": "help"})
			require.Error(t, err)
		}

		// multiClient mode must never fall back to shared server secCtx.
		multiSrv := NewServer()
		multiSrv.SetProjectRoot(root)
		multiSrv.multiClient.Store(true)
		multiSrv.SetSecurityContext(pkgctx.NewSystemSecurityContext())
		_, err := HandleChatInject(context.Background(), multiSrv, map[string]any{"message": "multiclient hijack"}, root)
		require.Error(t, err)
		_, err = HandleFeedRead(context.Background(), multiSrv, map[string]any{objects.FieldKeyAgentID: "worker-a"})
		require.Error(t, err)
		_, err = HandleFeedWake(context.Background(), multiSrv, map[string]any{"message": "multiclient hijack", "no_wake": true})
		require.Error(t, err)
		_, err = multiSrv.handleObserverRequestGuidanceTool(context.Background(), map[string]any{"query": "multiclient hijack"})
		require.Error(t, err)

		assert.Equal(t, before, countMCPFeedRows(t, eventsPath), "unauthenticated MCP calls must not append feed rows")
	})

	t.Run("negative_adversarial_boundary_cross_seat_and_reserved_id_rejected", func(t *testing.T) {
		before := countMCPFeedRows(t, eventsPath)
		srv, workerACtx := newMCPFeedAuthWorkerFixture(root)

		_, err := HandleChatInject(workerACtx, srv, map[string]any{"message": "impersonate", objects.FieldKeyAgentID: "worker-b"}, root)
		require.Error(t, err)
		_, err = HandleFeedRead(workerACtx, srv, map[string]any{objects.FieldKeyAgentID: "worker-b"})
		require.Error(t, err)
		_, err = HandleFeedWake(workerACtx, srv, map[string]any{"message": "impersonate", objects.FieldKeyAgentID: "worker-b", "no_wake": true})
		require.Error(t, err)
		_, err = HandleChatInject(workerACtx, srv, map[string]any{"message": "spoof kernel", objects.FieldKeyAgentID: "kernel"}, root)
		require.Error(t, err)

		assert.Equal(t, before, countMCPFeedRows(t, eventsPath), "cross-seat and reserved-id MCP calls must not append feed rows")
	})

	t.Run("operational_dynamic_authenticated_seat_can_read_own_feed_and_request_guidance", func(t *testing.T) {
		srv, workerACtx := newMCPFeedAuthWorkerFixture(root)

		readOut, err := HandleFeedRead(workerACtx, srv, map[string]any{objects.FieldKeyAgentID: "worker-a", "limit": 5})
		require.NoError(t, err)
		m, ok := readOut.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "success", m[objects.FieldKeyStatus])
		assert.Equal(t, "worker-a", m["agent_id"])

		guidance, err := srv.handleObserverRequestGuidanceTool(workerACtx, map[string]any{"query": "Where do docs go?"})
		require.NoError(t, err)
		assert.Contains(t, guidance, "Observer Coach Guidance")
		assert.GreaterOrEqual(t, countMCPFeedRows(t, eventsPath), 1)
	})
}

func newMCPFeedAuthWorkerFixture(root string) (*Server, context.Context) {
	srv := NewServer()
	srv.SetProjectRoot(root)
	workerACtx := pkgctx.WithSecurityContext(
		context.Background(),
		pkgctx.NewSecurityContext("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item", "write:agent_task"}),
	)
	return srv, workerACtx
}

func countMCPFeedRows(t *testing.T, eventsPath string) int {
	t.Helper()
	data, err := fileutil.ReadFile(eventsPath)
	if fileutil.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}
