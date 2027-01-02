package feed

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

const (
	feedFlagCheckDiscord     = "check-discord"
	discordSourceSecretStore = "secretstore"
	discordSourceEnv         = "env"
	discordSourceMissing     = "missing"
)

type doctorDiscordOptions struct {
	OpenStore        func() secretstore.Store
	Getenv           func(string) string
	HTTPClient       *http.Client
	ValidateBotToken func(ctx context.Context, baseURL, botToken string, client *http.Client) (bridge.DiscordBotUser, error)
	ProbeGateway     func(ctx context.Context, botToken, gatewayURL string, intents int) (bridge.DiscordGatewayProbeResult, error)
}

func defaultDoctorDiscordOptions() doctorDiscordOptions {
	return doctorDiscordOptions{
		OpenStore:        openDefaultBridgeSecretStore,
		Getenv:           os.Getenv,
		ValidateBotToken: bridge.ValidateDiscordBotToken,
		ProbeGateway:     bridge.ProbeDiscordGateway,
	}
}

func NewDoctorCmd() *cobra.Command {
	return newDoctorCmdWithOptions(defaultDoctorDiscordOptions())
}

func newDoctorCmdWithOptions(discordOpts doctorDiscordOptions) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedDoctorCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runFeedDoctorWithOptions(cmd, args, discordOpts)
	}
	return cmd
}

// communityDefaultSeatingIDs must exist for feed ack/steer --persona-ref (SeedDefaultAgentSeatingPack).
var communityDefaultSeatingIDs = []string{
	objects.ConstPersonaDefaultOperator,
	objects.ConstPersonaDefaultAgent,
}

func runFeedDoctor(cmd *cobra.Command, args []string) error {
	return runFeedDoctorWithOptions(cmd, args, defaultDoctorDiscordOptions())
}

