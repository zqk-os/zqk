package feed

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/idebridge"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/when"
)

const (
	// wakeStubBodyPrefix marks inbox entries that carry only a wake stub, so operators
	// can tell them apart from steering events with real correspondence.
	wakeStubBodyPrefix = "[wake/notify] "

	initFeedScannerBufBytes = 64 * 1024
	maxFeedScannerLineBytes = 4 * 1024 * 1024
)

var errWatchExecFailed = errors.New("feed watch --exec command failed")

const watchTimeoutExitCode = 1

type watchTimeoutError struct {
	timeout time.Duration
}

func (e *watchTimeoutError) Error() string {
	if e != nil && e.timeout > 0 {
		return fmt.Sprintf("feed watch: timed out after %s waiting for matching event", e.timeout)
	}
	return "feed watch: timed out waiting for matching event"
}

func (e *watchTimeoutError) ExitCode() int {
	return watchTimeoutExitCode
}

type watchOptions struct {
	AgentID    string
	PersonaRef string
	AutoAck    bool
	Once       bool
	Exec       string
	Stdout     io.Writer
	Dir        string
}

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
		once := flags.Bool(cmd, "once")
		timeout := flags.Duration(cmd, "timeout")
		execCmd := strings.TrimSpace(flags.String(cmd, "exec"))

		target, targetErr := resolveFeedMCPClientTarget(cmd, flags)
		if targetErr != nil {
			return targetErr
		}
		if err := flags.Err(); err != nil {
			return err
		}
		if timeout < 0 {
			return errfmt.Errorf("feed watch: --timeout must be non-negative (got %s)", timeout)
		}
		if err := requireAuthorizedAgentID(proc, agentID); err != nil {
			return err
		}

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		baseCtx, sigCtx, stopSignals := feedSignalContext(cmd, proc)
		defer stopSignals()

		watchCtx := sigCtx
		var cancelTimeout context.CancelFunc
		if timeout > 0 {
			watchCtx, cancelTimeout = context.WithTimeout(sigCtx, timeout)
			defer cancelTimeout()
		}

		opts := watchOptions{
			AgentID:    agentID,
			PersonaRef: personaRef,
			AutoAck:    autoAck,
			Once:       once,
			Exec:       execCmd,
			Stdout:     cli.CommandOutputWriter(cmd, baseCtx),
			Dir:        root,
		}

		if noDaemon {
			err := runDaemonlessWatchLoopWithOptions(watchCtx, logger, root, opts, feedFollowReadyFromContext(baseCtx))
			var wtErr *watchTimeoutError
			if errors.As(err, &wtErr) && wtErr.timeout == 0 && timeout > 0 {
				return &watchTimeoutError{timeout: timeout}
			}
			return err
		}
		if err := mcp.ValidateClientDialConfig(target.tcpAddr, target.tlsOpts); err != nil {
			return errfmt.Newf("feed watch").Wrap(err)
		}

		reconnectTimer := time.NewTimer(5 * time.Second)
		defer reconnectTimer.Stop()
		for {
			delivered, err := runSubscriberLoopWithOptions(watchCtx, logger, target.tcpAddr, target.tlsOpts, root, opts)
			if isFatalWatchTLSOrAuthErr(err) {
				return formatWatchAuthError(err, opts.AgentID)
			}
			if opts.Once && delivered > 0 {
				return nil
			}
			if opts.Once && errors.Is(err, errWatchExecFailed) {
				return err
			}
			if errors.Is(watchCtx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
				return &watchTimeoutError{timeout: timeout}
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
			case <-watchCtx.Done():
				if errors.Is(watchCtx.Err(), context.DeadlineExceeded) {
					return &watchTimeoutError{timeout: timeout}
				}
				return nil
			case <-reconnectTimer.C:
			}
		}
	})(cmd, nil)
}

