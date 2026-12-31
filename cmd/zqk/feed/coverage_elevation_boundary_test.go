package feed

import (
	"bufio"
	"bytes"
	stdctx "context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubErrWriter struct {
	writeErr error
	flushErr error
	flushed  bool
}

func (w *stubErrWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *stubErrWriter) Flush() error {
	w.flushed = true
	return w.flushErr
}

type stubWatchConn struct {
	readBuf     *bytes.Buffer
	writeCount  int
	failWriteAt int
}

func (c *stubWatchConn) Read(b []byte) (int, error) { return c.readBuf.Read(b) }
func (c *stubWatchConn) Write(b []byte) (int, error) {
	c.writeCount++
	if c.failWriteAt > 0 && c.writeCount == c.failWriteAt {
		return 0, errors.New("forced conn write error")
	}
	return len(b), nil
}
func (c *stubWatchConn) Close() error                     { return nil }
func (c *stubWatchConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *stubWatchConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *stubWatchConn) SetDeadline(time.Time) error      { return nil }
func (c *stubWatchConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubWatchConn) SetWriteDeadline(time.Time) error { return nil }

func newAuthedBareFeedCmd(t *testing.T, root string, provider storage.ObjectStorageProvider) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "bare"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	setFeedCLIContext(t, cmd, root, provider, stdctx.Background())
	return cmd
}

func TestFeed_HelpersAuthAndFlagBoundaries(t *testing.T) {
	_, err := requireAuthenticatedFeedProcessor(nil)
	require.ErrorIs(t, err, agentfeed.ErrFeedUnauthenticated)

	_, err = requireAuthenticatedFeedProcessor(&cli.Processor{})
	require.ErrorIs(t, err, agentfeed.ErrFeedUnauthenticated)

	require.Error(t, authorizeFeedSeatForProcessor(nil, "seat-1"))
	require.Error(t, validateAndAuthorizeCallerSeat(nil, "kernel"))
	require.Error(t, authorizeFeedTailForProcessor(nil, "a", "b"))

	_, err = resolveAndValidatePersona(nil, "PER-1", "ack")
	require.Error(t, err)

	bare := &cobra.Command{Use: "bare"}
	var bag1 clipkg.FlagBag
	_, err = parsePeerEventFlags(bare, &bag1)
	require.Error(t, err)

	var bag2 clipkg.FlagBag
	_, err = parsePersonaEventFlags(bare, &bag2)
	require.Error(t, err)

	// Force resolveFeedMCPClientTarget FlagBag error via mismatched --tcp flag type (Bool instead of String).
	badTCPCmd := &cobra.Command{Use: "bad-tcp"}
	badTCPCmd.Flags().Bool("tcp", true, "")
	require.NoError(t, badTCPCmd.Flags().Set("tcp", "true"))
	var bag3 clipkg.FlagBag
	_, err = resolveFeedMCPClientTarget(badTCPCmd, &bag3)
	require.Error(t, err)

	// Same mismatched --tcp triggers parsePeerEventFlags targetErr path.
	badPeerCmd := &cobra.Command{Use: "bad-peer"}
	badPeerCmd.Flags().String("message", "hi", "")
	badPeerCmd.Flags().String("agent-id", "a1", "")
	badPeerCmd.Flags().String("feed-id", "", "")
	badPeerCmd.Flags().Bool("no-ack", false, "")
	badPeerCmd.Flags().Bool("no-wake", true, "")
	badPeerCmd.Flags().String("to-agent-id", "", "")
	badPeerCmd.Flags().Bool("await-peer-ack", false, "")
	badPeerCmd.Flags().Bool("tcp", true, "")
	require.NoError(t, badPeerCmd.Flags().Set("tcp", "true"))
	var bag4 clipkg.FlagBag
	_, err = parsePeerEventFlags(badPeerCmd, &bag4)
	require.Error(t, err)

	// newFeedMCPProxyDaemon sets projectRoot when non-empty and no client cert.
	pd := newFeedMCPProxyDaemon("127.0.0.1:0", mcp.ClientTLSOptions{}, t.TempDir(), nil)
	require.NotNil(t, pd)

	// registerPeerAckAwaitHelper error path when projectRoot is a blocking file.
	blockingRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingRoot, []byte("x"), paths.FilePerm600))
	discardLogger := logging.NewLogger(io.Discard, logging.InfoLevel, &logging.JSONFormatter{})
	_, err = registerPeerAckAwaitHelper(discardLogger, blockingRoot, agentfeed.AppendEventResult{EventID: "AFE-1"}, "a1", "a2", agentfeed.AwaitActionWake, "steer")
	require.Error(t, err)
}

