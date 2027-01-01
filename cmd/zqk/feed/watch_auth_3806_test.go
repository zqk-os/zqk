package feed

import (
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func startLoopbackMCPTestServer(t *testing.T, root string, explicitToken string) (*mcp.Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	srv := mcp.NewServer()
	if root != "" {
		srv.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: root})
	}
	if explicitToken != "" {
		srv.SetLoopbackToken(explicitToken)
	}

	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_mcp_loopback_3806", "serve loopback MCP for issue 3806 test").
		StartSimple(func() {
			done <- srv.ServeTCP(addr)
		})

	testkit.Eventually(t, 3*time.Second, 20*time.Millisecond, func() bool {
		c, dErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dErr != nil {
			return false
		}
		_ = c.Close()
		return true
	})

	t.Cleanup(func() {
		srv.RequestProcessShutdown("test cleanup")
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Errorf("loopback MCP server did not shut down in time")
		}
	})
	return srv, addr
}

func TestFeedWatch_DaemonBacked_FreshLocalInstallAutoProvisionsTokenAndAuthenticates(t *testing.T) {
	t.Run("auto_provisions_daemon_token_when_missing", func(t *testing.T) {
		root, provider := setupTailProject(t)
		t.Setenv(zqkenv.MCPStdioToken().Name(), "")

		// Start server with an in-memory seed token and project root bound before ServeTCP
		// so no .zqk/mcp/daemon.token exists on disk yet (fresh local install simulation).
		_, addr := startLoopbackMCPTestServer(t, root, "seed-in-memory-token")
		require.Empty(t, mcp.ReadLoopbackDaemonToken(root))

		const seatID = "worker-3806-auto"
		feedPath := feedJSONLPathForRoot(t, root)
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, "AFE-3806-auto", agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "hello local install"))

		out, err := executeFeedCommand(
			t, root, provider,
			"watch",
			"--tcp", addr,
			"--agent-id", seatID,
			"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
			"--once",
			"--timeout", "3s",
		)
		require.NoError(t, err, "daemon-backed feed watch should auto-provision and authenticate on local install")
		assert.Contains(t, out, "AFE-3806-auto")
		assert.NotEmpty(t, mcp.ReadLoopbackDaemonToken(root), "expected .zqk/mcp/daemon.token to be auto-provisioned")
	})

	t.Run("uses_stdio_token_env_when_no_token_file_exists", func(t *testing.T) {
		root, provider := setupTailProject(t)
		const envTok = "env-stdio-token-3806"
		t.Setenv(zqkenv.MCPStdioToken().Name(), envTok)

		_, addr := startLoopbackMCPTestServer(t, "", envTok)
		require.Empty(t, mcp.ReadLoopbackDaemonToken(root))

		const seatID = "worker-3806-env"
		feedPath := feedJSONLPathForRoot(t, root)
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, "AFE-3806-env", agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "hello env token"))

		out, err := executeFeedCommand(
			t, root, provider,
			"watch",
			"--tcp", addr,
			"--agent-id", seatID,
			"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
			"--once",
			"--timeout", "3s",
		)
		require.NoError(t, err, "daemon-backed feed watch should authenticate using ZQK_MCP_STDIO_TOKEN")
		assert.Contains(t, out, "AFE-3806-env")
	})
}

func TestFeedWatch_DaemonBacked_AuthFailurePrintsRemedyAndNoDaemonFallback(t *testing.T) {
	root, provider := setupTailProject(t)
	t.Setenv(zqkenv.MCPStdioToken().Name(), "")

	_, addr := startLoopbackMCPTestServer(t, "", "mismatched-daemon-secret-3806")

	_, err := executeFeedCommand(
		t, root, provider,
		"watch",
		"--tcp", addr,
		"--agent-id", "worker-3806-fail",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--once",
		"--timeout", "3s",
	)
	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, "CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001")
	assert.Contains(t, msg, "zqk mcp ensure")
	assert.Contains(t, msg, ".zqk/mcp/daemon.token")
	assert.Contains(t, msg, "--no-daemon")
	assert.Contains(t, msg, "--tls-cert")
}