func runDaemonlessWatchLoopWithOptions(ctx context.Context, logger logging.Logger, root string, opts watchOptions, onReady func()) error {
	logging.Fluent(logger).Info("Watching agent feed directly (daemonless mode)").
		String(agentfeed.JSONFieldAgentID, opts.AgentID).
		Log()

	if ctx == nil {
		ctx = context.Background()
	}
	loopCtx, cancelLoop := context.WithCancel(ctx)
	defer cancelLoop()

	var onceErr error
	var deliveredOnce bool

	filter := agentfeed.FollowFilter{
		SkipInitialBacklog: true,
		IncludeAcks:        false,
		OnReady: func() {
			// Run the initial inbox pass after EOF offset and watcher are armed so no
			// event written across startup can slip between initial scan and live tail.
			n, err := processFeedWithOptions(loopCtx, logger, root, opts)
			if err != nil {
				onceErr = err
				cancelLoop()
			} else if opts.Once && n > 0 {
				deliveredOnce = true
				cancelLoop()
			}
			if onReady != nil {
				onReady()
			}
		},
	}
	err := agentfeed.FollowEvents(loopCtx, root, filter, func(_ agentfeed.TailEvent) error {
		if deliveredOnce {
			return nil
		}
		n, pErr := processFeedWithOptions(loopCtx, logger, root, opts)
		if pErr != nil {
			return pErr
		}
		if opts.Once && n > 0 {
			deliveredOnce = true
			cancelLoop()
		}
		return nil
	})
	if onceErr != nil {
		return onceErr
	}
	if err != nil {
		return err
	}
	if deliveredOnce {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &watchTimeoutError{}
	}
	return nil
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

func formatWatchAuthError(err error, agentID string) error {
	seat := strings.TrimSpace(agentID)
	if seat == "" {
		seat = "<seat>"
	}
	return fmt.Errorf(
		"feed watch: %w\nTo fix local daemon auth: run `%s` (provisions .zqk/mcp/daemon.token and .zqk/mcp/stdio.token, or set ZQK_MCP_STDIO_TOKEN).\nFor remote/mTLS daemons: pass --tcp together with --tls-cert, --tls-key, and --tls-ca.\nFallback without a daemon: %s",
		err,
		paths.CLIUsage("mcp", "ensure"),
		paths.CLIUsage("feed", "watch", "--no-daemon", "--agent-id", seat),
	)
}

func performWatchHandshake(conn net.Conn, scanner *bufio.Scanner, logger logging.Logger, tlsOpts mcp.ClientTLSOptions, root string) error {
	return performWatchHandshakeWithAutoProvision(conn, scanner, logger, tlsOpts, root, false)
}

func performWatchHandshakeWithAutoProvision(conn net.Conn, scanner *bufio.Scanner, logger logging.Logger, tlsOpts mcp.ClientTLSOptions, root string, autoProvision bool) error {
	caps := map[string]any{}
	if !tlsOpts.HasClientCert() {
		tokenRoot := root
		if tokenRoot == "" {
			tokenRoot = cli.ResolveProjectRoot(".")
		}
		if tok, source, tokenFile := mcp.ResolveLoopbackWatchToken(tokenRoot, autoProvision); tok != "" && (source != "" || tokenFile != "") {
			caps["daemon_token"] = tok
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
	_, err := runSubscriberLoopWithOptions(ctx, logger, tcpAddr, tlsOpts, root, watchOptions{
		AgentID:    agentID,
		PersonaRef: personaRef,
		AutoAck:    autoAck,
		Dir:        root,
	})
	return err
}

func runSubscriberLoopWithOptions(ctx context.Context, logger logging.Logger, tcpAddr string, tlsOpts mcp.ClientTLSOptions, root string, opts watchOptions) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := mcp.DialTCPWithTimeout(ctx, tcpAddr, 5*time.Second, tlsOpts)
	if err != nil {
		logging.Fluent(logger).Warn("MCP daemon dial failed").WithError(errfmt.Newf("dial").Wrap(err)).Addr(tcpAddr).Log()
		return 0, err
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
	if err := performWatchHandshakeWithAutoProvision(conn, scanner, logger, tlsOpts, root, mcp.IsLoopbackAddr(tcpAddr)); err != nil {
		if ctx.Err() == nil {
			logging.Fluent(logger).Warn("MCP daemon handshake failed").WithError(err).Addr(tcpAddr).Log()
		}
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}

	logging.Fluent(logger).Info("Listening for events...").Log()
	totalDelivered := 0
	n, pErr := processFeedWithOptions(ctx, logger, root, opts)
	totalDelivered += n
	if pErr != nil {
		return totalDelivered, pErr
	}
	if opts.Once && totalDelivered > 0 {
		return totalDelivered, nil
	}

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
				n, pErr := processFeedWithOptions(ctx, logger, root, opts)
				totalDelivered += n
				if pErr != nil {
					return totalDelivered, pErr
				}
				if opts.Once && totalDelivered > 0 {
					return totalDelivered, nil
				}
			}
		}
	}
	return totalDelivered, scanner.Err()
}

func processFeed(logger logging.Logger, root, agentID, personaRef string, autoAck bool) {
	if _, err := processFeedWithOptions(context.Background(), logger, root, watchOptions{
		AgentID:    agentID,
		PersonaRef: personaRef,
		AutoAck:    autoAck,
		Dir:        root,
	}); err != nil {
		logging.Fluent(logger).Warn("Failed to process feed").WithError(err).Log()
	}
}