func TestFeed_CommandFlagBagErrorBranches(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	bare := newAuthedBareFeedCmd(t, root, provider)
	require.Error(t, runFeedAck(bare, nil))
	require.Error(t, runFeedDoctor(bare, nil))
	require.Error(t, runFeedEmitStatus(bare, nil))
	require.Error(t, runFeedPending(bare, nil))
	require.Error(t, runFeedProofOfLife(bare, nil))
	require.Error(t, runFeedServe(bare, nil))
	require.Error(t, runFeedTail(bare, nil))
	require.Error(t, runFeedWatch(bare, nil))
	require.Error(t, runFeedBridgeIngest(bare, nil))
	require.Error(t, runFeedBridgeDLQList(bare, nil))
	require.Error(t, runFeedBridgeDLQReplay(bare, nil))
	require.Error(t, runFeedBridgeMetrics(bare, nil))
	require.Error(t, runFeedBridgeTestWebhook(bare, nil))

	// Emit-status and proof-of-life with persona flags present but missing --pulse-human / --no-pulse.
	partialPersona := newAuthedBareFeedCmd(t, root, provider)
	partialPersona.Flags().String("persona-ref", objects.ConstPersonaDefaultAgent, "")
	partialPersona.Flags().String("agent-id", "seat-1", "")
	partialPersona.Flags().String("summary", "hello", "")
	partialPersona.Flags().Bool("no-ack", false, "")
	require.Error(t, runFeedEmitStatus(partialPersona, nil))
	require.Error(t, runFeedProofOfLife(partialPersona, nil))

	// Bridge DLQ commands with --dlq-path present but missing subcommand-specific flags.
	partialDLQ := newAuthedBareFeedCmd(t, root, provider)
	partialDLQ.Flags().String(bridgeFlagDLQPath, "", "")
	require.Error(t, runFeedBridgeDLQList(partialDLQ, nil))
	require.Error(t, runFeedBridgeDLQReplay(partialDLQ, nil))

	// Watch with --tcp as Bool to hit resolveFeedMCPClientTarget error inside runFeedWatch.
	badWatch := newAuthedBareFeedCmd(t, root, provider)
	badWatch.Flags().String("agent-id", "seat-1", "")
	badWatch.Flags().String("persona-ref", "", "")
	badWatch.Flags().Bool("auto-ack", false, "")
	badWatch.Flags().Bool("no-daemon", true, "")
	badWatch.Flags().Bool("tcp", true, "")
	require.NoError(t, badWatch.Flags().Set("tcp", "true"))
	require.Error(t, runFeedWatch(badWatch, nil))
}

