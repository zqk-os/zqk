package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewCoachCmd creates the coach command.
func NewCoachCmd() *cobra.Command {
	var updateTips bool
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewWorkflowCoachCommandBuilder(), &cobra.Command{
		Use:   "coach",
		Short: "Observer coach for generating dynamic workflow tips",
		Long:  "Acts as the real-time observer coach, generating dynamic tips by evaluating the system state.",
	})
	cli.RequireStorage(cmd, true)
	cli.BindAsyncProgress(cmd, cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		return runCoach(cmd, proc, updateTips)
	}))
	cmd.Flags().BoolVar(&updateTips, "update-tips", false, "Generate new tips and write to state cache")
	cli.AddCommonFlags(cmd)
	return cmd
}

func runCoach(cmd *cobra.Command, proc *cli.Processor, updateTips bool) error {
	projectRoot := proc.ResolvedProjectRoot()
	ctx, secCtx, store := proc.StorageTuple()
	if store == nil {
		return fmt.Errorf("coach storage unavailable")
	}
	kernelTips := collectCoachKernelTips(ctx, proc, secCtx, projectRoot)
	cachedTips := observerpkg.ReadCachedTips(projectRoot)
	if !updateTips {
		return cli.FormatOutput(cmd, map[string]any{"tips": observerpkg.MergeCoachTips(kernelTips, cachedTips)})
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	logging.Fluent(logger).Info("Generating dynamic observer tips").Log()

	systemStateSummary := buildCoachSystemSummary(ctx, proc, secCtx, projectRoot)
	llmClient := llm.NewClient(ctx, nil)
	llmTips, err := observerpkg.GenerateDynamicTips(ctx, llmClient, projectRoot, systemStateSummary)
	if err != nil {
		logging.Fluent(logger).Warn("LLM observer tips unavailable; using deterministic kernel tips").WithError(err).Log()
		llmTips = nil
	}
	tips := observerpkg.MergeCoachTips(kernelTips, llmTips)
	if len(tips) == 0 {
		tips = cachedTips
	}

	if err := observerpkg.WriteCachedTips(projectRoot, tips); err != nil {
		return err
	}
	logging.Fluent(logger).Info("Updated observer tips").Int("count", len(tips)).Log()
	return cli.FormatOutput(cmd, map[string]any{"tips": tips})
}

func collectCoachKernelTips(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, projectRoot string) []string {
	return observerpkg.CollectKernelConditionTips(observerpkg.KernelConditionInput{
		ProjectRoot:  projectRoot,
		Skills:       listCoachObjects(ctx, proc, secCtx, objects.KindAgentSkill),
		Goals:        listCoachObjects(ctx, proc, secCtx, objects.KindGoal),
		Milestones:   listCoachObjects(ctx, proc, secCtx, objects.KindMilestone),
		Requirements: listCoachObjects(ctx, proc, secCtx, objects.KindRequirement),
		Plans:        listCoachObjects(ctx, proc, secCtx, objects.KindPriorityPlan),
		BacklogItems: listCoachObjects(ctx, proc, secCtx, objects.KindBacklogItem),
	})
}

func listCoachObjects(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, kind string) []map[string]any {
	listRes, err := proc.Storage().List(ctx, secCtx, proc.StorageContext(), storage.ListFilter{Kind: kind})
	if err != nil || listRes == nil {
		return nil
	}
	return listRes.Objects
}

func buildCoachSystemSummary(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, projectRoot string) string {
	activePlans := listCoachObjectIDs(ctx, proc, secCtx, objects.KindPriorityPlan, []string{"active", "in_progress", "grooming"})
	activeSessions := listCoachObjectIDs(ctx, proc, secCtx, objects.KindConvergenceSession, []string{"active", "paused"})

	schedulerStatus := "inactive"
	schedPidFile := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerSubdir, "scheduler.pid")
	if _, err := fileutil.Stat(schedPidFile); err == nil {
		schedulerStatus = "active"
	}

	activePlansStr := "none"
	if len(activePlans) > 0 {
		activePlansStr = strings.Join(activePlans, ", ")
	}
	activeSessionsStr := "none"
	if len(activeSessions) > 0 {
		activeSessionsStr = strings.Join(activeSessions, ", ")
	}

	return fmt.Sprintf(
		"Active plans: %s. Scheduler status: %s. Convergence Session: %s. Swarm parallelism: moderate.",
		activePlansStr,
		schedulerStatus,
		activeSessionsStr,
	)
}

func listCoachObjectIDs(ctx context.Context, proc *cli.Processor, secCtx *pkgctx.SecurityContext, kind string, statuses []string) []string {
	listRes, err := proc.Storage().List(ctx, secCtx, proc.StorageContext(), storage.ListFilter{
		Kind: kind,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$in": statuses,
			},
		},
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus},
	})
	if err != nil || listRes == nil {
		return nil
	}

	allowed := make(map[string]struct{}, len(statuses))
	for _, s := range statuses {
		allowed[s] = struct{}{}
	}

	var ids []string
	for _, obj := range listRes.Objects {
		status := objects.GetString(obj, objects.FieldKeyStatus)
		if _, ok := allowed[status]; !ok {
			continue
		}
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
