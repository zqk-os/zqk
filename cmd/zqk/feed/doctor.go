package feed

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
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

		subs, err := queryMCPSubscriberCount(cmd.Context(), "", nil)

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

		// Community default seating (init pack). Ghost PER-DEFAULT-* breaks feed ack.
		missingSeating := []string{}
		ctx := pkgctx.NewSystemContext()
		sec := pkgctx.NewSystemSecurityContext()
		for _, id := range communityDefaultSeatingIDs {
			if _, rerr := proc.Storage().Read(ctx, sec, id); rerr != nil {
				missingSeating = append(missingSeating, id)
				res.Issues = append(res.Issues, "missing_default_seating: "+id+paths.RewriteCanonicalCLIInvocations(" (run: zqk system seed-default-agent-seating)"))
			}
		}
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

		if len(res.Issues) > 0 {
			out["issues"] = res.Issues
		}

		return cli.FormatOutput(cmd, out)
	})(cmd, nil)
}
