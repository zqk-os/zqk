package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
)

// NewAgentOnboardCmd wires system agent-onboard (Vector A/B first-contact sync).
func NewAgentOnboardCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemAgentOnboardCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runAgentOnboard
	return cmd
}

func runAgentOnboard(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		root := proc.ProjectRoot()
		if root == emptyValue {
			return errfmt.Errorf("project root not found")
		}
		dryRun := flagutil.Bool(cmd, "dry-run")
		apply := flagutil.Bool(cmd, "apply")
		if !apply {
			dryRun = true
		}
		detectOnly := flagutil.Bool(cmd, "detect-only")
		skipSeat := flagutil.Bool(cmd, "skip-seat")
		skipPrime := flagutil.Bool(cmd, "skip-prime")
		skipSpecsSync := flagutil.Bool(cmd, "skip-specs-sync")
		allVendors := flagutil.Bool(cmd, "all-vendors")
		headless := flagutil.Bool(cmd, "headless")
		force := flagutil.Bool(cmd, "force")
		vendorsRaw := flagutil.String(cmd, "vendors")
		seatsRaw := flagutil.String(cmd, "seats")

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		sec := proc.SecurityContext()
		sessionOK := sec != nil && sec.AccountID != ""

		var seatPlan onboardSeatPlan
		if !detectOnly {
			seatPlan = planOnboardSeats(cmd.Context(), root, proc.Storage(), parseOnboardSeatsFlag(seatsRaw), skipSeat)
		}

		res, err := agentonboard.Run(agentonboard.Options{
			ProjectRoot:   root,
			Logger:        logger,
			Seat:          SeedDefaultAgentSeatingPack,
			SyncBuiltins:  syncBuiltinsForOnboard,
			DryRun:        dryRun,
			DetectOnly:    detectOnly,
			SkipSeat:      skipSeat,
			SkipPrime:     skipPrime,
			SkipSpecsSync: skipSpecsSync,
			AllVendors:    allVendors,
			Headless:      headless,
			Force:         force,
			VendorFilter:  agentonboard.NormalizeVendorFilter(vendorsRaw),
			SessionOK:     sessionOK,
		})
		if err != nil {
			return errfmt.Newf("agent-onboard").Wrap(err)
		}
		if !detectOnly && !isKernelInitialized(root) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("Kernel is not yet initialized in %s; run '%s' to complete setup", root, paths.CLIUsage("init")))
		}
		if !detectOnly && !dryRun {
			applyAgentOnboardPostActions(cmd, root, proc, res, seatPlan, vendorsRaw, skipPrime, skipSeat, allVendors, headless, logger)
		}
		// Dry-run and apply both report the seat plan resolved before any mutation: scoped
		// ACC-AGENT-<SEAT> accounts under ROL-AGENT-SEAT with no write:*.
		if !detectOnly {
			attachOnboardSeatPlanStage(res, seatPlan, dryRun)
		}
		if err := renderAgentOnboardOutput(cmd, res); err != nil {
			return err
		}
		return nil
	})(cmd, nil)
}

func renderAgentOnboardOutput(cmd *cobra.Command, res *agentonboard.Result) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, res); err != nil {
			return err
		}
	} else {
		renderAgentOnboardSummary(cmd, res)
	}
	if res.Status == agentonboard.ResultBlocked || res.Status == agentonboard.ResultFailed {
		return errfmt.Errorf("agent-onboard %s", res.Status)
	}
	return nil
}