func TestFeed_AckDoctorEmitProofPendingBoundaries(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()
	seedFeedSupportObjects(t, provider)

	// Ack validation errors: reserved caller seat & invalid event ID.
	_, err := executeFeedCommand(t, root, provider, "ack", "--in-reply-to", "AFE-1", "--agent-id", "kernel", "--persona-ref", objects.ConstPersonaDefaultAgent)
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "ack", "--in-reply-to", "bad-id!", "--agent-id", "seat-w", "--persona-ref", objects.ConstPersonaDefaultAgent)
	require.Error(t, err)

	// Steer with --await-peer-ack then ack to exercise awaits_completed output branch in ack.go.
	steerOut, err := executeFeedCommand(t, root, provider, "steer",
		"--message", "please review", "--agent-id", "seat-lead", "--to-agent-id", "seat-worker",
		"--await-peer-ack", "--no-wake", "--format", "json")
	require.NoError(t, err)
	var steerRes map[string]any
	require.NoError(t, json.Unmarshal([]byte(steerOut), &steerRes))
	evID, _ := steerRes[agentfeed.JSONFieldEventID].(string)
	require.NotEmpty(t, evID)

	ackOut, err := executeFeedCommand(t, root, provider, "ack",
		"--in-reply-to", evID, "--agent-id", "seat-worker", "--persona-ref", objects.ConstPersonaDefaultAgent,
		"--summary", "acknowledged", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, ackOut, agentfeed.FeedEventTypePeerAck)

	// Emit-status & proof-of-life validation errors (reserved seat / missing persona).
	_, err = executeFeedCommand(t, root, provider, "emit-status", "--agent-id", "kernel", "--persona-ref", objects.ConstPersonaDefaultAgent, "--summary", "s")
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "proof-of-life", "--agent-id", "kernel", "--persona-ref", objects.ConstPersonaDefaultAgent, "--summary", "s")
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "proof-of-life", "--agent-id", "seat-1", "--persona-ref", "PER-MISSING-999", "--summary", "s")
	require.Error(t, err)

	// Doctor invalid durations and --prune-stale-awaits expired_awaits branch.
	_, err = executeFeedCommand(t, root, provider, "doctor", "--stale-threshold", "not-a-dur")
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "doctor", "--stale-threshold", "-5m")
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "doctor", "--auto-expire-ttl", "not-a-dur")
	require.Error(t, err)

	docOut, err := executeFeedCommand(t, root, provider, "doctor", "--prune-stale-awaits", "--dry-run", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, docOut, "expired_awaits")
}

func TestFeed_BridgeAndEnvBoundaries(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// Bridge commands with nil bridgeEnvProvider fallback and invalid operator allowlist error branch.
	prevEnv := bridgeEnvProvider
	t.Cleanup(func() { bridgeEnvProvider = prevEnv })
	bridgeEnvProvider = nil
	t.Setenv(envBridgeApproverAllowlist, "")
	t.Setenv(envBridgeCommandAllowlist, "slack:*")
	out, err := executeFeedCommand(t, root, provider, "bridge", "commands", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, bridgeFieldOperatorConfigError)

	// Bridge metrics error when receipts-file points to a directory.
	dirPath := t.TempDir()
	_, err = executeFeedCommand(t, root, provider, "bridge", "metrics", "--receipts-file", dirPath)
	require.Error(t, err)

	// bridge_env.go nil-getenv defaults and edge parsers.
	t.Setenv(envBridgeTwilioAuthToken, "")
	t.Setenv(envBridgeSlackSigningSecret, "")
	t.Setenv(envBridgeGenericSigningSecret, "")
	t.Setenv(envBridgeAllowlist, "")
	t.Setenv(envBridgeTwilioAccountSID, "")
	t.Setenv(envBridgeSMSEndpointURL, "")
	t.Setenv(envBridgeSlackWebhookURL, "")
	t.Setenv(envBridgeSlackBotToken, "")
	t.Setenv(envBridgeTelegramBotToken, "")
	t.Setenv(envBridgeCommandAllowlist, "")
	t.Setenv(envBridgeAlertRulesFile, "")

	gate, _, err := buildBridgeSecurityFromEnv(nil)
	require.NoError(t, err)
	assert.Nil(t, gate)

	router, _, err := buildEgressRouterFromEnv(nil)
	require.NoError(t, err)
	assert.Nil(t, router)

	disp, _, err := buildCommandDispatcherFromEnv(root, nil)
	require.NoError(t, err)
	assert.Nil(t, disp)

	p, err := resolveAlertRulesPath("", nil)
	require.NoError(t, err)
	assert.Empty(t, p)

	// Twilio SMS missing auth token / from number fails egress router construction cleanly.
	_, _, err = buildEgressRouterFromEnv(func(k string) string {
		if k == envBridgeTwilioAccountSID {
			return "AC_TEST_INCOMPLETE"
		}
		return ""
	})
	require.Error(t, err)

	// Allowlist empty segments, unknown channel, global-only sender list.
	al := bridge.NewSenderAllowlist()
	require.NoError(t, populateAllowlistFromEnv(al, " , , sms:+15550001=ACC-1 , "))
	assert.False(t, isKnownBridgeChannel("pigeon"))
	byCh, globals, cnt, err := parseBridgeCommandSenderList(envBridgeApproverAllowlist, " , , ACC-GLOBAL-1 , ")
	require.NoError(t, err)
	assert.Nil(t, byCh)
	assert.Equal(t, []string{"ACC-GLOBAL-1"}, globals)
	assert.Equal(t, 1, cnt)
}

