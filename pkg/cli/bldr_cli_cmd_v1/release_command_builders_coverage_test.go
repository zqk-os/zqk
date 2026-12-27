package bldr_cli_cmd_v1

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Builders added after the generated inventory in all_command_builders_generated_test.go.
var releaseCommandBuilders = []struct {
	name string
	fn   func() *cobra.Command
}{
	{"NewAgentBootCommandBuilder", NewAgentBootCommandBuilder},
	{"NewAgentCapWaitCommandBuilder", NewAgentCapWaitCommandBuilder},
	{"NewAgentFeedBridgeCommandBuilder", NewAgentFeedBridgeCommandBuilder},
	{"NewAgentFeedBridgeCommandsCommandBuilder", NewAgentFeedBridgeCommandsCommandBuilder},
	{"NewAgentFeedBridgeDlqListCommandBuilder", NewAgentFeedBridgeDlqListCommandBuilder},
	{"NewAgentFeedBridgeDlqReplayCommandBuilder", NewAgentFeedBridgeDlqReplayCommandBuilder},
	{"NewAgentFeedBridgeMetricsCommandBuilder", NewAgentFeedBridgeMetricsCommandBuilder},
	{"NewAgentFeedBridgeNotifyTestCommandBuilder", NewAgentFeedBridgeNotifyTestCommandBuilder},
	{"NewAgentFeedBridgeRulesCommandBuilder", NewAgentFeedBridgeRulesCommandBuilder},
	{"NewAgentFeedBridgeStatusCommandBuilder", NewAgentFeedBridgeStatusCommandBuilder},
	{"NewAgentFeedBridgeTestWebhookCommandBuilder", NewAgentFeedBridgeTestWebhookCommandBuilder},
	{"NewAgentFeedTailCommandBuilder", NewAgentFeedTailCommandBuilder},
	{"NewAgentHookAddCommandBuilder", NewAgentHookAddCommandBuilder},
	{"NewAgentHookDisableCommandBuilder", NewAgentHookDisableCommandBuilder},
	{"NewAgentHookDoctorCommandBuilder", NewAgentHookDoctorCommandBuilder},
	{"NewAgentHookEnableCommandBuilder", NewAgentHookEnableCommandBuilder},
	{"NewAgentHookListCommandBuilder", NewAgentHookListCommandBuilder},
	{"NewAgentHookPreEditCommandBuilder", NewAgentHookPreEditCommandBuilder},
	{"NewAgentHookRemoveCommandBuilder", NewAgentHookRemoveCommandBuilder},
	{"NewAgentHookSessionStartCommandBuilder", NewAgentHookSessionStartCommandBuilder},
	{"NewAgentHookShowCommandBuilder", NewAgentHookShowCommandBuilder},
	{"NewAgentInstallSeatWorkersCommandBuilder", NewAgentInstallSeatWorkersCommandBuilder},
	{"NewAgentRosterCommandBuilder", NewAgentRosterCommandBuilder},
	{"NewAgentRosterExportCommandBuilder", NewAgentRosterExportCommandBuilder},
	{"NewAgentSwarmDispatchCommandBuilder", NewAgentSwarmDispatchCommandBuilder},
	{"NewAgentSwarmHeartbeatCommandBuilder", NewAgentSwarmHeartbeatCommandBuilder},
	{"NewAgentSwarmSpawnCommandBuilder", NewAgentSwarmSpawnCommandBuilder},
	{"NewAgentUsageCommandBuilder", NewAgentUsageCommandBuilder},
	{"NewAgentUsageIngestCommandBuilder", NewAgentUsageIngestCommandBuilder},
	{"NewAgentUsageReportCommandBuilder", NewAgentUsageReportCommandBuilder},
	{"NewAttestCommandBuilder", NewAttestCommandBuilder},
	{"NewAttestDisparityCommandBuilder", NewAttestDisparityCommandBuilder},
	{"NewAttestRecordCommandBuilder", NewAttestRecordCommandBuilder},
	{"NewAttestVerifyCommandBuilder", NewAttestVerifyCommandBuilder},
	{"NewAuthPersonaCommandBuilder", NewAuthPersonaCommandBuilder},
	{"NewAuthRebindCommandBuilder", NewAuthRebindCommandBuilder},
	{"NewAuthWhoamiCommandBuilder", NewAuthWhoamiCommandBuilder},
	{"NewAutopilotCommandBuilder", NewAutopilotCommandBuilder},
	{"NewBrokerAuditCommandBuilder", NewBrokerAuditCommandBuilder},
	{"NewBrokerAuditTailCommandBuilder", NewBrokerAuditTailCommandBuilder},
	{"NewBrokerCommandBuilder", NewBrokerCommandBuilder},
	{"NewBrokerDoctorCommandBuilder", NewBrokerDoctorCommandBuilder},
	{"NewBrokerGrantsCommandBuilder", NewBrokerGrantsCommandBuilder},
	{"NewBrokerGrantsIssueCommandBuilder", NewBrokerGrantsIssueCommandBuilder},
	{"NewBrokerGrantsListCommandBuilder", NewBrokerGrantsListCommandBuilder},
	{"NewBrokerGrantsRevokeCommandBuilder", NewBrokerGrantsRevokeCommandBuilder},
	{"NewBrokerGrantsShowCommandBuilder", NewBrokerGrantsShowCommandBuilder},
	{"NewBrokerServeCommandBuilder", NewBrokerServeCommandBuilder},
	{"NewBundleAddCommandBuilder", NewBundleAddCommandBuilder},
	{"NewBundleCommandBuilder", NewBundleCommandBuilder},
	{"NewBundleInfoCommandBuilder", NewBundleInfoCommandBuilder},
	{"NewBundleListCommandBuilder", NewBundleListCommandBuilder},
	{"NewBundleRemoveCommandBuilder", NewBundleRemoveCommandBuilder},
	{"NewBundleValidateCommandBuilder", NewBundleValidateCommandBuilder},
	{"NewBundleVerifyCommandBuilder", NewBundleVerifyCommandBuilder},
	{"NewCapabilityAuthorizeCommandBuilder", NewCapabilityAuthorizeCommandBuilder},
	{"NewCapabilityCommandBuilder", NewCapabilityCommandBuilder},
	{"NewCapabilityListCommandBuilder", NewCapabilityListCommandBuilder},
	{"NewCiInitCommandBuilder", NewCiInitCommandBuilder},
	{"NewCiReleaseNotesCommandBuilder", NewCiReleaseNotesCommandBuilder},
	{"NewCiReleasePreflightCommandBuilder", NewCiReleasePreflightCommandBuilder},
	{"NewContextCommandBuilder", NewContextCommandBuilder},
	{"NewContextRecallCommandBuilder", NewContextRecallCommandBuilder},
	{"NewContextSnapshotCommandBuilder", NewContextSnapshotCommandBuilder},
	{"NewDaemonRecycleCommandBuilder", NewDaemonRecycleCommandBuilder},
	{"NewDaemonTopCommandBuilder", NewDaemonTopCommandBuilder},
	{"NewEvalCommandBuilder", NewEvalCommandBuilder},
	{"NewEvalLlmScrutinyCommandBuilder", NewEvalLlmScrutinyCommandBuilder},
	{"NewEvalMatrixCommandBuilder", NewEvalMatrixCommandBuilder},
	{"NewEvalParityCommandBuilder", NewEvalParityCommandBuilder},
	{"NewEvalReduceCommandBuilder", NewEvalReduceCommandBuilder},
	{"NewEvalRunCommandBuilder", NewEvalRunCommandBuilder},
	{"NewEvalValidateCommandBuilder", NewEvalValidateCommandBuilder},
	{"NewFeedBridgeCommandBuilder", NewFeedBridgeCommandBuilder},
	{"NewFeedBridgeCommandsCommandBuilder", NewFeedBridgeCommandsCommandBuilder},
	{"NewFeedBridgeDlqListCommandBuilder", NewFeedBridgeDlqListCommandBuilder},
	{"NewFeedBridgeDlqReplayCommandBuilder", NewFeedBridgeDlqReplayCommandBuilder},
	{"NewFeedBridgeMetricsCommandBuilder", NewFeedBridgeMetricsCommandBuilder},
	{"NewFeedBridgeNotifyTestCommandBuilder", NewFeedBridgeNotifyTestCommandBuilder},
	{"NewFeedBridgeRulesCommandBuilder", NewFeedBridgeRulesCommandBuilder},
	{"NewFeedBridgeStatusCommandBuilder", NewFeedBridgeStatusCommandBuilder},
	{"NewFeedBridgeTestWebhookCommandBuilder", NewFeedBridgeTestWebhookCommandBuilder},
	{"NewFeedTailCommandBuilder", NewFeedTailCommandBuilder},
	{"NewGateApproveCommandBuilder", NewGateApproveCommandBuilder},
	{"NewGateCommandBuilder", NewGateCommandBuilder},
	{"NewGateListCommandBuilder", NewGateListCommandBuilder},
	{"NewGateRejectCommandBuilder", NewGateRejectCommandBuilder},
	{"NewGateReviewCommandBuilder", NewGateReviewCommandBuilder},
	{"NewGateStageCommandBuilder", NewGateStageCommandBuilder},
	{"NewGoCommandBuilder", NewGoCommandBuilder},
	{"NewGrantApproveCommandBuilder", NewGrantApproveCommandBuilder},
	{"NewGrantCommandBuilder", NewGrantCommandBuilder},
	{"NewGrantIssueCommandBuilder", NewGrantIssueCommandBuilder},
	{"NewGrantListCommandBuilder", NewGrantListCommandBuilder},
	{"NewGrantRequestCommandBuilder", NewGrantRequestCommandBuilder},
	{"NewGrantRevokeCommandBuilder", NewGrantRevokeCommandBuilder},
	{"NewImpactCommandBuilder", NewImpactCommandBuilder},
	{"NewIoCommandBuilder", NewIoCommandBuilder},
	{"NewIoFetchCommandBuilder", NewIoFetchCommandBuilder},
	{"NewKeystoreAuditCommandBuilder", NewKeystoreAuditCommandBuilder},
	{"NewKeystoreMigrateAuditorCommandBuilder", NewKeystoreMigrateAuditorCommandBuilder},
	{"NewKeystoreVerifyCommandBuilder", NewKeystoreVerifyCommandBuilder},
	{"NewLlmCommandBuilder", NewLlmCommandBuilder},
	{"NewLlmInspectCommandBuilder", NewLlmInspectCommandBuilder},
	{"NewLlmListCommandBuilder", NewLlmListCommandBuilder},
	{"NewLlmSelectCommandBuilder", NewLlmSelectCommandBuilder},
	{"NewLlmServeCommandBuilder", NewLlmServeCommandBuilder},
	{"NewLlmStatusCommandBuilder", NewLlmStatusCommandBuilder},
	{"NewLlmTestCommandBuilder", NewLlmTestCommandBuilder},
	{"NewMcpDoctorCommandBuilder", NewMcpDoctorCommandBuilder},
	{"NewMcpPruneCommandBuilder", NewMcpPruneCommandBuilder},
	{"NewMeshQuorumCommandBuilder", NewMeshQuorumCommandBuilder},
	{"NewMeshReconcileCommandBuilder", NewMeshReconcileCommandBuilder},
	{"NewObjectRequirementsCommandBuilder", NewObjectRequirementsCommandBuilder},
	{"NewObserverInterpretCommandBuilder", NewObserverInterpretCommandBuilder},
	{"NewPlanBranchCommandBuilder", NewPlanBranchCommandBuilder},
	{"NewPlanCommandBuilder", NewPlanCommandBuilder},
	{"NewPlanPruneCommandBuilder", NewPlanPruneCommandBuilder},
	{"NewPreCommitAttestationCommandBuilder", NewPreCommitAttestationCommandBuilder},
	{"NewRefactorCommandBuilder", NewRefactorCommandBuilder},
	{"NewRefactorEditCommandBuilder", NewRefactorEditCommandBuilder},
	{"NewRefactorMoveCommandBuilder", NewRefactorMoveCommandBuilder},
	{"NewRefactorRenameCommandBuilder", NewRefactorRenameCommandBuilder},
	{"NewReportsForecastCommandBuilder", NewReportsForecastCommandBuilder},
	{"NewReportsRoiCommandBuilder", NewReportsRoiCommandBuilder},
	{"NewSkillCommandBuilder", NewSkillCommandBuilder},
	{"NewSkillEvalCommandBuilder", NewSkillEvalCommandBuilder},
	{"NewSkillSealCommandBuilder", NewSkillSealCommandBuilder},
	{"NewSkillVerifyCommandBuilder", NewSkillVerifyCommandBuilder},
	{"NewSteerHistoryCommandBuilder", NewSteerHistoryCommandBuilder},
	{"NewSteerResetCommandBuilder", NewSteerResetCommandBuilder},
	{"NewSteerStatusCommandBuilder", NewSteerStatusCommandBuilder},
	{"NewSwarmDispatchCommandBuilder", NewSwarmDispatchCommandBuilder},
	{"NewSyncAllCommandBuilder", NewSyncAllCommandBuilder},
	{"NewSyncHooksCommandBuilder", NewSyncHooksCommandBuilder},
	{"NewSyncSpecsCommandBuilder", NewSyncSpecsCommandBuilder},
	{"NewSystemDoctorCommandBuilder", NewSystemDoctorCommandBuilder},
	{"NewSystemHealthDigestCommandBuilder", NewSystemHealthDigestCommandBuilder},
	{"NewSystemHolonCommandBuilder", NewSystemHolonCommandBuilder},
	{"NewSystemHolonStatusCommandBuilder", NewSystemHolonStatusCommandBuilder},
	{"NewSystemMetricsLlmCommandBuilder", NewSystemMetricsLlmCommandBuilder},
	{"NewSystemOnboardRepoCommandBuilder", NewSystemOnboardRepoCommandBuilder},
	{"NewSystemPreCommitAttestationCommandBuilder", NewSystemPreCommitAttestationCommandBuilder},
	{"NewSystemReportsForecastCommandBuilder", NewSystemReportsForecastCommandBuilder},
	{"NewSystemSelfTestCommandBuilder", NewSystemSelfTestCommandBuilder},
	{"NewSystemSyncPackageReadmeIndexCommandBuilder", NewSystemSyncPackageReadmeIndexCommandBuilder},
	{"NewSystemTestDriveCommandBuilder", NewSystemTestDriveCommandBuilder},
	{"NewSystemUpgradeCommandBuilder", NewSystemUpgradeCommandBuilder},
	{"NewTestDriveCommandBuilder", NewTestDriveCommandBuilder},
	{"NewVectorCommandBuilder", NewVectorCommandBuilder},
	{"NewVectorEvaluateCommandBuilder", NewVectorEvaluateCommandBuilder},
	{"NewVectorListCommandBuilder", NewVectorListCommandBuilder},
	{"NewVectorSteerCommandBuilder", NewVectorSteerCommandBuilder},
}

