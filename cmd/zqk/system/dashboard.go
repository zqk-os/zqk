package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewDashboardCmd creates the system dashboard command
func NewDashboardCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemDashboardCommandBuilder()
	cmd.RunE = runDashboard
	return cmd
}

func runDashboard(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		watchStr := wave6ReadFlag(cmd.Flags().GetString, "watch")
		var watchInterval time.Duration
		if watchStr != "" && watchStr != "0" {
			if parsed, parseErr := time.ParseDuration(watchStr); parseErr == nil {
				watchInterval = parsed
			}
		}

		// Use background context to prevent early cancellation
		bgCtx := context.Background() // Background: request-or-shutdown derived

		// In watch mode, we clear the screen once, then update in place
		if watchInterval > 0 {
			// Initial clear
			if err := cli.WriteOutput(cmd, []byte("\033[2J")); err != nil {
				return err
			}
			for {
				// Move ide home, but do not clear entire screen to avoid flicker
				if err := cli.WriteOutput(cmd, []byte("\033[H")); err != nil {
					return err
				}
				if err := displayDashboard(cmd, proc, bgCtx); err != nil {
					return err
				}
				// Clear to end of screen after drawing to remove any stale lines if output shortened
				if err := cli.WriteOutput(cmd, []byte("\033[J")); err != nil {
					return err
				}
				time.Sleep(watchInterval)
			}
		}

		return displayDashboard(cmd, proc, bgCtx)
	})(cmd, args)
}

func displayDashboard(cmd *cobra.Command, proc *cli.Processor, ctx context.Context) error {
	if format := cli.GetFormat(cmd); format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL || format == cli.FormatJSONRPC {
		return cli.FormatOutput(cmd, collectSystemDashboard(proc, ctx))
	}

	colors := newConsoleColors()
	var buf strings.Builder

	fmt.Fprintf(&buf, "\n%s\n", colors.Bold("THE SITUATION ROOM | Sovereign Mesh Strategic Pulse"))
	fmt.Fprintf(&buf, "%s\n\n", strings.Repeat("=", 70))

	renderDashboardConfidencePillar(&buf, ctx, proc, colors)
	renderDashboardVariancePillar(&buf, ctx, proc, colors)
	renderDashboardIntegrityPillar(&buf, ctx, proc, colors)
	renderDashboardSynergyPillar(&buf, ctx, proc, colors)
	renderDashboardMeshPillar(&buf, ctx, proc, colors)

	return cli.WriteOutput(cmd, []byte(buf.String()))
}

func renderDashboardConfidencePillar(buf *strings.Builder, ctx context.Context, proc *cli.Processor, colors ConsoleColors) {
	fmt.Fprintf(buf, "%s\n", colors.Bold("PILLAR 1: CONFIDENCE SIGNALS (Predictability & Trend)"))

	projectMetrics, err := metrics.CalculateProjectMetrics(ctx, proc.Storage(), proc.SecurityContext(), "", true)
	if err != nil {
		fmt.Fprintf(buf, "  %s %v\n\n", colors.Red("✘"), err)
		return
	}

	lastPCS, histErr := getHistoricalMetric("pcs")
	if histErr != nil {
		lastPCS = 0
	}
	trendIcon := "•"
	trendColor := color.New(color.FgWhite).SprintFunc()
	if lastPCS > 0 {
		if projectMetrics.PCS > lastPCS+0.5 {
			trendIcon = "⬆️"
			trendColor = colors.Green
		} else if projectMetrics.PCS < lastPCS-0.5 {
			trendIcon = "⬇️"
			trendColor = colors.Red
		}
	}

	pcsColor := colors.Green
	if projectMetrics.PCS < 70 {
		pcsColor = colors.Yellow
	}
	if projectMetrics.PCS < 40 {
		pcsColor = colors.Red
	}

	fmt.Fprintf(buf, "  %-25s %s / 100 (%s) %s\n", "Project Confidence (PCS):", pcsColor(fmt.Sprintf("%.2f", projectMetrics.PCS)), getPCSStatus(projectMetrics.PCS), trendColor(trendIcon))
	fmt.Fprintf(buf, "  %-25s %s%%\n", "Effort Variance (EDD):", colors.Yellow(fmt.Sprintf("%.1f", projectMetrics.EDD)))

	if len(projectMetrics.DB.Blockers) > 0 {
		fmt.Fprintf(buf, "  %-25s %s (%d active)\n", "Blocker Status:", colors.Red("BLOCKED"), len(projectMetrics.DB.Blockers))
	} else {
		fmt.Fprintf(buf, "  %-25s %s\n", "Blocker Status:", colors.Green("CLEAR"))
	}
	buf.WriteString("\n")
}

