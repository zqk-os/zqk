package scheduler

import (
	"context"
	"crypto/sha1" //nolint:gosec // G505: SHA-1 required by RFC 6455 Sec-WebSocket-Accept handshake
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// showSchedulerStatus shows scheduler daemon status
func showSchedulerStatus(cmd *cobra.Command) error {
	return runSchedulerControlWithTimeout("scheduler status", func() error {
		ctx := cli.GetContext(cmd)
		if ctx == nil {
			return errfmt.Errorf("failed to get context")
		}

		status, err := getSchedulerStatus(ctx)
		if err != nil {
			// Build status data for output
			statusData := map[string]any{
				schedulerStatusRunning: false,
				objects.FieldKeyStatus: schedulerStatusNotRunning,
			}
			return outputSchedulerStatus(cmd, statusData)
		}

		// Build status data
		statusData := map[string]any{
			schedulerStatusRunning: status.Running,
		}
		if status.ProjectRoot != emptyValue {
			statusData[schedulerFieldProjectRoot] = status.ProjectRoot
		}

		switch {
		case !status.Running:
			statusData[objects.FieldKeyStatus] = schedulerStatusNotRunning
			if status.ProjectRoot != emptyValue {
				if lastExit, exitErr := schedulerpkg.ReadLastExitDiagnostic(status.ProjectRoot); exitErr == nil && lastExit != nil {
					statusData[schedulerFieldLastExit] = lastExit
				}
			}
		case status.InProcess:
			statusData[objects.FieldKeyStatus] = schedulerStatusRunning
			statusData[schedulerFieldInProcess] = true
		default:
			statusData[objects.FieldKeyStatus] = schedulerStatusRunning
			statusData[schedulerFieldInProcess] = false
			statusData[schedulerFieldPID] = status.ProcessID
		}

		return outputSchedulerStatus(cmd, statusData)
	})
}

// outputSchedulerStatus outputs scheduler status in the requested format
func outputSchedulerStatus(cmd *cobra.Command, statusData map[string]any) error {
	format := cli.GetFormat(cmd)
	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, statusData)
	default:
		return outputSchedulerStatusTable(cmd, statusData)
	}
}

// outputSchedulerStatusTable outputs scheduler status as a table
func outputSchedulerStatusTable(cmd *cobra.Command, statusData map[string]any) error {
	var buf strings.Builder

	running, ok := statusData[schedulerStatusRunning].(bool)
	if !ok {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		schedulerpkg.SLog(logger).Warn("Failed to parse running status from status data").Log()
	}

	if !running {
		buf.WriteString("Scheduler daemon: Not running\n")
		if proot := objects.GetString(statusData, schedulerFieldProjectRoot); proot != emptyValue {
			fmt.Fprintf(&buf, "  Checked: %s (run from project dir or set %s)\n", paths.SchedulerPIDFilePath(proot), zqkenv.ProjectRoot().Name())
		} else {
			fmt.Fprintf(&buf, "  No project root (run from project directory or set %s)\n", zqkenv.ProjectRoot().Name())
		}
		if lastExit, ok := statusData[schedulerFieldLastExit].(*schedulerpkg.ExitDiagnosticRecord); ok && lastExit != nil {
			if lastExit.Signal != emptyValue {
				fmt.Fprintf(&buf, "  Last exit: %s at %s (signal: %s)\n", lastExit.Reason, lastExit.TS, lastExit.Signal)
			} else {
				fmt.Fprintf(&buf, "  Last exit: %s at %s\n", lastExit.Reason, lastExit.TS)
			}
		}
	} else {
		buf.WriteString("Scheduler daemon: Running")
		inProcess, inProcOK := statusData[schedulerFieldInProcess].(bool)
		pid, pidOK := statusData[schedulerFieldPID].(int)
		switch {
		case inProcOK && inProcess:
			buf.WriteString(" (in this process)\n")
		case pidOK:
			fmt.Fprintf(&buf, " (PID: %d)\n", pid)
		default:
			buf.WriteString("\n")
		}
	}

	return cli.WriteOutput(cmd, []byte(buf.String()))
}