func TestFeed_BridgeHandlersNotifyProbeAndIngestBoundaries(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// Default bridge command handlers with real projectRoot (recordFeedNote + Identity + OnStatus degraded).
	dlqPath := bridge.DefaultDLQPath(root)
	require.NoError(t, fileutil.MkdirAll(dlqPath, paths.DirPerm755)) // directory at DLQ file path forces degraded status
	handlers := buildDefaultBridgeCommandHandlers(root)
	statusReply, err := handlers.OnStatus(stdctx.Background(), bridge.CommandRequest{}, bridge.ParsedCommand{})
	require.NoError(t, err)
	assert.Contains(t, statusReply, bridgeStatusDegraded)

	reqWithID := bridge.CommandRequest{Identity: &bridge.IdentityBinding{AccountID: "ACC-OP"}}
	_, err = handlers.OnApprove(stdctx.Background(), reqWithID, bridge.ParsedCommand{TargetID: "APR-1", Note: "ok"})
	require.NoError(t, err)

	// recordFeedNote appendErr branch using a blocking file as projectRoot.
	blockingRoot := filepath.Join(t.TempDir(), "blocked")
	require.NoError(t, fileutil.WriteFile(blockingRoot, []byte("x"), paths.FilePerm600))
	blockedHandlers := buildDefaultBridgeCommandHandlers(blockingRoot)
	_, err = blockedHandlers.OnPause(stdctx.Background(), bridge.CommandRequest{}, bridge.ParsedCommand{Reason: "maint"})
	require.NoError(t, err)

	// bridge_notify.go helpers: default clock, FlagBag errors, empty redact outcomes, missing rules file.
	assert.False(t, bridgeNotifyNow().IsZero())
	assert.Nil(t, redactDispatchOutcomes(nil))
	bare := &cobra.Command{Use: "bare"}
	_, _, err = loadAlertRuleSetFromCmd(bare)
	require.Error(t, err)
	_, err = parseNotifyTestFlags(bare)
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "bridge", "notify-test", "--event", "gate_pending")
	require.Error(t, err)

	// bridge_probe.go: default clock, default --from/--message, nil ctx & invalid URL in sendSignedWebhookProbe.
	assert.False(t, bridgeProbeNow().IsZero())
	t.Setenv("TEST_PROBE_SECRET_BOUNDARY", "probe-secret-value")
	probeOut, err := executeFeedCommand(t, root, provider, "bridge", "test-webhook",
		"--channel", "generic", "--secret-env", "TEST_PROBE_SECRET_BOUNDARY", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, probeOut, probeDefaultFrom)
	assert.Contains(t, probeOut, probeDefaultMessage)

	var nilCtx stdctx.Context
	_, _, _, err = sendSignedWebhookProbe(nilCtx, signedWebhookProbe{URL: "http://\x7f"}, "s")
	require.Error(t, err)

	// bridge_ingest.go: reserved seat error + DeliveryModeNotify wake branch.
	_, err = executeFeedCommand(t, root, provider, "bridge-ingest",
		"--channel", "generic", "--payload", `{"text":"hi","from_user":"alice"}`, "--agent-id", "kernel")
	require.Error(t, err)

	cfg := datacell.AgentChatChannelConfig{
		SchemaVersion: "1",
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        "AGF-notify-ingest",
	}
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, cfg))
	ingestOut, err := executeFeedCommand(t, root, provider, "bridge-ingest",
		"--channel", "generic", "--payload", `{"text":"notify test","from_user":"alice"}`, "--allow-unverified", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, ingestOut, "generic")
}