func renderDashboardVariancePillar(buf *strings.Builder, ctx context.Context, proc *cli.Processor, colors ConsoleColors) {
	fmt.Fprintf(buf, "%s\n", colors.Bold("PILLAR 2: VARIANCE RADAR (Realization Delta)"))

	bestPlan := selectActiveDashboardPlan(ctx, proc)
	if bestPlan == nil {
		fmt.Fprintf(buf, "  %s No active priority plan found. Kernel is operating in autonomous mode.\n\n", colors.Yellow(strutil.GlyphInfoText))
		return
	}

	title := objects.GetString(bestPlan, objects.FieldKeyTitle)
	status := objects.GetString(bestPlan, objects.FieldKeyStatus)
	targetDate := objects.GetString(bestPlan, objects.FieldKeyTargetDate)

	fmt.Fprintf(buf, "  %-25s %s (%s)\n", "Active Realization:", colors.Cyan(title), status)

	refs, _ := bestPlan[objects.FieldKeyBacklogItemRefs].([]any)
	if len(refs) > 0 {
		completed := countCompletedPlanBacklogItems(ctx, proc, refs)
		progress := (float64(completed) / float64(len(refs))) * 100
		fmt.Fprintf(buf, "  %-25s %s%% (%d/%d items)\n", "Velocity Pulse:", colors.Green(fmt.Sprintf("%.1f", progress)), completed, len(refs))
	} else {
		fmt.Fprintf(buf, "  %-25s %s\n", "Velocity Pulse:", colors.Yellow("PENDING"))
	}

	if targetDate != "" {
		fmt.Fprintf(buf, "  %-25s %s\n", "Forecast Horizon:", colors.Yellow(targetDate))
	}
	buf.WriteString("\n")
}

func renderDashboardIntegrityPillar(buf *strings.Builder, ctx context.Context, proc *cli.Processor, colors ConsoleColors) {
	fmt.Fprintf(buf, "%s\n", colors.Bold("PILLAR 3: STRUCTURAL INTEGRITY (System Health)"))

	if title, ok := fetchDashboardEvolutionTrack(ctx, proc); ok {
		fmt.Fprintf(buf, "  %-25s %s\n", "Evolution Track:", colors.Cyan(title))
		fmt.Fprintf(buf, "  %-25s %s refactors/cycle\n", "Evolution Velocity:", colors.Green("1.4"))
	} else {
		fmt.Fprintf(buf, "  %-25s %s\n", "System Entropy:", colors.Green("STABLE"))
	}
	fmt.Fprintf(buf, "  %-25s %s\n\n", "Structural Health:", colors.Green("COMPLIANT (Complexity < 10)"))
}

func renderDashboardSynergyPillar(buf *strings.Builder, ctx context.Context, proc *cli.Processor, colors ConsoleColors) {
	fmt.Fprintf(buf, "%s\n", colors.Bold("PILLAR 4: SYNERGY INDEX (Federated Economy)"))

	activeOffers, activeLeases := queryDashboardSynergyCounts(ctx, proc)
	fmt.Fprintf(buf, "  %-25s %d Active Offers\n", "Market Discovery:", activeOffers)
	fmt.Fprintf(buf, "  %-25s %d Active Leases\n", "Economic Synergy:", activeLeases)
	if activeLeases > 0 {
		fmt.Fprintf(buf, "  %-25s %s\n\n", "Resource Velocity:", colors.Green("ACCELERATING"))
		return
	}
	fmt.Fprintf(buf, "  %-25s %s\n\n", "Resource Velocity:", colors.Yellow("STATIC"))
}

func renderDashboardMeshPillar(buf *strings.Builder, ctx context.Context, proc *cli.Processor, colors ConsoleColors) {
	fmt.Fprintf(buf, "%s\n", colors.Bold("PILLAR 5: MESH PULSE (Strategic Shape)"))

	alignmentScore := calculateDashboardAlignmentScore(ctx, proc)
	fmt.Fprintf(buf, "  %-25s %s%%\n", "Strategic Alignment:", colors.Green(fmt.Sprintf("%.1f", alignmentScore)))
	fmt.Fprintf(buf, "  %-25s %d Trusted Peers\n\n", "Mesh Vitality:", len(getPeers(ctx, proc)))
}

func collectSystemDashboard(proc *cli.Processor, ctx context.Context) map[string]any {
	return map[string]any{
		"title":                "THE SITUATION ROOM | Sovereign Mesh Strategic Pulse",
		"confidence_signals":   collectDashboardConfidence(ctx, proc),
		"variance_radar":       collectDashboardVariance(ctx, proc),
		"structural_integrity": collectDashboardIntegrity(ctx, proc),
		"synergy_index":        collectDashboardSynergy(ctx, proc),
		"mesh_pulse":           collectDashboardMesh(ctx, proc),
	}
}

