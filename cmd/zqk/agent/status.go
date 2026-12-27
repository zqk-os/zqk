package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	noActiveWorkersLabel = "No active swarm workers"
	heartbeatSourceCAP   = "cap"
	heartbeatSourceTasks = "agent_tasks"
	policyHeartbeatOK    = "heartbeat_ok"
	policyHeartbeatStale = "heartbeat_stale"
	policyNoActivity     = "no_activity"
	policyStalledSwarm   = "stalled_swarm_alert"
)

// NewStatusCmd creates the agent status command
func NewStatusCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Visualize the active hive state and orchestration status",
		"Displays concurrent worker status, task routing paths, and policy compliance heartbeat.",
		"",
		"This provides real-time observability into the multi-agent orchestrator.",
	).
		AddExample("Show hive status", "%s agent status")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentStatusCommandBuilder(), &cobra.Command{
		RunE: runStatus,
	})

	return cli.FinalizeCommand(cmd, helpBuilder)
}

func runStatus(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx, sec, sp := procStorageTuple(proc)

		budget := goroutinelabels.DefaultBudget()
		if budget == nil {
			budget = goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 100})
			goroutinelabels.SetDefaultBudget(budget)
		}

		now := time.Now().UTC()
		activeAgents, latestModTime := collectActiveAgentTasks(ctx, sp, now)
		stalledPlans := collectStalledPlans(ctx, sp, activeAgents)

		policyCompliance, heartbeatSource, capStatus, err := resolveStatusPolicyCompliance(
			ctx, sec, sp, proc.ProjectRoot(), latestModTime, stalledPlans,
		)
		if err != nil {
			return err
		}

		activeCount := activeWorkerCount(activeAgents)
		maxTotal := budget.MaxTotal()
		budgetInfo := map[string]any{
			"total_capacity": maxTotal,
			"active_count":   activeCount,
			"available":      maxTotal - activeCount,
		}

		hiveState := map[string]any{
			"orchestrator_status": "online",
			"active_sub_agents":   activeAgents,
			"stalled_plans":       stalledPlans,
			"worker_budget":       budgetInfo,
			"policy_compliance":   policyCompliance,
			"heartbeat_source":    heartbeatSource,
		}
		if capStatus != nil && capStatus.Enabled {
			hiveState["cap_heartbeat_overdue"] = capStatus.HeartbeatOverdue
		}

		format := cli.GetFormat(cmd)
		if format == cli.FormatJSON || format == cli.FormatYAML {
			return cli.FormatOutput(cmd, hiveState)
		}
		return cli.WriteOutput(cmd, []byte(renderStatusText(hiveState, activeAgents, stalledPlans, activeCount, maxTotal)))
	})(cmd, args)
}

func collectActiveAgentTasks(ctx context.Context, sp storage.ObjectStorageProvider, now time.Time) ([]string, time.Time) {
	var activeAgents []string
	var latestModTime time.Time
	if sp != nil {
		result, err := sp.List(ctx, pkgctx.NewSystemSecurityContext(), &pkgctx.StorageContext{}, storage.ListFilter{
			Kind: objects.KindAgentTask,
			Filters: map[string]any{
				objects.FieldKeyStatus: map[string]any{"$in": []string{
					objects.ObjectStatusInProgress,
					objects.ObjectStatusPendingVerification,
					objects.ObjectStatusExecuting,
					"routed",
				}},
			},
		})
		if err == nil && result != nil {
			for _, obj := range result.Objects {
				title, _ := obj[objects.FieldKeyTitle].(string)
				status, _ := obj[objects.FieldKeyStatus].(string)
				id, _ := obj[objects.FieldKeyID].(string)
				updatedAtStr, _ := obj[objects.FieldKeyUpdatedAt].(string)
				modTime, hasModTime := parseCAPStatusTimestamp(updatedAtStr)
				if isStalePendingVerification(status, modTime, now) {
					continue
				}
				activeAgents = append(activeAgents, fmt.Sprintf("%s [%s] - %s", id, status, title))
				if hasModTime && !modTime.IsZero() && modTime.After(latestModTime) {
					latestModTime = modTime
				}
			}
		}
	}
	if len(activeAgents) == 0 {
		activeAgents = []string{noActiveWorkersLabel}
	}
	return activeAgents, latestModTime
}