func processFeedWithOptions(ctx context.Context, logger logging.Logger, root string, opts watchOptions) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{
		AgentID:    opts.AgentID,
		PersonaRef: opts.PersonaRef,
	}, 100)
	if err != nil {
		logging.Fluent(logger).Warn("Failed to load correspondence").WithError(errfmt.Newf("load").Wrap(err)).Log()
		return 0, nil
	}

	inboxCount := len(snap.InboxUnacked)
	outboxCount := len(snap.OutboxAwaitingPeerAck)
	logging.Fluent(logger).Info("Feed pending status").
		Int("inbox", inboxCount).
		Int("outbox", outboxCount).
		String("hint", snap.NextActionHint).
		Log()

	if inboxCount == 0 {
		return 0, nil
	}

	// Cursor TPM: ActionRequired/toast does not start a turn. Queue composer inject
	// only for work steers — parked peer_ack / hourglass callbacks are ack theatre.
	if opts.AgentID == "cursor-composer" || strings.HasPrefix(opts.AgentID, "cursor-") {
		if first, ok := agentfeed.FirstComposerHourglassItem(snap.InboxUnacked); ok {
			attn := agentfeed.TPMComposerAttnCue(first, opts.AgentID)
			if idebridge.QueueWakeAttn(root, attn) {
				logging.Fluent(logger).Info("Queued zqk.wake.attn for Composer inject").String(agentfeed.JSONFieldEventID, first.EventID).Log()
			}
		} else {
			logging.Fluent(logger).Info("Skipped zqk.wake.attn — inbox is ack theatre only").
				Int("inbox", inboxCount).
				Log()
		}
	}

	out := opts.Stdout
	if out == nil {
		out = os.Stdout
	}

	delivered := 0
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

		if opts.Exec != "" {
			if execErr := runWatchExecCommand(ctx, root, opts, x); execErr != nil {
				logging.Fluent(logger).Warn("Feed --exec command failed; skipping auto-ack").
					WithError(execErr).
					String(agentfeed.JSONFieldEventID, x.EventID).
					Log()
				if opts.Once {
					return delivered, execErr
				}
				continue
			}
		}

		if opts.Once {
			if writeErr := writeWatchJSONLEvent(out, x); writeErr != nil {
				logging.Fluent(logger).Warn("Failed to write watch JSONL event; skipping auto-ack").
					WithError(writeErr).
					String(agentfeed.JSONFieldEventID, x.EventID).
					Log()
				return delivered, writeErr
			}
		}

		delivered++

		if opts.AutoAck && x.EventID != "" {
			_, aErr := agentfeed.AppendPeerAck(root, opts.AgentID, opts.PersonaRef, x.EventID, "PEER_ACK watch received "+x.EventID+" — auto-acked")
			if aErr != nil {
				logging.Fluent(logger).Warn("Failed to auto-ack").WithError(errfmt.Newf("auto-ack").Wrap(aErr)).String("event_id", x.EventID).Log()
			} else {
				logging.Fluent(logger).Info("Auto-acked event").String("event_id", x.EventID).Log()
			}
		}
	}

	return delivered, nil
}

func runWatchExecCommand(ctx context.Context, root string, opts watchOptions, item agentfeed.CorrespondenceItem) error {
	payload, err := json.Marshal(item)
	if err != nil {
		return errfmt.Newf("marshal feed event for --exec").Wrap(err)
	}
	msg := item.Message
	if msg == "" {
		msg = item.Summary
	}
	cmd := execwrap.CommandContext(ctx, "sh", "-c", opts.Exec)
	dir := opts.Dir
	if dir == "" {
		dir = root
	}
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(append(payload, '\n'))
	cmd.Stdout = when.Result[io.Writer]().
		When(func() bool { return opts.Once }).Then(func() io.Writer { return os.Stderr }).
		OrElseWhen(func() bool { return opts.Stdout != nil }).Then(func() io.Writer { return opts.Stdout }).
		OrElse(func() io.Writer { return os.Stdout }).
		Run()
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(),
		"ZQK_FEED_EVENT_ID="+item.EventID,
		"ZQK_FEED_EVENT_TYPE="+item.EventType,
		"ZQK_FEED_MESSAGE="+msg,
		"ZQK_FEED_SUMMARY="+item.Summary,
		"ZQK_FEED_FROM="+item.FromAgentID,
		"ZQK_FEED_TO="+item.ToAgentID,
		"ZQK_FEED_AGENT_ID="+opts.AgentID,
		"ZQK_FEED_TIMESTAMP="+item.Timestamp,
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %v", errWatchExecFailed, err)
	}
	return nil
}

func writeWatchJSONLEvent(writer io.Writer, item agentfeed.CorrespondenceItem) error {
	b, err := json.Marshal(item)
	if err != nil {
		return errfmt.Newf("marshal watch event").Wrap(err)
	}
	if _, err := writer.Write(append(b, '\n')); err != nil {
		return errfmt.Newf("write watch event").Wrap(err)
	}
	if flusher, ok := writer.(interface{ Flush() error }); ok {
		if err := flusher.Flush(); err != nil {
			return errfmt.Newf("flush watch event").Wrap(err)
		}
	}
	return nil
}