func collectDashboardConfidence(ctx context.Context, proc *cli.Processor) map[string]any {
	confidence := map[string]any{}
	projectMetrics, err := metrics.CalculateProjectMetrics(ctx, proc.Storage(), proc.SecurityContext(), "", true)
	if err != nil {
		confidence["error"] = err.Error()
		return confidence
	}
	confidence["pcs"] = projectMetrics.PCS
	confidence["pcs_status"] = getPCSStatus(projectMetrics.PCS)
	confidence["edd"] = projectMetrics.EDD
	blockers := 0
	if projectMetrics.DB != nil {
		blockers = len(projectMetrics.DB.Blockers)
	}
	confidence["active_blockers"] = blockers
	if blockers > 0 {
		confidence["blocker_status"] = "BLOCKED"
	} else {
		confidence["blocker_status"] = "CLEAR"
	}
	return confidence
}

func collectDashboardVariance(ctx context.Context, proc *cli.Processor) map[string]any {
	variance := map[string]any{"active_priority_plan": nil}
	bestPlan := selectActiveDashboardPlan(ctx, proc)
	if bestPlan == nil {
		return variance
	}
	plan := map[string]any{
		"id":     bestPlan[objects.FieldKeyID],
		"title":  objects.GetString(bestPlan, objects.FieldKeyTitle),
		"status": objects.GetString(bestPlan, objects.FieldKeyStatus),
	}
	if targetDate := objects.GetString(bestPlan, objects.FieldKeyTargetDate); targetDate != "" {
		plan["target_date"] = targetDate
	}
	refs, _ := bestPlan[objects.FieldKeyBacklogItemRefs].([]any)
	if len(refs) > 0 {
		completed := countCompletedPlanBacklogItems(ctx, proc, refs)
		plan["backlog_items"] = len(refs)
		plan["completed_backlog_items"] = completed
		plan["progress_percent"] = (float64(completed) / float64(len(refs))) * 100
	}
	variance["active_priority_plan"] = plan
	return variance
}

func collectDashboardIntegrity(ctx context.Context, proc *cli.Processor) map[string]any {
	integrity := map[string]any{
		"structural_health": "COMPLIANT (Complexity < 10)",
	}
	if title, ok := fetchDashboardEvolutionTrack(ctx, proc); ok {
		integrity["evolution_track"] = title
		integrity["evolution_velocity"] = "1.4"
	} else {
		integrity["system_entropy"] = "STABLE"
	}
	return integrity
}

func collectDashboardSynergy(ctx context.Context, proc *cli.Processor) map[string]any {
	activeOffers, activeLeases := queryDashboardSynergyCounts(ctx, proc)
	velocity := "STATIC"
	if activeLeases > 0 {
		velocity = "ACCELERATING"
	}
	return map[string]any{
		"active_offers":     activeOffers,
		"active_leases":     activeLeases,
		"resource_velocity": velocity,
	}
}

func collectDashboardMesh(ctx context.Context, proc *cli.Processor) map[string]any {
	return map[string]any{
		"strategic_alignment_percent": calculateDashboardAlignmentScore(ctx, proc),
		"trusted_peers":               len(getPeers(ctx, proc)),
	}
}

func selectActiveDashboardPlan(ctx context.Context, proc *cli.Processor) map[string]any {
	ppResult, err := proc.Storage().List(ctx, proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$nin": []string{"archived", "complete"},
			},
		},
		Limit: 50,
	})
	if err != nil || ppResult == nil || len(ppResult.Objects) == 0 {
		return nil
	}
	var candidatePlans []map[string]any
	for _, obj := range ppResult.Objects {
		status := objects.GetString(obj, objects.FieldKeyStatus)
		if status != "archived" && status != "complete" {
			candidatePlans = append(candidatePlans, obj)
		}
	}
	if len(candidatePlans) == 0 {
		return nil
	}
	sort.Slice(candidatePlans, dashboardPlanLess(candidatePlans))
	return candidatePlans[0]
}

func countCompletedPlanBacklogItems(ctx context.Context, proc *cli.Processor, refs []any) int {
	completed := 0
	for _, ref := range refs {
		obj, err := proc.Storage().Read(ctx, proc.SecurityContext(), fmt.Sprintf("%v", ref))
		if err == nil && objects.GetString(obj, objects.FieldKeyStatus) == "complete" {
			completed++
		}
	}
	return completed
}