func applyAgentOnboardPostActions(
	cmd *cobra.Command,
	root string,
	proc *cli.Processor,
	res *agentonboard.Result,
	seatPlan onboardSeatPlan,
	vendorsRaw string,
	skipPrime, skipSeat, allVendors, headless bool,
	logger logging.Logger,
) {
	if !skipPrime {
		if mcpVendors := resolveOnboardMCPVendorIDs(res, vendorsRaw, allVendors, headless); len(mcpVendors) > 0 {
			if err := mcp.AutoInstallProjectOnlyForVendors(root, mcpVendors, logger); err != nil {
				logging.Fluent(logger).Warn("Failed to sync project MCP configs during agent-onboard").WithError(err).Log()
			}
		}
	}
	if !skipSeat {
		if _, err := agentfeed.RefreshPeerSeatsFromLivePIDs(root, false); err != nil {
			logging.Fluent(logger).Warn("Failed to refresh peer seats during agent-onboard").WithError(err).Log()
		}
	}
	ensureInitGitignore(root, logger)
	if _, err := paths.ProvisionProjectBinSymlinks(root); err != nil {
		logging.Fluent(logger).Warn("Failed to provision project bin symlinks during agent-onboard").WithError(err).Log()
	}
	if err := EnsureGitHooks(root, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to ensure git pre-commit hook during agent-onboard").WithError(err).Log()
	}
	if err := ensureSupervisedDaemonRegistry(cmd.Context(), root, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to configure overseer daemon registry during agent-onboard").WithError(err).Log()
	}
	if _, err := vds.EnsureDefaultProfilePack(root); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default VDS profile pack during agent-onboard").WithError(err).Log()
	}
	provisionOnboardPerSeatAccounts(cmd, root, proc, seatPlan, logger, res)
	if sp := proc.Storage(); sp != nil {
		if warmErr := WarmTestDashboard(context.Background(), root, sp); warmErr != nil {
			logging.Fluent(logger).Debug("Failed to warm test dashboard during agent-onboard (non-critical)").WithError(warmErr).Log()
		}
	}
}

func resolveOnboardMCPVendorIDs(res *agentonboard.Result, vendorsRaw string, allVendors, headless bool) []string {
	if filter := agentonboard.NormalizeVendorFilter(vendorsRaw); len(filter) > 0 {
		ids := make([]string, 0, len(filter))
		for id := range filter {
			ids = append(ids, string(id))
		}
		sort.Strings(ids)
		return ids
	}
	if allVendors {
		known := agentonboard.KnownVendors()
		ids := make([]string, 0, len(known))
		for _, v := range known {
			ids = append(ids, string(v.ID))
		}
		return ids
	}
	if headless || res == nil {
		return nil
	}
	detectStage, ok := res.Stages[agentonboard.StageDetect]
	if !ok {
		return nil
	}
	detected, ok := detectStage.Detail["detected"].([]agentonboard.DetectedVendor)
	if !ok || len(detected) == 0 {
		return nil
	}
	ids := make([]string, 0, len(detected))
	for _, v := range detected {
		ids = append(ids, string(v.ID))
	}
	return ids
}

func syncBuiltinsForOnboard(projectRoot string, dryRun bool) (*agentonboard.BuiltinSyncResult, error) {
	seededRes, err := SyncSeededPoliciesAndPrompts(projectRoot, dryRun)
	if err != nil {
		return nil, errfmt.Newf("sync built-in policies and prompts").Wrap(err)
	}
	jobsRes, err := SyncSeededSchedulerJobs(projectRoot, dryRun)
	if err != nil {
		return nil, errfmt.Newf("sync built-in scheduler jobs").Wrap(err)
	}
	return &agentonboard.BuiltinSyncResult{
		PoliciesBackfilled: seededRes.PoliciesBackfilled,
		PoliciesMissing:    seededRes.PoliciesMissing,
		PromptsBackfilled:  seededRes.PromptsBackfilled,
		PromptsMissing:     seededRes.PromptsMissing,
		JobsUpdated:        jobsRes.Updated,
		JobsOutdated:       jobsRes.Outdated,
	}, nil
}

func renderAgentOnboardSummary(cmd *cobra.Command, res *agentonboard.Result) {
	if err := cli.WriteOutput(cmd, []byte(formatAgentOnboardSummary(res))); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile("")).Warn("Failed to write agent-onboard summary").WithError(err).Log()
	}
}

func formatAgentOnboardSummary(res *agentonboard.Result) string {
	var buf strings.Builder
	buf.WriteString("🤖 ZQK Agent Onboard & Environment Sync\n")
	buf.WriteString("======================================\n\n")

	writeOnboardDetectedHostsSection(&buf, res)
	writeOnboardPrimeWorkspaceSection(&buf, res)
	writeOnboardSpecsAndBuiltinsSection(&buf, res)
	writeOnboardSeatingSection(&buf, res)
	writeOnboardPerSeatAccountsSection(&buf, res)
	writeOnboardDaemonsAndHooksSection(&buf)
	writeOnboardConnectGuideSection(&buf)

	return buf.String()
}

