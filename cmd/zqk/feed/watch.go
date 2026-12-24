package feed

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/idebridge"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	// wakeStubBodyPrefix marks inbox entries that carry only a wake stub, so operators
	// can tell them apart from steering events with real correspondence.
	wakeStubBodyPrefix = "[wake/notify] "

	initFeedScannerBufBytes = 64 * 1024
	maxFeedScannerLineBytes = 4 * 1024 * 1024
)

type watchFatalError struct {
	err error
}

func (e *watchFatalError) Error() string { return e.err.Error() }
func (e *watchFatalError) Unwrap() error { return e.err }

func isFatalWatchTLSOrAuthErr(err error) bool {
	if err == nil {
		return false
	}
	var fatal *watchFatalError
	if errors.As(err, &fatal) {
		return true
	}
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	var alertErr tls.AlertError
	var recErr tls.RecordHeaderError
	return errors.As(err, &unknownAuth) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &alertErr) ||
		errors.As(err, &recErr)
}

// NewWatchCmd creates the feed watch command.
func NewWatchCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWatchCommandBuilder()
	cmd.RunE = runFeedWatch
	return cmd
}

func runFeedWatch(cmd *cobra.Command, _ []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		agentID := strings.TrimSpace(flags.String(cmd, "agent-id"))
		personaRef := strings.TrimSpace(flags.String(cmd, "persona-ref"))
		autoAck := flags.Bool(cmd, "auto-ack")
		noDaemon := flags.Bool(cmd, "no-daemon")

		target, targetErr := resolveFeedMCPClientTarget(cmd, flags)
		if targetErr != nil {
			return targetErr
		}
		if err := flags.Err(); err != nil {
			return err
		}
		if err := requireAuthorizedAgentID(proc, agentID); err != nil {
			return err
		}

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		baseCtx, sigCtx, stopSignals := feedSignalContext(cmd, proc)
		defer stopSignals()

		if noDaemon {
			return runDaemonlessWatchLoop(sigCtx, logger, root, agentID, personaRef, autoAck, feedFollowReadyFromContext(baseCtx))
		}
		if err := mcp.ValidateClientDialConfig(target.tcpAddr, target.tlsOpts); err != nil {
			return errfmt.Newf("feed watch").Wrap(err)
		}

		reconnectTimer := time.NewTimer(5 * time.Second)
		defer reconnectTimer.Stop()
		for {
			if err := runSubscriberLoopWithTLS(sigCtx, logger, target.tcpAddr, target.tlsOpts, root, agentID, personaRef, autoAck); isFatalWatchTLSOrAuthErr(err) {
				return errfmt.Newf("feed watch").Wrap(err)
			}

			if !reconnectTimer.Stop() {
				select {
				case <-reconnectTimer.C:
				default:
				}
			}
			reconnectTimer.Reset(5 * time.Second)
			select {
			case <-sigCtx.Done():
				return nil
			case <-reconnectTimer.C:
			}
		}
	})(cmd, nil)
}

func runDaemonlessWatchLoop(ctx context.Context, logger logging.Logger, root, agentID, personaRef string, autoAck bool, onReady func()) error {
	logging.Fluent(logger).Info("Watching agent feed directly (daemonless mode)").
		String(agentfeed.JSONFieldAgentID, agentID).
		Log()

	filter := agentfeed.FollowFilter{
		SkipInitialBacklog: true,
		IncludeAcks:        false,
		OnReady: func() {
			// Run the initial inbox pass after EOF offset and watcher are armed so no
			// event written across startup can slip between initial scan and live tail.
			processFeed(logger, root, agentID, personaRef, autoAck)
			if onReady != nil {
				onReady()
			}
		},
	}
	return agentfeed.FollowEvents(ctx, root, filter, func(_ agentfeed.TailEvent) error {
		processFeed(logger, root, agentID, personaRef, autoAck)
		return nil
	})
}

func runSubscriberLoop(ctx context.Context, logger logging.Logger, tcpAddr, root, agentID, personaRef string, autoAck bool) {
	if err := runSubscriberLoopWithTLS(ctx, logger, tcpAddr, mcp.ClientTLSOptions{}, root, agentID, personaRef, autoAck); err != nil && (ctx == nil || ctx.Err() == nil) {
		logging.Fluent(logger).Debug("Feed subscriber loop exited with error").WithError(err).Addr(tcpAddr).Log()
	}
}

func watchRPCErrorMessage(resp map[string]any) (string, bool) {
	rawErr, exists := resp["error"]
	if !exists || rawErr == nil {
		return "", false
	}
	if errObj, ok := rawErr.(map[string]any); ok {
		if msg := objects.GetString(errObj, "message"); strings.TrimSpace(msg) != "" {
			return msg, true
		}
	}
	return "MCP JSON-RPC error", true
}

func writeWatchJSONRPC(conn net.Conn, payload map[string]any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = conn.Write(append(b, '\n'))
	return err
}

