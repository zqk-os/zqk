package feed

import (
	"bufio"
	stdctx "context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingWatchWriter struct {
	err error
}

func (w failingWatchWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func countPeerAcksForEvent(t *testing.T, feedPath, eventID, agentID string) int {
	t.Helper()
	raw, err := fileutil.ReadFile(feedPath)
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev["event_type"] == agentfeed.FeedEventTypePeerAck &&
			ev[agentfeed.JSONFieldInReplyTo] == eventID &&
			ev[agentfeed.JSONFieldAgentID] == agentID {
			count++
		}
	}
	return count
}

func TestFeedWatchWake_SpecBuilderParity(t *testing.T) {
	cases := []struct {
		specPath string
		cmd      *cobra.Command
	}{
		{
			specPath: ".zqk/cli/specs/feed/watch_command.yaml",
			cmd:      NewWatchCmd(),
		},
		{
			specPath: ".zqk/cli/specs/agent/feed/watch_command.yaml",
			cmd:      bldr_cli_cmd_v1.NewAgentFeedWatchCommandBuilder(),
		},
	}

	requiredFlags := []string{"once", "timeout", "exec", "auto-ack", "no-daemon"}
	for _, tc := range cases {
		spec := readCLISpec(t, tc.specPath)
		specFlags := make(map[string]bool, len(spec.Flags))
		for _, f := range spec.Flags {
			specFlags[f.Name] = true
			assert.NotNil(t, tc.cmd.Flags().Lookup(f.Name), "%s flag --%s missing from built command", tc.specPath, f.Name)
		}
		for _, reqFlag := range requiredFlags {
			assert.True(t, specFlags[reqFlag], "%s missing required spec flag --%s", tc.specPath, reqFlag)
			assert.NotNil(t, tc.cmd.Flags().Lookup(reqFlag), "%s missing built flag --%s", tc.specPath, reqFlag)
		}
	}
}

func TestFeedWatchWake_OncePrintsJSONLAndAutoAcks(t *testing.T) {
	root, provider := setupTailProject(t)
	feedPath := feedJSONLPathForRoot(t, root)

	const seatID = "worker-once-01"
	const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"

	ctx, cancel := stdctx.WithCancel(stdctx.Background())
	defer cancel()

	lines, done, ready := startStreamingFeedCmd(
		t, ctx, root, provider,
		"watch", "--no-daemon",
		"--agent-id", seatID,
		"--persona-ref", personaRef,
		"--once",
		"--timeout", "3s",
		"--auto-ack",
	)
	waitSignal(t, ready, "watch --once ready")

	// Append an event for a different seat first; watch --once should keep waiting.
	appendFeedLine(t, feedPath, marshalFeedEventLine(t, "AFE-other-seat", agentfeed.FeedEventTypeSteering, "tpm-seat", "other-seat", "ignore me"))
	// Append the target event for seatID.
	const targetEventID = "AFE-once-target-1"
	appendFeedLine(t, feedPath, marshalFeedEventLine(t, targetEventID, agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "wake up once"))

	line := waitStreamLine(t, lines)
	var got agentfeed.CorrespondenceItem
	require.NoError(t, json.Unmarshal([]byte(line), &got))
	assert.Equal(t, targetEventID, got.EventID)
	assert.Equal(t, "wake up once", got.Message)
	assert.Equal(t, "tpm-seat", got.FromAgentID)
	assert.Equal(t, seatID, got.ToAgentID)

	waitDoneNoErr(t, done)

	assert.Equal(t, 1, countPeerAcksForEvent(t, feedPath, targetEventID, seatID))
	snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{AgentID: seatID, PersonaRef: personaRef}, 20)
	require.NoError(t, err)
	assert.Empty(t, snap.InboxUnacked)
}