func writeOnboardDetectedHostsSection(buf *strings.Builder, res *agentonboard.Result) {
	buf.WriteString(strutil.GlyphSuccess + " Detected Agent Hosts:\n")
	if detectStage, ok := res.Stages[agentonboard.StageDetect]; ok {
		if detected, ok := detectStage.Detail["detected"].([]agentonboard.DetectedVendor); ok && len(detected) > 0 {
			for _, v := range detected {
				fmt.Fprintf(buf, "  • %s (markers: %s)\n", v.DisplayName, strings.Join(v.Markers, ", "))
			}
		} else {
			buf.WriteString("  • Generic / Headless environment (.agents/AGENTS.md active)\n")
		}
	}
}

func writeOnboardPrimeWorkspaceSection(buf *strings.Builder, res *agentonboard.Result) {
	isDryRun := false
	if primeStage, ok := res.Stages[agentonboard.StagePrimeWorkspace]; ok {
		if dr, ok := primeStage.Detail["dry_run"].(bool); ok {
			isDryRun = dr
		}
	}
	if isDryRun {
		buf.WriteString("\n" + strutil.GlyphSuccess + " Workspace & Kernel Directives Preview (--dry-run):\n")
	} else {
		buf.WriteString("\n" + strutil.GlyphSuccess + " Primed Workspace & Kernel Directives:\n")
	}
	primeStage, ok := res.Stages[agentonboard.StagePrimeWorkspace]
	if !ok {
		buf.WriteString("  • Directives synced into .agents/AGENTS.md\n")
		return
	}

	overwrittenSet := map[string]bool{}
	if ov, ok := primeStage.Detail["overwritten"].([]string); ok {
		for _, f := range ov {
			overwrittenSet[f] = true
		}
	}
	if actions, ok := primeStage.Detail["file_actions"].([]map[string]string); ok && len(actions) > 0 && isDryRun {
		for _, a := range actions {
			switch a["action"] {
			case "would_create":
				fmt.Fprintf(buf, "  • Would create %s\n", a["path"])
			case "would_overwrite":
				fmt.Fprintf(buf, "  • Would overwrite %s\n", a["path"])
			case "unchanged":
				fmt.Fprintf(buf, "  • Unchanged %s\n", a["path"])
			}
		}
	} else if files, ok := primeStage.Detail["files"].([]string); ok && len(files) > 0 {
		for _, f := range files {
			switch {
			case overwrittenSet[f]:
				fmt.Fprintf(buf, "  • Overwrote %s (backup saved to %s.bak)\n", f, f)
			case isDryRun:
				fmt.Fprintf(buf, "  • Would sync %s\n", f)
			default:
				fmt.Fprintf(buf, "  • Synced %s\n", f)
			}
		}
	}
	if pruned, ok := primeStage.Detail["skills_pruned"].([]string); ok && len(pruned) > 0 {
		for _, p := range pruned {
			if isDryRun {
				fmt.Fprintf(buf, "  • Would prune skill directory %s\n", p)
			} else {
				fmt.Fprintf(buf, "  • Pruned skill directory %s (backup saved under %s/backups/agent-onboard/%s)\n", p, paths.ProjectDataDir, p)
			}
		}
	}
	if skipped, ok := primeStage.Detail["skipped"].([]string); ok && len(skipped) > 0 && !isDryRun {
		fmt.Fprintf(buf, "  • Existing vendor configs preserved (%s)\n", strings.Join(skipped, ", "))
	}
}