func waitWatchRPCResponse(scanner *bufio.Scanner, wantID float64, method string) error {
	for scanner.Scan() {
		var resp map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			continue
		}
		if id, ok := resp[objects.FieldKeyID].(float64); ok && id == wantID {
			if errMsg, hasErr := watchRPCErrorMessage(resp); hasErr {
				return &watchFatalError{err: errfmt.Errorf("%s rejected: %s", method, errMsg)}
			}
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errfmt.Errorf("connection closed waiting for %s response", method)
}

func performWatchHandshake(conn net.Conn, scanner *bufio.Scanner, logger logging.Logger, tlsOpts mcp.ClientTLSOptions, root string) error {
	caps := map[string]any{}
	if !tlsOpts.HasClientCert() {
		tokenRoot := root
		if tokenRoot == "" {
			tokenRoot = cli.ResolveProjectRoot(".")
		}
		if tokenRoot != "" {
			if tok := mcp.ReadLoopbackDaemonToken(tokenRoot); tok != "" {
				caps["daemon_token"] = tok
			}
		}
	}
	if err := writeWatchJSONRPC(conn, map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "initialize",
		"params": map[string]any{
			"protocolVersion":            "2024-11-05",
			objects.FieldKeyCapabilities: caps,
			"clientInfo":                 map[string]any{objects.FieldKeyName: mcp.IDEProxySubscriberClientID, objects.FieldKeyVersion: "1.0"},
		},
	}); err != nil {
		return err
	}
	if err := waitWatchRPCResponse(scanner, 1, "initialize"); err != nil {
		return err
	}
	if err := writeWatchJSONRPC(conn, map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyMethod: "notifications/initialized",
	}); err != nil {
		return err
	}
	logging.Fluent(logger).Info("Subscribing to events...").Log()
	if err := writeWatchJSONRPC(conn, map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     2,
		objects.FieldKeyMethod: "events/subscribe",
		"params":               map[string]any{},
	}); err != nil {
		return err
	}
	return waitWatchRPCResponse(scanner, 2, "events/subscribe")
}

func runSubscriberLoopWithTLS(ctx context.Context, logger logging.Logger, tcpAddr string, tlsOpts mcp.ClientTLSOptions, root, agentID, personaRef string, autoAck bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := mcp.DialTCPWithTimeout(ctx, tcpAddr, 5*time.Second, tlsOpts)
	if err != nil {
		logging.Fluent(logger).Warn("MCP daemon dial failed").WithError(errfmt.Newf("dial").Wrap(err)).Addr(tcpAddr).Log()
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	defer close(done)
	goroutinelabels.NewGoroutine("feed_watch_conn_cancel", "close feed watch TCP connection on context cancellation").
		StartSimple(func() {
			select {
			case <-ctx.Done():
				if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
					logging.Fluent(logger).Debug("Close feed watch connection on cancel failed").WithError(closeErr).Addr(tcpAddr).Log()
				}
			case <-done:
			}
		})

	logging.Fluent(logger).Info("Connected to MCP daemon. Initializing...").Log()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, initFeedScannerBufBytes), maxFeedScannerLineBytes)
	if err := performWatchHandshake(conn, scanner, logger, tlsOpts, root); err != nil {
		if ctx.Err() == nil {
			logging.Fluent(logger).Warn("MCP daemon handshake failed").WithError(err).Addr(tcpAddr).Log()
		}
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	logging.Fluent(logger).Info("Listening for events...").Log()
	processFeed(logger, root, agentID, personaRef, autoAck)

	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		if objects.GetString(msg, objects.FieldKeyMethod) == "notifications/event" {
			params, _ := msg["params"].(map[string]any)
			event, _ := params["event"].(map[string]any)
			eventType := objects.GetString(event, objects.FieldKeyType)

			if eventType == "action.required" || eventType == "action_required" {
				logging.Fluent(logger).Info("Received action.required event. Processing feed...").Log()
				processFeed(logger, root, agentID, personaRef, autoAck)
			}
		}
	}
	return scanner.Err()
}

func processFeed(logger logging.Logger, root, agentID, personaRef string, autoAck bool) {
	snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{
		AgentID:    agentID,
		PersonaRef: personaRef,
	}, 100)
	if err != nil {
		logging.Fluent(logger).Warn("Failed to load correspondence").WithError(errfmt.Newf("load").Wrap(err)).Log()
		return
	}

	inboxCount := len(snap.InboxUnacked)
	outboxCount := len(snap.OutboxAwaitingPeerAck)
	logging.Fluent(logger).Info("Feed pending status").
		Int("inbox", inboxCount).
		Int("outbox", outboxCount).
		String("hint", snap.NextActionHint).
		Log()

	if inboxCount == 0 {
		return
	}

	// Cursor TPM: ActionRequired/toast does not start a turn. Queue composer inject
	// only for work steers — parked peer_ack / hourglass callbacks are ack theatre.
	if agentID == "cursor-composer" || strings.HasPrefix(agentID, "cursor-") {
		if first, ok := agentfeed.FirstComposerHourglassItem(snap.InboxUnacked); ok {
			attn := agentfeed.TPMComposerAttnCue(first, agentID)
			if idebridge.QueueWakeAttn(root, attn) {
				logging.Fluent(logger).Info("Queued zqk.wake.attn for Composer inject").String(agentfeed.JSONFieldEventID, first.EventID).Log()
			}
		} else {
			logging.Fluent(logger).Info("Skipped zqk.wake.attn — inbox is ack theatre only").
				Int("inbox", inboxCount).
				Log()
		}
	}

	for _, x := range snap.InboxUnacked {
		body := x.Message
		if body == "" {
			body = x.Summary
		}

		if x.EventType == agentfeed.FeedEventTypeWake {
			body = wakeStubBodyPrefix + x.Summary
		}

		logging.Fluent(logger).Info("INBOX").
			String(agentfeed.JSONFieldEventID, x.EventID).
			String(agentfeed.JSONFieldMessage, body).
			Log()
	}

	if autoAck {
		for _, x := range snap.InboxUnacked {
			if x.EventID == "" {
				continue
			}
			_, aErr := agentfeed.AppendPeerAck(root, agentID, personaRef, x.EventID, "PEER_ACK watch received "+x.EventID+" — auto-acked")
			if aErr != nil {
				logging.Fluent(logger).Warn("Failed to auto-ack").WithError(errfmt.Newf("auto-ack").Wrap(aErr)).String("event_id", x.EventID).Log()
			} else {
				logging.Fluent(logger).Info("Auto-acked event").String("event_id", x.EventID).Log()
			}
		}
	}
}