func TestFeed_ServeTailWakeAndWatchBoundaries(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// Serve env error branches (bridge security, egress, command dispatcher) + invalid listen port + valid canceled run.
	t.Run("serve env and listen boundaries", func(t *testing.T) {
		t.Setenv(envBridgeGenericSigningSecret, "sec-1")
		t.Setenv(envBridgeReplayWindowSeconds, "not-a-num")
		_, err := executeFeedCommand(t, root, provider, "serve", "--listen", "127.0.0.1:0")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bridge security")

		t.Setenv(envBridgeGenericSigningSecret, "")
		t.Setenv(envBridgeReplayWindowSeconds, "")
		t.Setenv(envBridgeTwilioAccountSID, "AC_TEST_INCOMPLETE")
		t.Setenv(envBridgeTwilioAuthToken, "")
		t.Setenv(envBridgeTwilioFromNumber, "")
		_, err = executeFeedCommand(t, root, provider, "serve", "--listen", "127.0.0.1:0")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bridge egress")

		t.Setenv(envBridgeTwilioAccountSID, "")
		t.Setenv(envBridgeApproverAllowlist, "slack:*")
		_, err = executeFeedCommand(t, root, provider, "serve", "--listen", "127.0.0.1:0")
		require.Error(t, err)
		assert.Contains(t, err.Error(), errCtxFeedServeBridgeCommands)

		t.Setenv(envBridgeApproverAllowlist, "slack:U12345")
		canceledCtx, cancel := stdctx.WithCancel(stdctx.Background())
		cancel()
		_, err = executeFeedCommandWithContext(t, canceledCtx, root, provider, "serve", "--listen", "127.0.0.1:0")
		require.NoError(t, err)

		_, err = executeFeedCommand(t, root, provider, "serve", "--listen", "127.0.0.1:99999")
		require.Error(t, err)
	})

	// Tail helpers: nil ctx, feedSignalContext fallbacks, writeFollowEvent write/flush errors, nil EventTypes.
	t.Run("tail helper and io boundaries", func(t *testing.T) {
		var nilCtx stdctx.Context
		assert.Nil(t, feedFollowReadyFromContext(nilCtx))
		cmdWithCtx := &cobra.Command{Use: "t"}
		cmdWithCtx.SetContext(stdctx.Background())
		_, _, stop1 := feedSignalContext(cmdWithCtx, nil)
		stop1()
		_, _, stop2 := feedSignalContext(nil, nil)
		stop2()

		ev := agentfeed.TailEvent{EventID: "AFE-1", EventType: "steering", AgentID: "a1", ToAgentID: "a2", Message: "hi"}
		require.Error(t, writeFollowEvent(&stubErrWriter{writeErr: errors.New("w")}, cli.FormatTable, ev))
		require.Error(t, writeFollowEvent(&stubErrWriter{flushErr: errors.New("f")}, cli.FormatJSONL, ev))
		okWriter := &stubErrWriter{}
		require.NoError(t, writeFollowEvent(okWriter, cli.FormatJSONL, ev))
		assert.True(t, okWriter.flushed)

		out := tailOutput(agentfeed.TailFilter{}, agentfeed.TailResult{})
		assert.Equal(t, []string{}, out[tailFieldEventTypes])
	})

	// Wake root/profile resolution outside project and with explicit profile.
	t.Run("wake root and profile boundaries", func(t *testing.T) {
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		t.Setenv("HOME", emptyDir)
		t.Setenv("XDG_CONFIG_HOME", emptyDir)
		t.Setenv(zqkenv.ProjectRoot().Name(), "")

		cmd := NewWakeCmd()
		cli.SetContext(cmd, &cli.Context{Context: &clictx.Context{ProjectRoot: "", Profile: "debug"}})
		gotRoot, gotProfile, err := resolveFeedWakeRootAndProfile(cmd)
		require.NoError(t, err)
		assert.NotEmpty(t, gotRoot)
		assert.Equal(t, "debug", gotProfile)
	})
}

