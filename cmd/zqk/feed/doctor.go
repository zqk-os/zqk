package feed

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

func NewDoctorCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedDoctorCommandBuilder()
	cmd.RunE = runFeedDoctor
	return cmd
}

// communityDefaultSeatingIDs must exist for feed ack/steer --persona-ref (SeedDefaultAgentSeatingPack).
var communityDefaultSeatingIDs = []string{
	objects.ConstPersonaDefaultOperator,
	objects.ConstPersonaDefaultAgent,
}

func runFeedDoctor(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
			return err
		}
		var flags clipkg.FlagBag
		refresh := flags.Bool(cmd, "refresh-seats")
		dryRun := flags.Bool(cmd, "dry-run")
		pruneStale := flags.Bool(cmd, "prune-stale-awaits")
		autoExpire := flags.Bool(cmd, "auto-expire")
		if err := flags.Err(); err != nil {
			return err
		}
		prune := pruneStale || autoExpire

		var staleThreshold time.Duration
		if raw, ferr := cmd.Flags().GetString("stale-threshold"); ferr == nil && strings.TrimSpace(raw) != "" {
			parsed, perr := time.ParseDuration(strings.TrimSpace(raw))
			if perr != nil || parsed <= 0 {
				return errfmt.Errorf("invalid --stale-threshold %q: must be a positive duration (e.g. 10m, 1h)", raw)
			}
			staleThreshold = parsed
		}
		var autoExpireTTL time.Duration
		if raw, ferr := cmd.Flags().GetString("auto-expire-ttl"); ferr == nil && strings.TrimSpace(raw) != "" {
			parsed, perr := time.ParseDuration(strings.TrimSpace(raw))
			if perr != nil {
				return errfmt.Errorf("invalid --auto-expire-ttl %q: must be a valid duration (e.g. 24h, or -1s to disable)", raw)
			}
			autoExpireTTL = parsed
		}

		out := map[string]interface{}{}
		if refresh {
			ref, rerr := agentfeed.RefreshPeerSeatsFromLivePIDs(proc.ProjectRoot(), dryRun)
			if rerr != nil {
				return rerr
			}
			out["refresh_seats"] = ref
		}

		target, targetErr := resolveFeedMCPClientTarget(cmd, &flags)
		if targetErr != nil {
			return targetErr
		}
		subs, err := queryMCPSubscriberCountWithTLS(cmd.Context(), target.tcpAddr, target.tlsOpts, proc.ProjectRoot(), nil)

		res := agentfeed.InspectFeed(agentfeed.DoctorOptions{
			ProjectRoot:         proc.ProjectRoot(),
			MCPSubscribers:      subs,
			MCPQueryErr:         err,
			PruneStaleAwaits:    prune,
			StaleAwaitThreshold: staleThreshold,
			AutoExpireTTL:       autoExpireTTL,
			DryRun:              dryRun,
		})
		if res.ExpiredAwaits != nil && (res.ExpiredAwaits.ExpiredCount > 0 || prune) {
			out["expired_awaits"] = res.ExpiredAwaits
		}

		missingSeating := collectMissingDefaultSeating(proc, &res.Issues)
		out["default_seating_ok"] = len(missingSeating) == 0
		if len(missingSeating) > 0 {
			out["missing_default_seating"] = missingSeating
		}

		out["feed_health"] = res.FeedHealth
		out["mcp_subscribers"] = res.MCPSubscribers
		out["peer_wake_live"] = res.PeerWakeLive
		out["peer_seats_live"] = res.PeerSeatsLive
		out["contract_paths_ok"] = res.ContractPathsOK
		out["node_sovereignty"] = res.NodeSovereignty

		bridgeHealth, bridgeIssue := buildBridgeHealthSummary(proc.ProjectRoot())
		out["bridge_health"] = bridgeHealth
		if bridgeIssue != "" {
			res.Issues = append(res.Issues, bridgeIssue)
		}

		watchAuthErr := probeDaemonWatchAuth(cmd.Context(), target, proc.ProjectRoot())
		watchAuth, watchAuthIssue := buildDaemonWatchAuthSummary(proc.ProjectRoot(), target, watchAuthErr)
		out["daemon_watch_auth"] = watchAuth
		if watchAuthIssue != "" {
			res.Issues = append(res.Issues, watchAuthIssue)
		}

		if len(res.Issues) > 0 {
			out["issues"] = res.Issues
		}

		return cli.FormatOutput(cmd, out)
	})(cmd, nil)
}