func writeOnboardSpecsAndBuiltinsSection(buf *strings.Builder, res *agentonboard.Result) {
	if specsStage, ok := res.Stages[agentonboard.StageSpecsSync]; ok && specsStage.Status == agentonboard.StageSkipped {
		reason, _ := specsStage.Detail["reason"].(string)
		fmt.Fprintf(buf, "  • Built-in spec sync skipped (%s)\n", reason)
	}
	if res.SpecsSync != nil && len(res.SpecsSync.Updated) > 0 {
		fmt.Fprintf(buf, "  • Refreshed %d built-in spec file(s) from binary (%s)\n", len(res.SpecsSync.Updated), paths.ProcessInternalDir)
	}
	if res.SpecsSync != nil && res.SpecsSync.DryRun && len(res.SpecsSync.Outdated) > 0 {
		fmt.Fprintf(buf, "  • Dry-run: apply would update %d built-in spec file(s), including tracked files under %s and %s\n",
			len(res.SpecsSync.Outdated), paths.ProcessInternalDir, paths.CLICommandSpecsDir)
	}
	if res.BuiltinsSync != nil {
		if len(res.BuiltinsSync.PoliciesBackfilled) > 0 {
			fmt.Fprintf(buf, "  • Backfilled %d missing built-in policy object(s)\n", len(res.BuiltinsSync.PoliciesBackfilled))
		}
		if len(res.BuiltinsSync.PromptsBackfilled) > 0 {
			fmt.Fprintf(buf, "  • Backfilled %d missing built-in prompt template(s)\n", len(res.BuiltinsSync.PromptsBackfilled))
		}
		if len(res.BuiltinsSync.JobsUpdated) > 0 {
			fmt.Fprintf(buf, "  • Refreshed %d stale built-in scheduler job(s)\n", len(res.BuiltinsSync.JobsUpdated))
		}
		missingTotal := len(res.BuiltinsSync.PoliciesMissing) + len(res.BuiltinsSync.PromptsMissing) + len(res.BuiltinsSync.JobsOutdated)
		if missingTotal > 0 {
			fmt.Fprintf(buf, "  • Dry-run detected %d missing/stale built-in kernel object(s) (run '%s' or re-run without --dry-run)\n",
				missingTotal, paths.CLIUsage("sync", "all"))
		}
	}
	if len(res.Warnings) > 0 {
		buf.WriteString("\n" + strutil.GlyphWarning + "  Directive Freshness Warnings:\n")
		for _, w := range res.Warnings {
			fmt.Fprintf(buf, "  • %s\n", w)
		}
	}
}

func writeOnboardSeatingSection(buf *strings.Builder, res *agentonboard.Result) {
	seatStage, ok := res.Stages[agentonboard.StageSeat]
	if !ok {
		return
	}
	buf.WriteString("\n" + strutil.GlyphSuccess + " Agent Seating & Roles:\n")
	created := 0
	if c, ok := seatStage.Detail["created"].(int); ok {
		created = c
	}
	if created > 0 {
		fmt.Fprintf(buf, "  • Seeded %d default personas (System Architect, Code Craftsman, QA Verification)\n", created)
	} else {
		buf.WriteString("  • Default personas and agent seating active\n")
	}
}

func writeOnboardPerSeatAccountsSection(buf *strings.Builder, res *agentonboard.Result) {
	seatAccStage, ok := res.Stages[stagePerSeatAccounts]
	if !ok {
		return
	}
	if seatAccStage.Status == agentonboard.StageSkipped {
		buf.WriteString("\n" + strutil.GlyphSuccess + " Scoped Per-Seat Agent Accounts: skipped (--skip-seat without --seats)\n")
		return
	}
	seatAccDryRun := false
	if dr, ok := seatAccStage.Detail["dry_run"].(bool); ok {
		seatAccDryRun = dr
	}
	if seatAccDryRun {
		buf.WriteString("\n" + strutil.GlyphSuccess + " Scoped Per-Seat Agent Accounts Preview (--dry-run):\n")
	} else {
		buf.WriteString("\n" + strutil.GlyphSuccess + " Scoped Per-Seat Agent Accounts:\n")
	}
	roleID, _ := seatAccStage.Detail["role_id"].(string)
	if roleID == emptyValue {
		roleID = defaultAgentSeatRoleID
	}
	fmt.Fprintf(buf, "  • Role %s (no write:* grant)\n", roleID)
	if accounts, ok := seatAccStage.Detail["accounts"].([]map[string]string); ok {
		for _, acc := range accounts {
			accountID := acc["account_id"]
			seatName := acc["seat_name"]
			if seatAccDryRun {
				fmt.Fprintf(buf, "  • Would provision %s for seat %s under %s\n", accountID, seatName, roleID)
			} else {
				fmt.Fprintf(buf, "  • Provisioned %s for seat %s under %s\n", accountID, seatName, roleID)
			}
		}
	} else if accountIDs, ok := seatAccStage.Detail["account_ids"].([]string); ok {
		for _, accountID := range accountIDs {
			if seatAccDryRun {
				fmt.Fprintf(buf, "  • Would provision %s under %s\n", accountID, roleID)
			} else {
				fmt.Fprintf(buf, "  • Provisioned %s under %s\n", accountID, roleID)
			}
		}
	}
}

