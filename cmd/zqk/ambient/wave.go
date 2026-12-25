package ambient

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func newWaveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAmbientWaveCommandBuilder()
	cmd.RunE = runWave
	return cmd
}

func runWave(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		root := proc.ProjectRoot()

		cmdErrs, schStuck, audCount := gatherWaveStorageMetrics(proc)
		amb := whatsnext.LoadKernelAmbience(root)
		logClusters := whatsnext.ParseHumanLogClusters(root)

		ioTel, err := resourcehygiene.InspectIOResources(ctx, root)
		if err != nil {
			logging.LogSwallowedError(err)
		}

		actions := rankWaveActions(amb, logClusters, ioTel, schStuck, cmdErrs)
		highFail, slow, timeouts, churn := collectWaveAnalyzerCounts(root)

		rollup := whatsnext.MetricsRollupSnapshot{
			CommandErrors:           cmdErrs,
			SchedulerStuckCount:     schStuck,
			AuditEventsCount:        audCount,
			GhostRefCount:           amb.GhostRefCount,
			SystemCheckIssues:       amb.TotalIssues,
			NextAdminAction:         actions[0],
			RankedActions:           actions,
			MeasuredAt:              time.Now().UTC().Format(time.RFC3339),
			HighFailureRateCommands: highFail,
			SlowCommands:            slow,
			FrequentTimeouts:        timeouts,
			ChurnIndicators:         churn,
			TestBundleEvidence:      "non-metric",
			TopErrorClusters:        logClusters.Errors,
			TopWarnClusters:         logClusters.Warns,
			IOResourceTelemetry:     ioTel,
		}

		persistAndPublishWaveRollup(root, rollup)

		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusSuccess,
			"rollup":               rollup,
		})
	})(cmd, args)
}

func gatherWaveStorageMetrics(proc *cli.Processor) (cmdErrs, schStuck, audCount int) {
	ctx := proc.OperationContext()
	secCtx := proc.SecurityContext()
	storageCtx := proc.StorageContext()
	sp := proc.Storage()

	if cmdRes, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:   "command_metric",
		Fields: []string{objects.FieldKeyID, objects.FieldKeyFailureCount},
	}); err != nil {
		logging.LogSwallowedError(err)
	} else if cmdRes != nil {
		for _, obj := range cmdRes.Objects {
			cmdErrs += extractFailureCount(obj)
		}
	}

	if schRes, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:   "scheduler_health_metric",
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus},
	}); err != nil {
		logging.LogSwallowedError(err)
	} else if schRes != nil {
		for _, obj := range schRes.Objects {
			st := objects.GetString(obj, objects.FieldKeyStatus)
			if strings.EqualFold(st, "error") || strings.EqualFold(st, "stuck") {
				schStuck++
			}
		}
	}

	if audRes, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:   "audit_aggregation_metric",
		Fields: []string{objects.FieldKeyID},
	}); err != nil {
		logging.LogSwallowedError(err)
	} else if audRes != nil {
		audCount = len(audRes.Objects)
	}

	return cmdErrs, schStuck, audCount
}

func extractFailureCount(obj map[string]any) int {
	switch v := obj[objects.FieldKeyFailureCount].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func rankWaveActions(
	amb whatsnext.KernelAmbience,
	logClusters whatsnext.HumanLogClusters,
	ioTel *resourcehygiene.IOResourceTelemetry,
	schStuck, cmdErrs int,
) []string {
	var actions []string
	if amb.GhostRefCount > 0 {
		actions = append(actions, fmt.Sprintf("heal-dangling: %d GhostRefs detected", amb.GhostRefCount))
	}
	if amb.BlockingIssues > 0 {
		actions = append(actions, fmt.Sprintf("triage-system-check: %d blocking issues", amb.BlockingIssues))
	}
	actions = append(actions, whatsnext.RankedHumanLogActions(logClusters)...)
	if ioTel != nil && (ioTel.StaleLocksCount > 0 || ioTel.OrphanedTempCount > 0) {
		actions = append(actions, fmt.Sprintf("hygiene: reap %d stale lock(s), %d orphaned temp file(s)", ioTel.StaleLocksCount, ioTel.OrphanedTempCount))
	}
	if ioTel != nil && ioTel.MaxFileDescriptors > 0 && ioTel.OpenFileDescriptors > ioTel.MaxFileDescriptors*8/10 {
		actions = append(actions, fmt.Sprintf("triage-resources: %d open FDs (>80%% of limit %d)", ioTel.OpenFileDescriptors, ioTel.MaxFileDescriptors))
	}
	if schStuck > 0 {
		actions = append(actions, fmt.Sprintf("triage-scheduler: %d stuck queues", schStuck))
	}
	if cmdErrs > 0 {
		actions = append(actions, fmt.Sprintf("triage-commands: %d command failures", cmdErrs))
	}
	if len(actions) == 0 {
		actions = append(actions, "monitor: kernel healthy")
	}
	return actions
}

func collectWaveAnalyzerCounts(root string) (highFail, slow, timeouts, churn int) {
	metricsPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	store, err := clipkg.NewFileMetricsStore(metricsPath)
	if err != nil {
		return 0, 0, 0, 0
	}
	analyzer := clipkg.NewMetricsAnalyzer(store)
	if analyzer == nil {
		return 0, 0, 0, 0
	}
	analysis, err := analyzer.Analyze()
	if err != nil || analysis == nil {
		return 0, 0, 0, 0
	}
	return len(analysis.HighFailureRateCommands), len(analysis.SlowCommands), len(analysis.FrequentTimeouts), len(analysis.ChurnIndicators)
}

func persistAndPublishWaveRollup(root string, rollup whatsnext.MetricsRollupSnapshot) {
	rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient", "metrics-rollup.json")
	if err := fileutil.MkdirAll(filepath.Dir(rollupPath), paths.DirPerm755); err != nil {
		logging.LogSwallowedError(err)
	}
	if b, err := json.MarshalIndent(rollup, "", "  "); err == nil {
		if writeErr := fileutil.WriteFile(rollupPath, b, paths.FilePerm644); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}

	summary := fmt.Sprintf("Overnight Metrics Wave: %s | CmdErrs:%d SchStuck:%d Audits:%d Ghost:%d",
		rollup.NextAdminAction, rollup.CommandErrors, rollup.SchedulerStuckCount, rollup.AuditEventsCount, rollup.GhostRefCount)
	if _, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     summary,
		AgentID:     "kernel-ambient-wave",
		PersonaRef:  objects.ConstPersonaDefaultAgent,
		Sender:      agentfeed.FeedSenderMeshStatus,
		EventType:   agentfeed.FeedEventTypeMeshStatus,
		SelfACK:     true,
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}
