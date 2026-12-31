package mcp

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func NewDaemonCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSvcDaemonCommandBuilder()
	cmd.RunE = runDaemon
	return cmd
}

func runDaemon(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	addr := strings.TrimSpace(flags.String(cmd, "tcp"))
	port := flags.Int(cmd, "port")
	certFlag := strings.TrimSpace(flags.String(cmd, "tls-cert"))
	keyFlag := strings.TrimSpace(flags.String(cmd, "tls-key"))
	caFlag := strings.TrimSpace(flags.String(cmd, "tls-ca"))
	if err := flags.Err(); err != nil {
		return err
	}
	addr = resolveDaemonTCPAddr(cmd, addr, port)

	// Reuse serve path with TCP enabled so proxy↔daemon share one MCP server implementation.
	tcpAddr = addr
	applyServeTLSOptions(certFlag, keyFlag, caFlag)
	if err := validateServeTLSOptions(); err != nil {
		return err
	}

	logger := logging.GetLoggerFromProfile(cli.GetContext(cmd).Profile)
	logging.Fluent(logger).Info("MCP daemon starting on TCP").Addr(addr).Log()

	// Do not derive from cmd.Context(): agent/IDE shells often cancel it when stdin
	// closes or the parent request ends, which exited ServeTCP immediately (no listen).
	// Lifetime is SIGINT/SIGTERM, or an explicit positive --timeout (e.g. test safety bound).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // Background: request-or-shutdown derived
	defer stop()
	if timeoutFlag := cmd.Flag("timeout"); timeoutFlag != nil && timeoutFlag.Changed {
		if d, parseErr := time.ParseDuration(timeoutFlag.Value.String()); parseErr == nil && d > 0 {
			var timeoutCancel context.CancelFunc
			ctx, timeoutCancel = context.WithTimeout(ctx, d)
			defer timeoutCancel()
		}
	}
	cmd.SetContext(ctx)

	// Scrub subprocess-only env that IDE/ensure shells sometimes leak into the daemon.
	// ZQK_PARENT_PID would start a parent-death watcher that os.Exit(0)s the daemon;
	// ZQK_MCP_ACCOUNT_ID on the server process pollutes in-process CLI. Mark ourselves
	// as parent-zqk so nested ExecuteContext skips the child idle watchdog.
	zqkenv.ScrubDaemonProcessEnv()

	return runServe(cmd, args)
}

func resolveDaemonTCPAddr(cmd *cobra.Command, addr string, port int) string {
	if port > 0 {
		return fmt.Sprintf("127.0.0.1:%d", port)
	}
	if tcpFlag := cmd.Flag("tcp"); tcpFlag != nil && tcpFlag.Changed {
		return resolveTCPFlag(addr)
	}
	if envAddr := strings.TrimSpace(zqkenv.MCPTCP().Get()); envAddr != "" {
		return envAddr
	}
	return resolveTCPFlag(addr)
}