var daemonWatchAuthRemedy = paths.RewriteCanonicalCLIInvocations("run 'zqk mcp ensure' to provision/align .zqk/mcp/daemon.token and .zqk/mcp/stdio.token (or set ZQK_MCP_STDIO_TOKEN), or pass --no-daemon to 'zqk feed watch'")

func probeDaemonWatchAuth(ctx context.Context, target feedMCPClientTarget, projectRoot string) error {
	pCtx, cancel := context.WithTimeout(ctx, mcp.DefaultFeedSteerMCPProbeTimeout)
	defer cancel()
	return newFeedMCPProxyDaemon(target.tcpAddr, target.tlsOpts, projectRoot, nil).ProbeWatchAuth(pCtx)
}

func isMCPAuthProbeError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Authentication required") ||
		strings.Contains(msg, "Authentication failed") ||
		strings.Contains(msg, "daemon_token") ||
		strings.Contains(msg, "loopback auth")
}

func collectMissingDefaultSeating(proc *cli.Processor, issues *[]string) []string {
	missingSeating := []string{}
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	for _, id := range communityDefaultSeatingIDs {
		if _, rerr := proc.Storage().Read(ctx, sec, id); rerr != nil {
			missingSeating = append(missingSeating, id)
			*issues = append(*issues, "missing_default_seating: "+id+paths.RewriteCanonicalCLIInvocations(" (run: zqk system seed-default-agent-seating)"))
		}
	}
	return missingSeating
}

func buildDaemonWatchAuthSummary(projectRoot string, target feedMCPClientTarget, queryErr error) (map[string]any, string) {
	summary := map[string]any{
		"tcp_addr": target.tcpAddr,
	}

	if target.tlsOpts.HasClientCert() {
		summary["auth_method"] = "mtls"
		if queryErr == nil {
			summary["can_authenticate"] = true
			summary["daemon_reachable"] = true
			summary["daemon_authed"] = true
			summary["detail"] = "daemon-backed feed watch can authenticate via mTLS"
			return summary, ""
		}
		if isMCPAuthProbeError(queryErr) {
			summary["can_authenticate"] = false
			summary["daemon_reachable"] = true
			summary["daemon_authed"] = false
			summary["detail"] = "daemon rejected mTLS authentication"
			summary["remedy"] = "verify --tls-cert/--tls-key/--tls-ca (or ZQK_MCP_TLS_*), or pass --no-daemon to '" + paths.CLIUsage("feed", "watch") + "'"
			return summary, "daemon_watch_auth_failed: " + queryErr.Error()
		}
		summary["can_authenticate"] = true
		summary["daemon_reachable"] = false
		summary["daemon_authed"] = false
		summary["detail"] = "mTLS client certificate configured (daemon not currently reachable)"
		return summary, ""
	}

	tok, source, tokFile := mcp.ResolveLoopbackWatchToken(projectRoot, false)
	summary["auth_method"] = source
	if tokFile != "" {
		summary["token_file"] = tokFile
	}

	if queryErr == nil {
		summary["can_authenticate"] = true
		summary["daemon_reachable"] = true
		summary["daemon_authed"] = true
		summary["detail"] = "daemon-backed feed watch can authenticate"
		return summary, ""
	}
	if isMCPAuthProbeError(queryErr) {
		summary["can_authenticate"] = false
		summary["daemon_reachable"] = true
		summary["daemon_authed"] = false
		summary["detail"] = "daemon rejected loopback authentication"
		summary["remedy"] = daemonWatchAuthRemedy
		return summary, "daemon_watch_auth_failed: " + queryErr.Error()
	}

	summary["daemon_reachable"] = false
	summary["daemon_authed"] = false
	if tok != "" && mcp.IsLoopbackAddr(target.tcpAddr) {
		summary["can_authenticate"] = true
		summary["detail"] = "local loopback token present (daemon not currently reachable)"
		return summary, ""
	}
	summary["can_authenticate"] = false
	if !mcp.IsLoopbackAddr(target.tcpAddr) {
		summary["detail"] = "remote TCP target requires mTLS (--tls-cert, --tls-key, --tls-ca)"
		summary["remedy"] = "pass --tls-cert/--tls-key/--tls-ca (or ZQK_MCP_TLS_*), or pass --no-daemon to '" + paths.CLIUsage("feed", "watch") + "'"
	} else {
		summary["detail"] = "no local loopback daemon token found (.zqk/mcp/daemon.token, .zqk/mcp/stdio.token, or ZQK_MCP_STDIO_TOKEN)"
		summary["remedy"] = daemonWatchAuthRemedy
	}
	return summary, "daemon_watch_auth_unavailable: " + summary["detail"].(string)
}
