package feed_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/cmd/zqk/feed"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestFeedAuth_CLISessionRequirementAndFailClosedExecution(t *testing.T) {
	t.Run("static_floor_feed_and_agent_feed_require_session", func(t *testing.T) {
		root := app.NewRootCommand()
		protected := [][]string{
			{"feed", "steer"},
			{"feed", "ack"},
			{"feed", "pending"},
			{"feed", "tail"},
			{"feed", "emit-status"},
			{"feed", "proof-of-life"},
			{"feed", "watch"},
			{"feed", "bridge-ingest"},
			{"feed", "doctor"},
			{"agent", "feed", "steer"},
			{"agent", "feed", "ack"},
			{"agent", "feed", "pending"},
			{"agent", "feed", "tail"},
			{"agent", "feed", "emit-status"},
			{"agent", "feed", "proof-of-life"},
			{"agent", "feed", "watch"},
			{"agent", "feed", "bridge-ingest"},
			{"agent", "feed", "doctor"},
		}
		for _, pathArgs := range protected {
			cmd, _, err := root.Find(pathArgs)
			require.NoError(t, err, "root.Find(%v)", pathArgs)
			require.NotNil(t, cmd, "cmd %v", pathArgs)
			assert.False(t, cli.SessionOptional(cmd), "%v must require session auth", pathArgs)
		}
	})

	t.Run("negative_adversarial_boundary_unauthenticated_agent_feed_rejected_no_events", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "cli_feed_auth_neg",
			SeedSchemaPlane: true,
		})
		require.NoError(t, datacell.WriteAgentChatChannelConfig(proj.Root, datacell.AgentChatChannelConfig{
			SchemaVersion: datacell.AgentChatChannelSchemaVersion,
			Enabled:       true,
			DeliveryMode:  datacell.DeliveryModeLog,
			FeedID:        "AGF-cli-auth",
		}))
		eventsPath := datacell.AgentChatChannelEventsJSONLPath(proj.Root)
		before := countFeedLines(t, eventsPath)

		t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
		t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
		t.Setenv(zqkenv.APIKey().Name(), "")

		for _, args := range [][]string{
			{"agent", "feed", "steer", "--no-wake", "--message", "unauth steer"},
			{"agent", "feed", "pending", "--agent-id", "worker-a"},
			{"agent", "feed", "tail", "--limit", "5"},
			{"feed", "steer", "--no-wake", "--message", "unauth steer"},
			{"feed", "pending", "--agent-id", "worker-a"},
			{"feed", "tail", "--limit", "5"},
		} {
			root := app.NewRootCommand()
			cmd, _, findErr := root.Find(args[:len(args)-2])
			require.NoError(t, findErr)
			cmd.SetContext(context.Background())
			err := app.AuthMiddleware(cmd, proj.Root)
			require.Error(t, err, "AuthMiddleware must reject unauthenticated %v", args)
		}

		// Direct command execution with GuestSecurityContext also fails closed with zero rows written.
		guestCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewGuestSecurityContext())
		for _, sub := range []struct {
			build func() *cobra.Command
			args  []string
		}{
			{feed.NewSteerCmd, []string{"--no-wake", "--agent-id", "worker-a", "--message", "guest steer"}},
			{feed.NewPendingCmd, []string{"--agent-id", "worker-a"}},
			{feed.NewTailCmd, []string{"--agent-id", "worker-a", "--limit", "5"}},
			{feed.NewEmitStatusCmd, []string{"--agent-id", "worker-a", "--persona-ref", "PER-DEFAULT-AGENT", "--summary", "guest"}},
			{feed.NewProofOfLifeCmd, []string{"--agent-id", "worker-a", "--persona-ref", "PER-DEFAULT-AGENT", "--summary", "guest"}},
			{feed.NewAckCmd, []string{"--agent-id", "worker-a", "--persona-ref", "PER-DEFAULT-AGENT", "--in-reply-to", "AFE-1"}},
		} {
			cmd := sub.build()
			cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			var buf bytes.Buffer
			cmd.SetContext(pkgctx.WithCommandOutputWriter(guestCtx, &buf))
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(sub.args)
			err := cmd.Execute()
			require.ErrorIs(t, err, agentfeed.ErrFeedUnauthenticated, "guest %v must fail closed", sub.args)
		}

		// Cross-seat impersonation by an authenticated worker seat fails closed with zero rows written.
		workerACtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item", "write:agent_task"}))
		for _, sub := range []struct {
			build func() *cobra.Command
			args  []string
		}{
			{feed.NewSteerCmd, []string{"--no-wake", "--agent-id", "worker-b", "--message", "spoofed"}},
			{feed.NewPendingCmd, []string{"--agent-id", "worker-b"}},
			{feed.NewTailCmd, []string{"--agent-id", "worker-b", "--limit", "5"}},
		} {
			cmd := sub.build()
			cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			var buf bytes.Buffer
			cmd.SetContext(pkgctx.WithCommandOutputWriter(workerACtx, &buf))
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(sub.args)
			err := cmd.Execute()
			require.ErrorIs(t, err, agentfeed.ErrFeedSeatUnauthorized, "cross-seat %v must fail closed", sub.args)
		}

		assert.Equal(t, before, countFeedLines(t, eventsPath), "denied attempts must not append feed events")
	})

	t.Run("operational_dynamic_authenticated_seat_reads_and_writes_own_feed", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "cli_feed_auth_pos",
			SeedSchemaPlane: true,
		})
		require.NoError(t, datacell.WriteAgentChatChannelConfig(proj.Root, datacell.AgentChatChannelConfig{
			SchemaVersion: datacell.AgentChatChannelSchemaVersion,
			Enabled:       true,
			DeliveryMode:  datacell.DeliveryModeLog,
			FeedID:        "AGF-cli-auth-ok",
		}))

		workerCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item", "write:agent_task"}))
		execAsWorker := func(cmd *cobra.Command, args ...string) string {
			cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
			var buf bytes.Buffer
			cmd.SetContext(pkgctx.WithCommandOutputWriter(workerCtx, &buf))
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(args)
			require.NoError(t, cmd.Execute())
			return buf.String()
		}

		steerOut := execAsWorker(feed.NewSteerCmd(), "--no-wake", "--agent-id", "worker-a", "--message", "authenticated own-seat steer", "-f", "json")
		var steerRes map[string]any
		require.NoError(t, json.Unmarshal([]byte(steerOut), &steerRes), steerOut)
		assert.Equal(t, objects.ObjectStatusSuccess, steerRes[objects.FieldKeyStatus])

		pendingOut := execAsWorker(feed.NewPendingCmd(), "--agent-id", "worker-a", "-f", "json")
		assert.Contains(t, pendingOut, `"agent_id": "worker-a"`)

		tailOut := execAsWorker(feed.NewTailCmd(), "--agent-id", "worker-a", "--limit", "5", "-f", "json")
		assert.Contains(t, tailOut, "authenticated own-seat steer")

		// Sanity: verify project root dir untouched by guest errors.
		assert.True(t, fileutil.Exists(filepath.Join(proj.Root, paths.ProjectDataDir)))
	})
}

func countFeedLines(t *testing.T, path string) int {
	t.Helper()
	data, err := fileutil.ReadFile(path)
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
