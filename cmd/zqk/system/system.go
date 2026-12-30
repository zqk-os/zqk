package system

import (
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/zqkdev"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewSystemCmd creates a new system command group
func NewSystemCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"System operations (health, validation, and maintenance)",
		"System operations for health checks, validation, and maintenance.",
		"",
		"This command group provides operations for system-level management:",
		"  Common operations: check (object health and compliance), align (strategic alignment)",
		"  Specialized operations: init, status, validate, sync",
	).
		AddExample("Common operations", "%s system check").
		AddExample("Strategic alignment", "%s system align --gaps").
		AddExample("Specialized operations", "%s system init").
		AddExample("Show status", "%s system status").
		AddExample("Validate objects", "%s system validate").
		AddExample("Sync system", "%s system sync")

	systemCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemCommandBuilder(), &cobra.Command{
		Use: "system",
	})
	systemCmd.PersistentPreRunE = runSystemSchedulerGuard

	helpBuilder.ApplyToCommand(systemCmd)
	systemCmd.PersistentFlags().Bool("allow-degraded", false, "Allow scheduler-dependent commands to run when scheduler daemon is not running")

	registerSystemCoreCommands(systemCmd)
	if isAdminCodegenEnabled() {
		registerSystemCodegenCommands(systemCmd)
	}
	registerSystemMaintenanceCommands(systemCmd)
	registerSystemSpecializedCommands(systemCmd)
	registerStudioCommands(systemCmd)

	// ADR-0049 Wave 3: declutter default `zqk system --help` by hiding
	// internal/plumbing/one-off/maintenance subcommands while keeping them
	// registered and callable.
	applySystemHelpVisibility(systemCmd)

	return systemCmd
}

func isAdminCodegenEnabled() bool {
	if len(os.Args) > 0 {
		base := os.Args[0]
		adminSuffix := brand.CanonicalExecutableToken + "-admin"
		if strings.HasSuffix(base, adminSuffix) || strings.HasSuffix(base, adminSuffix+".exe") ||
			strings.HasSuffix(base, brand.ExecutableName()+"-admin") || strings.HasSuffix(base, brand.ExecutableName()+"-admin.exe") {
			return true
		}
	}
	return zqkenv.DevCodegen().Get() == "1" || zqkenv.Codegen().Get() == "1"
}

func registerSystemCoreCommands(systemCmd *cobra.Command) {
	systemCmd.AddCommand(
		NewCheckCmd(),
		NewCheckPolicyCmd(),
		NewExportGateCmd(),
		NewMetricsCmd(),
		NewAuditReportCmd(),
		NewImprovementReportCmd(),
		NewEnsureRetentionJobsCmd(),
		NewRetentionToleranceCmd(),
		NewMigrateCasCmd(),
		NewCompactJournalCmd(),
		NewCompactWALCmd(),
		NewWALVerifyCmd(),
		NewCleanupDuplicatesCmd(),
		NewQuarantineReportCmd(),
		NewCleanupQuarantineCmd(),
		NewHealthDataCmd(),
		NewDataCellsCmd(),
		NewDashboardCmd(),
		NewSnapshotScenarioCmd(),
		NewSnapshotExpandCmd(),
		NewSnapshotVerifyCmd(),
		NewSnapshotCmd(),
		NewStateCommitCmd(),
		NewStateDiffCmd(),
		NewStateRestoreCmd(),
		NewKernelIntegrityCmd(),
		NewObjectCountReportCmd(),
		NewObjectHygieneScanCmd(),
		NewTruthSentinelCmd(),
		NewUpdateSpecsCmd(),
		NewSpecOriginationCmd(),
		NewCliHooksCmd(),
	)
}

func registerSystemCodegenCommands(systemCmd *cobra.Command) {
	systemCmd.AddCommand(
		zqkdev.NewGenerateInstanceBuildersCmd(),
		zqkdev.NewGenerateLifecycleBuildersCmd(),
		zqkdev.NewGenerateProfileBuildersCmd(),
		zqkdev.NewGenerateTraitBuildersCmd(),
		zqkdev.NewGenerateRoutingBuildersCmd(),
		zqkdev.NewGenerateConfigBuildersCmd(),
		NewGenerateAPIBuildersCmd(),
		zqkdev.NewGenerateCommandBuildersCmd(),
		zqkdev.NewGenerateSpecIndexCmd(),
		zqkdev.NewGenerateFieldKeysCmd(),
		NewGeneratePipelineOutcomeKeysCmd(),
		NewHydrateGraphCmd(),
		NewSyncGlossaryFromSpecsCmd(),
		NewSyncIDPrefixesFromSpecsCmd(),
		NewRepairYAMLCmd(),
	)
}

func registerSystemMaintenanceCommands(systemCmd *cobra.Command) {
	systemCmd.AddCommand(
		NewRecoverCASCmd(),
		NewRepairCASCorruptionCmd(),
		NewSyncCASIndexCmd(),
		NewReindexCmd(),
		NewFederateCmd(),
		NewPromptBuilderCmd(),
		NewTelemetryCmd(),
		NewCleanBranchesCmd(),
		NewPolicyInterruptsCmd(),
		NewStreamGCCmd(),
		NewDiskUsageCmd(),
		NewDiskMaintenanceCmd(),
		NewLinkWorktreeCmd(),
		NewResourceHygieneCmd(),
		NewVendorPurgeCmd(),
	)
}

func registerSystemSpecializedCommands(systemCmd *cobra.Command) {
	sysInitCmd := NewInitCmd()
	clipkg.MarkDeclaredAlias(sysInitCmd, "init")
	sysAgentOnboardCmd := NewAgentOnboardCmd()
	clipkg.MarkDeclaredAlias(sysAgentOnboardCmd, "onboard")

	systemCmd.AddCommand(
		sysInitCmd,
		NewStarterRemoveCmd(),
		NewStartHereCmd(),
		NewQuickstartCmd(),
		sysAgentOnboardCmd,
		NewOnboardRepoCmd(),
		NewSyncPackageReadmeIndexCmd(),
		NewTestDriveCmd(),
		NewGenerateAgentConfigsCmd(),
		NewSeedDefaultAgentSeatingCmd(),
		NewRebuildGraphProjectionCmd(),
		NewStatusCmd(),
		NewShutdownCmd(),
		NewStartCmd(),
		NewRestartCmd(),
		NewWhoamiCmd(),
		NewValidateCmd(),
		NewValidateCommandSpecsCmd(),
		NewValidateAgentRulesCmd(),
		NewAlignCmd(),
		NewAuditMilestonesCmd(),
		NewValidateScenarioCmd(),
		NewSyncCmd(),
		NewAuditStreamCmd(),
		NewSyncGitHooksCmd(),
		NewSyncSpecsCmd(),
		NewDoctorCmd(),
		NewHealthDigestCmd(),
		NewSelfTestCmd(),
		NewUpgradeCmd(),
		NewOrchestrateBatchCmd(),
		NewSealSkillCmd(),
		NewGitCmd(),
		NewVerifyCompletionCmd(),
		NewAutoFixBatchCmd(),
		NewAutoFixProcessPendingCmd(),
		NewConfigGetCmd(),
		NewSemanticBridgeDaemonCmd(),
		NewFSWatcherDaemonCmd(),
		NewEmergencyManagerCmd(),
		NewHolonCmd(),
		NewHolonStatusCmd(),
	)
}