func TestReleaseCommandBuilders_ExposeNameHelpAndUsage(t *testing.T) {
	if len(releaseCommandBuilders) != 153 {
		t.Fatalf("expected 153 builders missing from the generated inventory, got %d", len(releaseCommandBuilders))
	}
	seen := map[string]bool{}
	for _, tt := range releaseCommandBuilders {
		t.Run(tt.name, func(t *testing.T) {
			if seen[tt.name] {
				t.Fatalf("builder %s is listed twice", tt.name)
			}
			seen[tt.name] = true

			cmd := tt.fn()
			if cmd == nil {
				t.Fatalf("%s returned a nil command", tt.name)
			}
			if strings.TrimSpace(cmd.Name()) == "" {
				t.Errorf("%s produced a command without a name", tt.name)
			}
			if strings.TrimSpace(cmd.Short) == "" {
				t.Errorf("%s command %q has no short description", tt.name, cmd.Name())
			}
			if cmd.Flags() == nil {
				t.Errorf("%s command has no flag set", tt.name)
			}
			if strings.TrimSpace(cmd.Use) == "" || !strings.HasPrefix(cmd.Use, cmd.Name()) {
				t.Errorf("%s use line %q does not start with command name %q", tt.name, cmd.Use, cmd.Name())
			}

			var help bytes.Buffer
			cmd.SetOut(&help)
			cmd.SetErr(&help)
			if err := cmd.Help(); err != nil {
				t.Errorf("%s help failed: %v", tt.name, err)
			}
			if strings.TrimSpace(help.String()) == "" {
				t.Errorf("%s produced empty help output", tt.name)
			}
			if cmd.Long == "" && !strings.Contains(help.String(), cmd.Short) {
				t.Errorf("%s help output does not include its description %q:\n%s", tt.name, cmd.Short, help.String())
			}
		})
	}
}