// triggerJob manually triggers a job
func triggerJob(ctx *cli.Context, cmd *cobra.Command, jobID string) error {
	// When ZQK_TEST_ROOT is set, use ctx.ProjectRoot so tests (e.g. TestTriggerJob_SchedulerNotRunning)
	// always operate on the test root and getSchedulerInstance sees consistent status (no daemon).
	var projectRoot string
	if zqkenv.TestRoot().Get() != emptyValue && ctx != nil && ctx.ProjectRoot != emptyValue {
		projectRoot = ctx.ProjectRoot
	}
	if projectRoot == emptyValue {
		// Project root from settings; if unavailable use persisted root from 'zqk use'; "." only finds workspace.
		var err error
		projectRoot, _, err = clicontext.ResolveProjectRootFromSettings(".")
		if err != nil || projectRoot == emptyValue {
			projectRoot = cli.ResolveProjectRoot(".")
		}
		if projectRoot == emptyValue && ctx != nil {
			projectRoot = ctx.ProjectRoot
		}
	}
	profile, err := validateSchedulerProjectRootAndBrand(ctx, projectRoot)
	if err != nil {
		return err
	}

	// Create storage provider for coordinator (best effort); use cache to avoid extra instances
	var storageProvider storagepkg.ObjectStorageProvider
	if projectRoot != emptyValue {
		storageCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), schedulerCoordinatorTimeout)
		provider, factoryErr := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(storageCtx, projectRoot)
		cancel()
		if factoryErr == nil {
			storageProvider = provider
		}
	}

	var flags optionalFlagBag
	runNow := flags.Bool(cmd, "run-now") || flags.Bool(cmd, "local")
	if runNow {
		if storageProvider == nil {
			return errfmt.Errorf("failed to initialize storage for on-demand run")
		}
		sched := schedulerpkg.NewSchedulerWithProjectRoot(storageProvider, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), projectRoot, nil).(*schedulerpkg.Scheduler)
		baseCtx := schedulerpkg.ContextWithTriggerOrigin(pkgctx.NewSystemContext(), schedulerpkg.TriggerOriginCLISubmit)
		if runErr := sched.RunJobNow(baseCtx, jobID); runErr != nil {
			return errfmt.Newf("failed to run job %s on demand", jobID).Wrap(runErr)
		}
		return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Job %s executed on demand.\n%s", jobID, triggerDefinitionLine(projectRoot, jobID))))
	}

	// Get scheduler instance (must be running in this process)
	sched, status, err := getSchedulerInstance(ctx)
	if err != nil {
		if status != nil && status.Running && !status.InProcess {
			// Scheduler is running in another process - use queue-based triggering
			emitSchedulerTriggerEventViaCoordinator(
				pkgctx.NewSystemContext(),
				projectRoot,
				storageProvider,
				"Scheduler running in another process, using trigger queue",
				jobID,
				profile,
				map[string]any{
					"scheduler_pid": status.ProcessID,
				},
			)
			preCommit, errPreCommit := cmd.Flags().GetBool(schedulerFlagPreCommit)
			if errPreCommit != nil {
				return errfmt.Newf("failed to parse 'pre-commit' flag").Wrap(errPreCommit)
			}
			return enqueueJobTriggerRequest(ctx, cmd, jobID, preCommit)
		}
		return err
	}

	emitSchedulerTriggerEventViaCoordinator(
		pkgctx.NewSystemContext(),
		projectRoot,
		storageProvider,
		"Triggering scheduler job",
		jobID,
		profile,
		nil,
	)

	baseCtx := pkgctx.NewSystemContext()
	preCommit, errPreCommit := cmd.Flags().GetBool(schedulerFlagPreCommit)
	if errPreCommit == nil && preCommit {
		baseCtx = schedulerpkg.ContextWithTriggerOrigin(baseCtx, schedulerpkg.TriggerOriginPreCommit)
	} else {
		baseCtx = schedulerpkg.ContextWithTriggerOrigin(baseCtx, schedulerpkg.TriggerOriginCLISubmit)
	}
	if err := sched.TriggerJob(baseCtx, jobID); err != nil {
		return errfmt.Newf("failed to trigger job").Wrap(err)
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	schedulerpkg.SLog(logger).Info("Job triggered successfully").
		JobID(jobID).
		Log()
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Job %s triggered.\n%s", jobID, triggerDefinitionLine(projectRoot, jobID))))
}

const (
	// WebSocket protocol magic constants (RFC 6455)
	rfc6455WebSocketGuid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsOpcodeText         = 0x81
	wsLenThresholdSmall  = 125
	wsLenThresholdMedium = 126
	wsLenMarkerLarge     = 127
	wsMaxUint16          = 65535

	// Server configurations
	routeTelemetryWS        = "/api/ws"
	telemetryTickerDuration = 100 * time.Millisecond
	webSocketReadBufferSize = 1024
)

func upgradeToWebSocket(w http.ResponseWriter, r *http.Request) (net.Conn, error) {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Host != r.Host && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
			http.Error(w, "Forbidden cross-origin WebSocket request", http.StatusForbidden)
			return nil, fmt.Errorf("cross-origin WebSocket upgrade rejected: origin=%s", origin)
		}
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, fmt.Errorf("webserver doesn't support hijacking")
	}
	conn, bufrw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	secWebSocketKey := r.Header.Get("Sec-WebSocket-Key")
	h := sha1.New() //nolint:gosec // RFC 6455 Sec-WebSocket-Accept handshake protocol requirement
	h.Write([]byte(secWebSocketKey + rfc6455WebSocketGuid))
	accept := base64.StdEncoding.EncodeToString(h.Sum(nil))

	handshake := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, writeErr := bufrw.WriteString(handshake); writeErr != nil {
		if closeErr := conn.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return nil, writeErr
	}
	if flushErr := bufrw.Flush(); flushErr != nil {
		if closeErr := conn.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return nil, flushErr
	}

	return conn, nil
}

func writeWebSocketTextFrame(conn net.Conn, payload []byte) error {
	var header []byte
	length := len(payload)

	header = append(header, wsOpcodeText)

	switch {
	case length <= wsLenThresholdSmall:
		header = append(header, byte(length))
	case length <= wsMaxUint16:
		header = append(header, wsLenThresholdMedium, byte(length>>8), byte(length)) //nolint:gosec // G115: length is bounded by wsMaxUint16 (65535) for 16-bit frame header
	default:
		header = append(header, wsLenMarkerLarge)
		for i := 7; i >= 0; i-- {
			header = append(header, byte(length>>(i*8))) //nolint:gosec // G115: intentional big-endian byte extraction for 64-bit WebSocket frame length
		}
	}

	_, err := conn.Write(append(header, payload...))
	return err
}