func runFeedDoctorWithOptions(cmd *cobra.Command, _ []string, discordOpts doctorDiscordOptions) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
			return err
		}
		var flags clipkg.FlagBag
		refresh := flags.Bool(cmd, "refresh-seats")
		dryRun := flags.Bool(cmd, "dry-run")
		pruneStale := flags.Bool(cmd, "prune-stale-awaits")
		autoExpire := flags.Bool(cmd, "auto-expire")
		checkDiscord := flags.Bool(cmd, feedFlagCheckDiscord)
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

		discordHealth, discordIssues := buildDiscordHealthSummary(cmd.Context(), proc.ProjectRoot(), checkDiscord, discordOpts)
		out["discord_bridge"] = discordHealth
		if len(discordIssues) > 0 {
			res.Issues = append(res.Issues, discordIssues...)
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

func resolveDiscordCredentialSource(ctx context.Context, store secretstore.Store, secretKey, envVar string, getenv func(string) string) (string, string, error) {
	if store != nil && secretKey != "" {
		inStore, err := hasSecretStoreKey(ctx, store, secretKey)
		if err != nil {
			return "", "", err
		}
		if inStore {
			val, rerr := resolveBridgeSecret(ctx, store, secretKey, envVar, getenv)
			return val, discordSourceSecretStore, rerr
		}
	}
	if envVar != "" {
		if envVal := strings.TrimSpace(getenv(envVar)); envVal != "" {
			return envVal, discordSourceEnv, nil
		}
	}
	return "", discordSourceMissing, nil
}

func hasDiscordAllowlistEntry(raw string) bool {
	for _, item := range strings.Split(raw, allowlistEntrySeparator) {
		entry := strings.ToLower(strings.TrimSpace(item))
		if strings.HasPrefix(entry, string(bridge.ChannelDiscord)+allowlistChannelSeparator) {
			return true
		}
	}
	return false
}

func buildDiscordHealthSummary(
	ctx context.Context,
	projectRoot string,
	checkLive bool,
	opts doctorDiscordOptions,
) (map[string]any, []string) {
	openStore := opts.OpenStore
	if openStore == nil {
		openStore = openDefaultBridgeSecretStore
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	store := openStore()

	botToken, botSrc, botErr := resolveDiscordCredentialSource(ctx, store, secretKeyBridgeDiscordBotToken, envBridgeDiscordBotToken, getenv)
	webhookURL, webhookSrc, webhookErr := resolveDiscordCredentialSource(ctx, store, secretKeyBridgeDiscordWebhookURL, envBridgeDiscordWebhookURL, getenv)
	_, pubSrc, pubErr := resolveDiscordCredentialSource(ctx, store, secretKeyBridgeDiscordPublicKey, envBridgeDiscordPublicKey, getenv)

	meta := loadDiscordBridgeMetadata(projectRoot)
	channelID := strings.TrimSpace(getenv(envBridgeDiscordDefaultChannelID))
	if channelID == "" {
		channelID = strings.TrimSpace(meta.DefaultChannelID)
	}
	guildID := strings.TrimSpace(getenv(envBridgeDiscordGuildID))
	if guildID == "" {
		guildID = strings.TrimSpace(meta.GuildID)
	}
	allowlistOK := hasDiscordAllowlistEntry(getenv(envBridgeAllowlist))

	configured := botSrc != discordSourceMissing ||
		webhookSrc != discordSourceMissing ||
		pubSrc != discordSourceMissing ||
		channelID != "" ||
		guildID != ""

	summary := map[string]any{
		"configured":                   configured,
		bridgeFieldCredentialsRedacted: true,
		"secretstore_available":        store != nil,
		"credentials": map[string]any{
			"bot_token_source":   botSrc,
			"webhook_url_source": webhookSrc,
			"public_key_source":  pubSrc,
		},
		"channel_configured":        channelID != "",
		"guild_configured":          guildID != "",
		"allowlist_configured":      allowlistOK,
		"gateway_ready":             botSrc != discordSourceMissing,
		"gateway_filter_configured": guildID != "" || channelID != "" || allowlistOK,
	}
	if channelID != "" {
		summary["default_channel_id"] = channelID
	}
	if guildID != "" {
		summary["guild_id"] = guildID
	}

	var issues []string
	for _, cerr := range []error{botErr, webhookErr, pubErr} {
		if cerr != nil {
			issues = append(issues, "discord_secretstore_error: "+redactBridgeSecretsInError(cerr, botToken, webhookURL))
		}
	}

	if !configured {
		if checkLive {
			issues = append(issues, "discord_not_configured: run '"+paths.CLIUsage("feed", "bridge", "setup", "discord")+"'")
		}
		return summary, issues
	}

	envOnly := botSrc == discordSourceEnv || webhookSrc == discordSourceEnv || pubSrc == discordSourceEnv
	summary["env_only_credentials"] = envOnly
	if envOnly {
		issues = append(issues, "discord_env_only_credentials: store Discord secrets in OS Keychain via '"+paths.CLIUsage("feed", "bridge", "setup", "discord")+"'")
	}
	if botSrc != discordSourceMissing && channelID == "" {
		issues = append(issues, "discord_missing_default_channel: set --channel-id via '"+paths.CLIUsage("feed", "bridge", "setup", "discord")+"' or "+envBridgeDiscordDefaultChannelID)
	}

	if checkLive && botToken != "" {
		issues = append(issues, probeDiscordLiveHealth(ctx, botToken, getenv, opts, summary)...)
	}

	return summary, issues
}

func probeDiscordLiveHealth(
	ctx context.Context,
	botToken string,
	getenv func(string) string,
	opts doctorDiscordOptions,
	summary map[string]any,
) []string {
	validateBotToken := opts.ValidateBotToken
	if validateBotToken == nil {
		validateBotToken = bridge.ValidateDiscordBotToken
	}
	probeGateway := opts.ProbeGateway
	if probeGateway == nil {
		probeGateway = bridge.ProbeDiscordGateway
	}

	var issues []string
	baseURL := strings.TrimSpace(getenv(envBridgeDiscordBaseURL))
	if user, uerr := validateBotToken(ctx, baseURL, botToken, opts.HTTPClient); uerr != nil {
		redacted := redactBridgeSecretsInError(uerr, botToken)
		summary["rest_ok"] = false
		summary["rest_error"] = redacted
		issues = append(issues, "discord_rest_check_failed: "+redacted)
	} else {
		summary["rest_ok"] = true
		summary["bot_user"] = user
	}

	gwURL := strings.TrimSpace(getenv(envBridgeDiscordGatewayURL))
	if gwRes, gerr := probeGateway(ctx, botToken, gwURL, bridge.DefaultDiscordGatewayIntents); gerr != nil {
		redacted := redactBridgeSecretsInError(gerr, botToken)
		summary["gateway_ok"] = false
		summary["gateway_error"] = redacted
		issues = append(issues, "discord_gateway_check_failed: "+redacted)
	} else {
		summary["gateway_ok"] = true
		summary["gateway_probe"] = gwRes
	}
	return issues
}