func TestFeedDoctor_ReportsDaemonWatchAuthStatus(t *testing.T) {
	t.Run("healthy_authenticated_daemon", func(t *testing.T) {
		root, provider := setupTailProject(t)
		t.Setenv(zqkenv.MCPStdioToken().Name(), "")

		_, addr := startLoopbackMCPTestServer(t, root, "")
		t.Setenv(zqkenv.MCPTCP().Name(), addr)

		out, err := executeFeedCommand(t, root, provider, "doctor", "--format", "json")
		require.NoError(t, err)

		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &parsed), "raw=%s", out)

		auth, ok := parsed["daemon_watch_auth"].(map[string]any)
		require.True(t, ok, "expected daemon_watch_auth in doctor output: %#v", parsed)
		assert.Equal(t, true, auth["can_authenticate"])
		assert.Equal(t, true, auth["daemon_reachable"])
		assert.Equal(t, true, auth["daemon_authed"])
		assert.Equal(t, addr, auth["tcp_addr"])
	})

	t.Run("mismatched_token_reports_auth_failure_and_remedy", func(t *testing.T) {
		root, provider := setupTailProject(t)
		t.Setenv(zqkenv.MCPStdioToken().Name(), "")

		_, addr := startLoopbackMCPTestServer(t, "", "foreign-daemon-token-3806")
		t.Setenv(zqkenv.MCPTCP().Name(), addr)

		out, err := executeFeedCommand(t, root, provider, "doctor", "--format", "json")
		require.NoError(t, err)

		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &parsed), "raw=%s", out)

		auth, ok := parsed["daemon_watch_auth"].(map[string]any)
		require.True(t, ok, "expected daemon_watch_auth in doctor output: %#v", parsed)
		assert.Equal(t, false, auth["can_authenticate"])
		assert.Equal(t, true, auth["daemon_reachable"])
		assert.Equal(t, false, auth["daemon_authed"])
		remedy, _ := auth["remedy"].(string)
		assert.Contains(t, remedy, "zqk mcp ensure")
		assert.Contains(t, remedy, "--no-daemon")
	})

	t.Run("missing_token_when_daemon_unreachable", func(t *testing.T) {
		root, provider := setupTailProject(t)
		t.Setenv(zqkenv.MCPStdioToken().Name(), "")

		// Reserve an unused loopback port so dial fails deterministically.
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, lErr)
		unusedAddr := ln.Addr().String()
		require.NoError(t, ln.Close())
		t.Setenv(zqkenv.MCPTCP().Name(), unusedAddr)

		// Ensure no token files exist.
		_ = fileutil.Remove(filepath.Join(filepath.Dir(paths.MCPConfigPath(root)), "daemon.token"))
		_ = fileutil.Remove(filepath.Join(filepath.Dir(paths.MCPConfigPath(root)), "stdio.token"))

		out, err := executeFeedCommand(t, root, provider, "doctor", "--format", "json")
		require.NoError(t, err)

		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &parsed), "raw=%s", out)

		auth, ok := parsed["daemon_watch_auth"].(map[string]any)
		require.True(t, ok, "expected daemon_watch_auth in doctor output: %#v", parsed)
		assert.Equal(t, false, auth["can_authenticate"])
		assert.Equal(t, false, auth["daemon_reachable"])
		remedy, _ := auth["remedy"].(string)
		assert.Contains(t, remedy, "zqk mcp ensure")
		assert.Contains(t, remedy, "--no-daemon")
	})
}

func TestFeedWatch_HelpMentionsLocalAuthAndNoDaemonFallback(t *testing.T) {
	for _, cmd := range []*struct {
		name string
		long string
	}{
		{name: "feed watch", long: NewWatchCmd().Long},
		{name: "agent feed watch", long: bldr_cli_cmd_v1.NewAgentFeedWatchCommandBuilder().Long},
	} {
		assert.Contains(t, cmd.long, ".zqk/mcp/daemon.token", "%s --help should document local token auth", cmd.name)
		assert.Contains(t, cmd.long, "zqk mcp ensure", "%s --help should document zqk mcp ensure", cmd.name)
		assert.Contains(t, cmd.long, "--no-daemon", "%s --help should document --no-daemon fallback", cmd.name)
	}
}