func collectStalledPlans(ctx context.Context, sp storage.ObjectStorageProvider, activeAgents []string) []string {
	if sp == nil || activeWorkerCount(activeAgents) > 0 {
		return nil
	}
	planRes, err := sp.List(ctx, pkgctx.NewSystemSecurityContext(), &pkgctx.StorageContext{}, storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		},
	})
	if err != nil || planRes == nil {
		return nil
	}
	stalledPlans := make([]string, 0, len(planRes.Objects))
	for _, obj := range planRes.Objects {
		pTitle, _ := obj[objects.FieldKeyTitle].(string)
		pID, _ := obj[objects.FieldKeyID].(string)
		stalledPlans = append(stalledPlans, fmt.Sprintf("%s (%s) - 0 active workers (resume: %s)", pID, pTitle, paths.CLIUsage("agent", "orchestrate", pID)))
	}
	return stalledPlans
}

func resolveStatusPolicyCompliance(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	latestModTime time.Time,
	stalledPlans []string,
) (policyCompliance, heartbeatSource string, capStatus *capStatusPayload, err error) {
	heartbeatSource = heartbeatSourceTasks
	policyCompliance = HeartbeatComplianceFromModTime(latestModTime)
	if strings.TrimSpace(projectRoot) != "" {
		payload, capErr := buildCAPStatusPayload(ctx, sec, sp, projectRoot)
		if capErr != nil {
			return "", "", nil, capErr
		}
		capStatus = &payload
		if payload.Enabled {
			policyCompliance = HeartbeatComplianceFromCAPStatus(payload)
			heartbeatSource = heartbeatSourceCAP
		}
	}
	if len(stalledPlans) > 0 {
		policyCompliance = policyStalledSwarm
	}
	return policyCompliance, heartbeatSource, capStatus, nil
}

func activeWorkerCount(activeAgents []string) int {
	if len(activeAgents) == 0 || activeAgents[0] == noActiveWorkersLabel {
		return 0
	}
	return len(activeAgents)
}

func renderStatusText(hiveState map[string]any, activeAgents, stalledPlans []string, activeCount, maxTotal int) string {
	var out strings.Builder
	out.WriteString("ZQK Orchestrated Hive Status\n")
	out.WriteString("============================\n\n")
	fmt.Fprintf(&out, "Orchestrator: %s\n", hiveState["orchestrator_status"])
	fmt.Fprintf(&out, "Policy Compliance: %s\n", hiveState["policy_compliance"])
	out.WriteString("\nWorker Resource Budget:\n")
	fmt.Fprintf(&out, "  Active Workers: %d / %d\n", activeCount, maxTotal)
	fmt.Fprintf(&out, "  Available:      %d\n", maxTotal-activeCount)
	out.WriteString("\nActive Sub-Agents/Tasks:\n")
	for _, agent := range activeAgents {
		fmt.Fprintf(&out, "  - %s\n", agent)
	}
	if len(stalledPlans) > 0 {
		out.WriteString("\n" + strutil.GlyphWarning + "  Stalled In-Progress Plans (0 active workers):\n")
		for _, sp := range stalledPlans {
			fmt.Fprintf(&out, "  - %s\n", sp)
		}
	}
	return out.String()
}

func isStalePendingVerification(status string, modTime, now time.Time) bool {
	if strings.TrimSpace(status) != objects.ObjectStatusPendingVerification {
		return false
	}
	if modTime.IsZero() {
		return true
	}
	return !now.Before(modTime.Add(capHeartbeatStaleThreshold))
}

func hasCAPHeartbeatTimestamp(lastHeartbeat any) bool {
	hbMap, ok := lastHeartbeat.(map[string]any)
	if !ok {
		return false
	}
	tsRaw, _ := hbMap["timestamp"].(string)
	_, ok = parseCAPStatusTimestamp(tsRaw)
	return ok
}

// HeartbeatComplianceFromCAPStatus maps `zqk agent cap status` telemetry to policy compliance text.
// Returns "" when the CAP loop is disabled so callers fall back to agent-task update recency.
func HeartbeatComplianceFromCAPStatus(capStatus capStatusPayload) string {
	if !capStatus.Enabled {
		return ""
	}
	if capStatus.HeartbeatOverdue {
		return policyHeartbeatStale
	}
	if hasCAPHeartbeatTimestamp(capStatus.LastHeartbeat) {
		return policyHeartbeatOK
	}
	if capStatus.HeartbeatStale {
		return policyHeartbeatStale
	}
	return policyNoActivity
}

// HeartbeatComplianceFromModTime maps the latest agent_task updated_at to policy compliance text.
func HeartbeatComplianceFromModTime(latestModTime time.Time) string {
	if latestModTime.IsZero() {
		return policyNoActivity
	}
	if time.Since(latestModTime) < capHeartbeatStaleThreshold {
		return policyHeartbeatOK
	}
	return policyHeartbeatStale
}