func TestFeed_WatchHelpersAndProcessFeedEdgeCases(t *testing.T) {
	assert.False(t, isFatalWatchTLSOrAuthErr(nil))

	msg, isErr := watchRPCErrorMessage(map[string]any{"error": "raw-string"})
	assert.True(t, isErr)
	assert.Equal(t, "MCP JSON-RPC error", msg)

	conn := &stubWatchConn{readBuf: bytes.NewBuffer(nil)}
	require.Error(t, writeWatchJSONRPC(conn, map[string]any{"bad": make(chan int)}))

	// waitWatchRPCResponse skips non-JSON lines and errors on EOF.
	sc := bufio.NewScanner(strings.NewReader("not-json\n"))
	err := waitWatchRPCResponse(sc, 1, "initialize")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection closed waiting for initialize response")

	// performWatchHandshake write failure branches (write 1=initialize, write 2=initialized, write 3=subscribe) + empty root token fallback.
	discardLogger := logging.NewLogger(io.Discard, logging.InfoLevel, &logging.JSONFormatter{})
	for _, failAt := range []int{1, 2, 3} {
		c := &stubWatchConn{
			readBuf:     bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"result":{}}` + "\n"),
			failWriteAt: failAt,
		}
		err := performWatchHandshake(c, bufio.NewScanner(c), discardLogger, mcp.ClientTLSOptions{}, "")
		require.Error(t, err)
	}

	// runSubscriberLoopWithTLS with nil context fails dial quickly on closed port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())
	var nilCtx stdctx.Context
	require.Error(t, runSubscriberLoopWithTLS(nilCtx, discardLogger, closedAddr, mcp.ClientTLSOptions{}, t.TempDir(), "seat-1", "", false))

	// processFeed: LoadCorrespondence error when events path is a directory.
	errRoot := t.TempDir()
	cfg := datacell.AgentChatChannelConfig{SchemaVersion: "1", Enabled: true, DeliveryMode: datacell.DeliveryModeNotify, FeedID: "AGF-err"}
	require.NoError(t, datacell.WriteAgentChatChannelConfig(errRoot, cfg))
	evPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(errRoot, cfg)
	require.NoError(t, fileutil.MkdirAll(evPath, paths.DirPerm755))
	processFeed(discardLogger, errRoot, "seat-1", "PER-1", false)

	// processFeed: cursor-composer with ack-theatre-only inbox + empty Message falling back to Summary.
	okRoot := t.TempDir()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(okRoot, cfg))
	okEvPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(okRoot, cfg)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(okEvPath), paths.DirPerm755))
	ackOnlyEv := map[string]any{
		agentfeed.JSONFieldEventID:   "AFE-ack-theatre",
		agentfeed.JSONFieldTimestamp: time.Now().UTC().Format(time.RFC3339),
		objects.FieldKeyEventType:    agentfeed.FeedEventTypeSteering,
		agentfeed.JSONFieldMessage:   "",
		agentfeed.JSONFieldAgentID:   "scheduler-callback",
		agentfeed.JSONFieldToAgentID: "cursor-composer",
	}
	line, mErr := json.Marshal(ackOnlyEv)
	require.NoError(t, mErr)
	require.NoError(t, fileutil.WriteFile(okEvPath, append(line, '\n'), paths.FilePerm644))
	var logBuf bytes.Buffer
	logger := logging.NewLogger(&logBuf, logging.InfoLevel, &logging.JSONFormatter{})
	processFeed(logger, okRoot, "cursor-composer", "PER-1", false)
	assert.Contains(t, logBuf.String(), "Skipped zqk.wake.attn")
	assert.Contains(t, logBuf.String(), "AFE-ack-theatre")
}

func TestFeed_TailAndPendingStorageErrorBranches(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	// Replace events.jsonl with a directory so TailEvents and LoadCorrespondence return I/O errors.
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	require.NoError(t, err)
	evPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
	require.NoError(t, fileutil.MkdirAll(evPath, paths.DirPerm755))

	_, err = executeFeedCommand(t, root, provider, "tail")
	require.Error(t, err)
	_, err = executeFeedCommand(t, root, provider, "pending", "--agent-id", "seat-1")
	require.Error(t, err)
}