func writeOnboardDaemonsAndHooksSection(buf *strings.Builder) {
	buf.WriteString("\n" + strutil.GlyphSuccess + " System Daemons & Hooks:\n")
	gitDir := filepath.Join(cli.ResolveProjectRoot("."), ".git")
	if _, err := fileutil.Stat(gitDir); err == nil {
		prePush := filepath.Join(gitDir, "hooks", "pre-push")
		preCommit := filepath.Join(gitDir, "hooks", "pre-commit")
		hasPush := false
		hasCommit := false
		if info, err := fileutil.Stat(prePush); err == nil && info.Mode()&0111 != 0 {
			hasPush = true
		}
		if info, err := fileutil.Stat(preCommit); err == nil && info.Mode()&0111 != 0 {
			hasCommit = true
		}
		if hasCommit && hasPush {
			buf.WriteString("  • Git verification hooks (pre-commit, pre-push): active\n")
		} else {
			if hasCommit {
				buf.WriteString("  • Git pre-commit hook: active\n")
			} else {
				buf.WriteString("  " + strutil.GlyphWarning + "  Git pre-commit hook: NOT configured in .git/hooks/pre-commit\n")
			}
			if hasPush {
				buf.WriteString("  • Git pre-push hook: active\n")
			} else {
				fmt.Fprintf(buf, "  "+strutil.GlyphWarning+"  Git pre-push hook: NOT configured in .git/hooks/pre-push (run '%s')\n", paths.CLIInvocation("system sync-git-hooks"))
			}
		}
	} else {
		buf.WriteString("  • Git hooks: repository not detected (.git missing)\n")
	}
	fmt.Fprintf(buf, "  • Overseer daemon registry: configured (start unified supervision with '%s')\n", paths.CLIUsage("daemon", "run"))
}

func writeOnboardConnectGuideSection(buf *strings.Builder) {
	cmdName := paths.CLICommandName
	buf.WriteString("\n🔌 Connect Your AI Agent (Seating Guide):\n")
	buf.WriteString("  • Cursor:             Pre-configured! Reads .agents/AGENTS.md and .cursor/mcp.json.\n")
	fmt.Fprintf(buf, "  • Claude Desktop:     Run '%s mcp install' then restart Claude.\n", cmdName)
	fmt.Fprintf(buf, "  • Claude Code (CLI):  .mcp.json is already configured. Start 'claude' in the project and approve the '%s' server.\n", cmdName)
	buf.WriteString("  • Windsurf (Cascade): Pre-configured! Reads .windsurfrules and mcp_config.json.\n")
	buf.WriteString("  • Cline / Roo Code:   Pre-configured! Reads .clinerules and cline_mcp_settings.json.\n")
	buf.WriteString("  • Gemini/Antigravity: Native workspace integration via .agents/AGENTS.md.\n")
	fmt.Fprintf(buf, "  • Hermes / OpenClaw:  Direct CLI ('%s workflow whats-next') or TCP ('%s mcp proxy --tcp 127.0.0.1:7777').\n", cmdName, cmdName)

	buf.WriteString("\n⚡ Recommended Agent Tooling:\n")
	fmt.Fprintf(buf, "  • Fast In-Process Code Search: Run '%s grep <pattern>' (trigram-indexed + AST search; token-budgeted compact via -f compact --max-tokens 2000, or -f json for structured parsing)\n", cmdName)

	buf.WriteString("\n💬 Prompt your AI agent to begin:\n")
	fmt.Fprintf(buf, "   \"You are paired with the ZQK Knowledge Kernel. Run '%s do' to claim and execute work.\"\n\n", cmdName)
	fmt.Fprintf(buf, "Or run directly in terminal: %s do\n", cmdName)
	fmt.Fprintf(buf, "Launch Visual Web Studio:    %s ui -w\n", cmdName)
	buf.WriteString("\nDetailed Guide: docs/onboarding/AI_AGENT_ONBOARDING.md\n")
}