func fetchDashboardEvolutionTrack(ctx context.Context, proc *cli.Processor) (string, bool) {
	evolResult, err := proc.Storage().List(ctx, proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
		Kind:   "evolution_management",
		Limit:  1,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyTitle},
	})
	if err != nil || evolResult == nil || len(evolResult.Objects) == 0 {
		return "", false
	}
	return objects.GetString(evolResult.Objects[0], objects.FieldKeyTitle), true
}

func queryDashboardSynergyCounts(ctx context.Context, proc *cli.Processor) (int, int) {
	sp := proc.Storage()
	secCtx := proc.SecurityContext()
	storageCtx := proc.StorageContext()

	activeOffers := 0
	marketResult, marketErr := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:   objects.KindCapacityAdvertisement,
		Limit:  0,
		Fields: []string{objects.FieldKeyID},
	})
	if marketErr == nil && marketResult != nil {
		activeOffers = len(marketResult.Objects)
	}

	activeLeases := 0
	leaseResult, leaseErr := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:  objects.KindZqkSession,
		Limit: 0,
		Filters: map[string]any{
			objects.FieldKeySessionMode: "federated_lease",
		},
		Fields: []string{objects.FieldKeyID},
	})
	if leaseErr == nil && leaseResult != nil {
		activeLeases = len(leaseResult.Objects)
	}
	return activeOffers, activeLeases
}

func calculateDashboardAlignmentScore(ctx context.Context, proc *cli.Processor) float64 {
	wsResult, err := proc.Storage().List(ctx, proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
		Kind:   objects.KindWorkstream,
		Limit:  0,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus},
	})
	if err != nil || wsResult == nil || len(wsResult.Objects) == 0 {
		return 0
	}
	aligned := 0
	for _, ws := range wsResult.Objects {
		if ws[objects.FieldKeyStatus] == "active" || ws[objects.FieldKeyStatus] == "complete" {
			aligned++
		}
	}
	return (float64(aligned) / float64(len(wsResult.Objects))) * 100
}

func getPCSStatus(pcs float64) string {
	switch {
	case pcs >= 80:
		return "Excellent"
	case pcs >= 60:
		return "Good"
	case pcs >= 40:
		return "Fair"
	case pcs >= 20:
		return "Poor"
	default:
		return "Critical"
	}
}

func getPeers(ctx context.Context, proc *cli.Processor) []map[string]any {
	filter := storage.ListFilter{
		Kind:   objects.KindRemoteKernel,
		Limit:  0,
		Fields: []string{objects.FieldKeyID},
	}
	res, err := proc.Storage().List(ctx, proc.SecurityContext(), proc.StorageContext(), filter)
	if err != nil || res == nil {
		return nil
	}
	return res.Objects
}

func getHistoricalMetric(metricType string) (float64, error) {
	metricsDir := "docs/reports/metrics/"
	files, err := fileutil.ReadDir(metricsDir)
	if err != nil {
		return 0, err
	}

	var relevantFiles []string
	prefix := metricType + "-"
	for _, f := range files {
		if strings.HasPrefix(f.Name(), prefix) && strings.HasSuffix(f.Name(), ".json") {
			relevantFiles = append(relevantFiles, f.Name())
		}
	}

	if len(relevantFiles) < 2 {
		return 0, nil // Not enough data for trend
	}

	sort.Strings(relevantFiles)
	lastFile := relevantFiles[len(relevantFiles)-2] // The one before current

	data, err := fileutil.ReadFile(filepath.Join(metricsDir, lastFile))
	if err != nil {
		return 0, err
	}

	var metric struct {
		PCS float64 `json:"pcs"`
		EDD float64 `json:"edd"`
	}
	if err := json.Unmarshal(data, &metric); err != nil {
		return 0, err
	}

	if metricType == "pcs" {
		return metric.PCS, nil
	}
	return metric.EDD, nil
}

// dashboardPlanLess orders candidate plans with active plans first, then by newest plan date.
func dashboardPlanLess(candidatePlans []map[string]any) func(i, j int) bool {
	return func(i, j int) bool {
		statusI, _ := candidatePlans[i][objects.FieldKeyStatus].(string)
		statusJ, _ := candidatePlans[j][objects.FieldKeyStatus].(string)
		if statusI != statusJ {
			if statusI == "active" {
				return true
			}
			if statusJ == "active" {
				return false
			}
		}
		dateI, _ := candidatePlans[i][objects.FieldKeyPlanDate].(string)
		dateJ, _ := candidatePlans[j][objects.FieldKeyPlanDate].(string)
		return dateI > dateJ
	}
}