func TestFeedWatchWake_OnceTimeoutExitsNonZeroAndNoAck(t *testing.T) {
	root, provider := setupTailProject(t)
	feedPath := feedJSONLPathForRoot(t, root)

	const seatID = "worker-timeout-01"
	const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"

	_, err := executeFeedCommand(
		t, root, provider,
		"watch", "--no-daemon",
		"--agent-id", seatID,
		"--persona-ref", personaRef,
		"--once",
		"--timeout", "100ms",
		"--auto-ack",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")

	raw, readErr := fileutil.ReadFile(feedPath)
	if readErr == nil {
		assert.NotContains(t, string(raw), agentfeed.FeedEventTypePeerAck)
	}
}

func TestFeedWatchWake_ExecSuccessWritesAckAndFailureSkipsAck(t *testing.T) {
	t.Run("exec_exit_0_writes_ack", func(t *testing.T) {
		root, provider := setupTailProject(t)
		feedPath := feedJSONLPathForRoot(t, root)

		const seatID = "worker-exec-ok"
		const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"
		const targetEventID = "AFE-exec-ok-1"
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, targetEventID, agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "run exec ok"))

		execCmd := `cat > exec_event.json && printf '%s' "$ZQK_FEED_EVENT_ID" > exec_event_id.txt`
		out, err := executeFeedCommand(
			t, root, provider,
			"watch", "--no-daemon",
			"--agent-id", seatID,
			"--persona-ref", personaRef,
			"--once",
			"--timeout", "2s",
			"--auto-ack",
			"--exec", execCmd,
		)
		require.NoError(t, err)

		var printed agentfeed.CorrespondenceItem
		require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &printed))
		assert.Equal(t, targetEventID, printed.EventID)

		idBytes, err := fileutil.ReadFile(filepath.Join(root, "exec_event_id.txt"))
		require.NoError(t, err)
		assert.Equal(t, targetEventID, string(idBytes))

		evBytes, err := fileutil.ReadFile(filepath.Join(root, "exec_event.json"))
		require.NoError(t, err)
		var piped agentfeed.CorrespondenceItem
		require.NoError(t, json.Unmarshal(evBytes, &piped))
		assert.Equal(t, targetEventID, piped.EventID)
		assert.Equal(t, "run exec ok", piped.Message)

		assert.Equal(t, 1, countPeerAcksForEvent(t, feedPath, targetEventID, seatID))
	})

	t.Run("exec_nonzero_skips_ack", func(t *testing.T) {
		root, provider := setupTailProject(t)
		feedPath := feedJSONLPathForRoot(t, root)

		const seatID = "worker-exec-fail"
		const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"
		const targetEventID = "AFE-exec-fail-1"
		appendFeedLine(t, feedPath, marshalFeedEventLine(t, targetEventID, agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "run exec fail"))

		_, err := executeFeedCommand(
			t, root, provider,
			"watch", "--no-daemon",
			"--agent-id", seatID,
			"--persona-ref", personaRef,
			"--once",
			"--timeout", "2s",
			"--auto-ack",
			"--exec", "exit 7",
		)
		require.Error(t, err)
		assert.ErrorIs(t, err, errWatchExecFailed)

		assert.Equal(t, 0, countPeerAcksForEvent(t, feedPath, targetEventID, seatID))
		snap, loadErr := agentfeed.LoadCorrespondence(root, agentfeed.Seat{AgentID: seatID, PersonaRef: personaRef}, 20)
		require.NoError(t, loadErr)
		require.Len(t, snap.InboxUnacked, 1)
		assert.Equal(t, targetEventID, snap.InboxUnacked[0].EventID)
	})
}

func TestFeedWatchWake_FailedStdoutWriteSkipsAck(t *testing.T) {
	root, _ := setupTailProject(t)
	feedPath := feedJSONLPathForRoot(t, root)

	const seatID = "worker-write-fail"
	const personaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"
	const targetEventID = "AFE-write-fail-1"
	appendFeedLine(t, feedPath, marshalFeedEventLine(t, targetEventID, agentfeed.FeedEventTypeSteering, "tpm-seat", seatID, "broken pipe"))

	logger := logging.GetLoggerFromProfile("test")
	writeErr := errors.New("broken pipe")
	delivered, err := processFeedWithOptions(stdctx.Background(), logger, root, watchOptions{
		AgentID:    seatID,
		PersonaRef: personaRef,
		AutoAck:    true,
		Once:       true,
		Stdout:     failingWatchWriter{err: writeErr},
		Dir:        root,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, writeErr)
	assert.Equal(t, 0, delivered)
	assert.Equal(t, 0, countPeerAcksForEvent(t, feedPath, targetEventID, seatID))
}

func TestFeedWatchWake_DaemonSubscriberOnce(t *testing.T) {
	tempDir, provider := initSeededFeedTestProject(t)
	feedPath := feedJSONLPathForRoot(t, tempDir)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	serverDone := make(chan struct{})
	goroutinelabels.NewGoroutine("mock_mcp_watch_once_server", "mock MCP tcp listener for watch --once test").
		StartSimple(func() {
			defer close(serverDone)
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			defer conn.Close()

			reader := bufio.NewReader(conn)
			if _, readErr := reader.ReadString('\n'); readErr != nil {
				return
			}
			if _, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}` + "\n")); writeErr != nil {
				return
			}
			if _, readErr := reader.ReadString('\n'); readErr != nil {
				return
			}
			if _, readErr := reader.ReadString('\n'); readErr != nil {
				return
			}
			if _, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"subscribed":true}}` + "\n")); writeErr != nil {
				return
			}
		})

	steerOut, steerErr := executeFeedCommand(t, tempDir, provider, "steer", "--agent-id", "SEAT-001", "--to-agent-id", "SEAT-002", "--message", "Daemon once wake", "--await-peer-ack", "--format", "json")
	require.NoError(t, steerErr)
	var steerMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(steerOut), &steerMap))
	eventID, _ := steerMap["event_id"].(string)
	require.NotEmpty(t, eventID)

	out, err := executeFeedCommand(
		t, tempDir, provider,
		"watch",
		"--tcp", ln.Addr().String(),
		"--agent-id", "SEAT-002",
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--once",
		"--timeout", "3s",
		"--auto-ack",
	)
	require.NoError(t, err)
	<-serverDone

	var got agentfeed.CorrespondenceItem
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &got))
	assert.Equal(t, eventID, got.EventID)
	assert.Equal(t, 1, countPeerAcksForEvent(t, feedPath, eventID, "SEAT-002"))
}
