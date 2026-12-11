package reports

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	pkgreports "github.com/zqk-os/zqk/pkg/reports"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagForecastPlan        = "plan"
	flagForecastMilestone   = "milestone"
	flagForecastRemaining   = "remaining"
	flagForecastGrowth      = "growth"
	flagForecastPeriod      = "period"
	flagForecastUnit        = "unit"
	flagForecastCSV         = "csv"
	flagForecastSimulations = "simulations"
	flagForecastSeed        = "seed"
	flagForecastMinSamples  = "min-samples"
)

// NewForecastCmd creates the "reports forecast" command for Monte Carlo delivery forecasting.
func NewForecastCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Throughput-based delivery forecast (Monte Carlo)",
		"Forecast completion periods using deterministic Monte Carlo simulation over",
		"historical per-period throughput of completed work items or a supplied CSV.",
		"",
		"Specify exactly one remaining scope source:",
		"  --plan <PRI-ID>       Count non-terminal backlog items linked to a priority plan",
		"  --milestone <MIL-ID>  Count non-terminal backlog items linked to a milestone",
		"  --remaining <N>       Explicit remaining unit count",
		"",
		"Throughput history defaults to completed kernel objects (backlog_item or plan)",
		"bucketed by --period (day, week, sprint), or loaded via --csv <path>.",
	).
		AddExample("Forecast a priority plan using kernel throughput history", "%s reports forecast --plan PRI-001").
		AddExample("Forecast a milestone with 20% scope growth", "%s reports forecast --milestone MIL-001 --growth 1.2").
		AddExample("Forecast explicit remaining items from CSV as JSON", "%s reports forecast --remaining 25 --csv throughput.csv --format json")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewReportsForecastCommandBuilder(), &cobra.Command{
		Use:  "forecast",
		Args: cobra.NoArgs,
		Annotations: map[string]string{
			"mcp.permissions": "read:objects",
		},
	})
	helpBuilder.ApplyToCommand(cmd)
	cli.BindAsyncProgress(cmd, runForecast)

	cmd.Flags().String(flagForecastPlan, "", "Priority plan ID (PRI-...) to count remaining backlog items from")
	cmd.Flags().String(flagForecastMilestone, "", "Milestone ID (MIL-...) to count remaining backlog items from")
	cmd.Flags().Int(flagForecastRemaining, -1, "Explicit remaining work unit count (>= 0)")
	cmd.Flags().Float64(flagForecastGrowth, pkgreports.DefaultForecastGrowth, "Scope growth multiplier (> 0, e.g. 1.2 for +20% scope)")
	cmd.Flags().String(flagForecastPeriod, string(pkgreports.DefaultForecastPeriod), "Throughput period: day | week | sprint")
	cmd.Flags().String(flagForecastUnit, string(pkgreports.DefaultForecastUnit), "Kernel throughput unit: backlog_item | plan")
	cmd.Flags().String(flagForecastCSV, "", "Path to CSV file with historical throughput samples (count or period,count)")
	cmd.Flags().Int(flagForecastSimulations, pkgreports.DefaultForecastSimulations, "Number of Monte Carlo simulation runs")
	cmd.Flags().Int64(flagForecastSeed, pkgreports.DefaultForecastSeed, "Deterministic PRNG seed")
	cmd.Flags().Int(flagForecastMinSamples, pkgreports.DefaultForecastMinSamples, "Minimum sample count before forecast is non-provisional")
	cli.AddCommonFlags(cmd)

	return cmd
}

type forecastFlags struct {
	planID       string
	milestoneID  string
	remaining    int
	remainingSet bool
	growth       float64
	period       pkgreports.ForecastPeriod
	unit         pkgreports.ForecastUnit
	csvPath      string
	simulations  int
	seed         int64
	minSamples   int
}

func parseForecastFlags(cmd *cobra.Command) (forecastFlags, error) {
	planID, _ := cmd.Flags().GetString(flagForecastPlan)
	milestoneID, _ := cmd.Flags().GetString(flagForecastMilestone)
	remaining, _ := cmd.Flags().GetInt(flagForecastRemaining)
	remainingSet := cmd.Flags().Changed(flagForecastRemaining) || remaining >= 0
	growth, _ := cmd.Flags().GetFloat64(flagForecastGrowth)
	periodRaw, _ := cmd.Flags().GetString(flagForecastPeriod)
	unitRaw, _ := cmd.Flags().GetString(flagForecastUnit)
	csvPath, _ := cmd.Flags().GetString(flagForecastCSV)
	simulations, _ := cmd.Flags().GetInt(flagForecastSimulations)
	seed, _ := cmd.Flags().GetInt64(flagForecastSeed)
	minSamples, _ := cmd.Flags().GetInt(flagForecastMinSamples)

	planID = strings.TrimSpace(planID)
	milestoneID = strings.TrimSpace(milestoneID)
	csvPath = strings.TrimSpace(csvPath)

	scopeCount := 0
	if planID != "" {
		scopeCount++
	}
	if milestoneID != "" {
		scopeCount++
	}
	if remainingSet {
		scopeCount++
	}
	if scopeCount == 0 {
		return forecastFlags{}, errfmt.Errorf("specify exactly one scope source: --plan <PRI-ID>, --milestone <MIL-ID>, or --remaining <N>")
	}
	if scopeCount > 1 {
		return forecastFlags{}, errfmt.Errorf("--plan, --milestone, and --remaining are mutually exclusive; specify only one")
	}
	if remainingSet && remaining < 0 {
		return forecastFlags{}, errfmt.Errorf("--remaining must be >= 0 (got %d)", remaining)
	}

	period, err := pkgreports.ParseForecastPeriod(periodRaw)
	if err != nil {
		return forecastFlags{}, err
	}
	unit, err := pkgreports.ParseForecastUnit(unitRaw)
	if err != nil {
		return forecastFlags{}, err
	}

	return forecastFlags{
		planID:       planID,
		milestoneID:  milestoneID,
		remaining:    remaining,
		remainingSet: remainingSet,
		growth:       growth,
		period:       period,
		unit:         unit,
		csvPath:      csvPath,
		simulations:  simulations,
		seed:         seed,
		minSamples:   minSamples,
	}, nil
}

func runForecast(cmd *cobra.Command, _ []string) error {
	f, err := parseForecastFlags(cmd)
	if err != nil {
		return err
	}

	needsStorage := f.planID != "" || f.milestoneID != "" || f.csvPath == ""
	var (
		storageProvider storage.ObjectStorageProvider
		opCtx           context.Context
		secCtx          *storage.SecurityContext
		storageCtx      *storage.StorageContext
	)
	if needsStorage {
		var errStorage error
		storageProvider, opCtx, secCtx, storageCtx, errStorage = resolveForecastStorage(cmd)
		if errStorage != nil {
			return errStorage
		}
	}

	var remaining int
	var scopeSource string
	switch {
	case f.remainingSet:
		remaining = f.remaining
		scopeSource = "explicit"
	case f.planID != "":
		count, countErr := countRemainingForPlan(opCtx, storageProvider, secCtx, storageCtx, f.planID)
		if countErr != nil {
			return countErr
		}
		remaining = count
		scopeSource = "plan:" + f.planID
	case f.milestoneID != "":
		count, countErr := countRemainingForMilestone(opCtx, storageProvider, secCtx, storageCtx, f.milestoneID)
		if countErr != nil {
			return countErr
		}
		remaining = count
		scopeSource = "milestone:" + f.milestoneID
	}

	var samples []int
	var dataSource string
	if f.csvPath != "" {
		raw, readErr := fileutil.ReadFile(f.csvPath)
		if readErr != nil {
			return errfmt.Newf("failed to read throughput CSV %q", f.csvPath).Wrap(readErr)
		}
		parsed, parseErr := pkgreports.ParseThroughputCSV(bytes.NewReader(raw))
		if parseErr != nil {
			return parseErr
		}
		samples = parsed
		dataSource = "csv:" + f.csvPath
	} else {
		sampled, sampleErr := sampleKernelThroughput(opCtx, storageProvider, secCtx, storageCtx, f.unit, f.period)
		if sampleErr != nil {
			return sampleErr
		}
		samples = sampled
		if f.unit == pkgreports.ForecastUnitPlan {
			dataSource = "kernel:" + objects.KindPriorityPlan
		} else {
			dataSource = "kernel:" + objects.KindBacklogItem
		}
	}

	cfg := pkgreports.ForecastConfig{
		Remaining:   remaining,
		Growth:      f.growth,
		Period:      f.period,
		Unit:        f.unit,
		Simulations: f.simulations,
		Seed:        f.seed,
		MinSamples:  f.minSamples,
		StartDate:   time.Now().UTC(),
		ScopeSource: scopeSource,
		DataSource:  dataSource,
	}

	result, err := pkgreports.RunMonteCarloForecast(cfg, samples)
	if err != nil {
		return err
	}

	return outputForecastResult(cmd, result)
}

func resolveForecastStorage(cmd *cobra.Command) (storage.ObjectStorageProvider, context.Context, *storage.SecurityContext, *storage.StorageContext, error) {
	opCtx := cmd.Context()
	if opCtx == nil {
		opCtx = pkgctx.NewSystemContext()
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	if p := cli.GetStorageProvider(opCtx); p != nil {
		if provider, ok := p.(storage.ObjectStorageProvider); ok && provider != nil {
			return provider, opCtx, secCtx, storageCtx, nil
		}
	}

	projectRoot := ""
	if c := cli.GetContext(cmd); c != nil {
		projectRoot = c.ProjectRoot
	}
	if projectRoot == "" {
		projectRoot = cli.ResolveProjectRoot(".")
		if projectRoot == "" {
			return nil, nil, nil, nil, errfmt.Errorf("project root not found")
		}
	}

	factory, err := storage.NewStorageFactory(opCtx, projectRoot)
	if err != nil {
		return nil, nil, nil, nil, errfmt.Newf("failed to initialize storage").Wrap(err)
	}
	return factory.GetStorage(), opCtx, secCtx, storageCtx, nil
}

func countRemainingForScope(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *storage.SecurityContext,
	storageCtx *storage.StorageContext,
	scopeID string,
	expectedKind string,
	scopeLabel string,
	belongs func(item map[string]any, linkedIDs map[string]struct{}) bool,
) (int, error) {
	scopeObj, err := sp.Read(ctx, secCtx, scopeID)
	if err != nil || scopeObj == nil {
		return 0, errfmt.Newf("%s %q not found", scopeLabel, scopeID).Wrap(err)
	}
	if kind := koi.Kind(scopeObj); kind != "" && kind != expectedKind {
		return 0, errfmt.Errorf("object %q has kind %q, expected %q", scopeID, kind, expectedKind)
	}

	linkedIDs := stringSet(extractRefList(scopeObj[objects.FieldKeyBacklogItemRefs]))

	res, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:  objects.KindBacklogItem,
		Limit: 0,
	})
	if err != nil {
		return 0, errfmt.Newf("failed to list backlog items").Wrap(err)
	}

	remaining := 0
	for _, item := range res.Objects {
		if !belongs(item, linkedIDs) {
			continue
		}
		if !isForecastTerminal(item) {
			remaining++
		}
	}
	return remaining, nil
}

func countRemainingForPlan(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, planID string) (int, error) {
	return countRemainingForScope(ctx, sp, secCtx, storageCtx, planID, objects.KindPriorityPlan, "priority plan", func(item map[string]any, linkedIDs map[string]struct{}) bool {
		return backlogItemBelongsToPlan(item, planID, linkedIDs)
	})
}

func countRemainingForMilestone(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, milestoneID string) (int, error) {
	return countRemainingForScope(ctx, sp, secCtx, storageCtx, milestoneID, objects.KindMilestone, "milestone", func(item map[string]any, linkedIDs map[string]struct{}) bool {
		return backlogItemBelongsToMilestone(item, milestoneID, linkedIDs)
	})
}

func sampleKernelThroughput(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, unit pkgreports.ForecastUnit, period pkgreports.ForecastPeriod) ([]int, error) {
	kind := objects.KindBacklogItem
	if unit == pkgreports.ForecastUnitPlan {
		kind = objects.KindPriorityPlan
	}

	res, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:  kind,
		Limit: 0,
	})
	if err != nil {
		return nil, errfmt.Newf("failed to list %s objects", kind).Wrap(err)
	}

	var completionTimes []time.Time
	for _, obj := range res.Objects {
		if !isForecastCompleted(obj) {
			continue
		}
		if ts, ok := extractCompletionTime(obj); ok {
			completionTimes = append(completionTimes, ts)
		}
	}

	return pkgreports.BucketCompletionTimes(completionTimes, period), nil
}

func backlogItemBelongsToPlan(item map[string]any, planID string, planLinkedIDs map[string]struct{}) bool {
	if id := koi.ID(item); id != "" {
		if _, ok := planLinkedIDs[id]; ok {
			return true
		}
	}
	if matchesRefID(koi.GetString(item, objects.FieldKeyPriorityPlanRef), planID) {
		return true
	}
	for _, ref := range extractRefList(item[objects.FieldKeyPriorityPlanRefs]) {
		if matchesRefID(ref, planID) {
			return true
		}
	}
	return false
}

func backlogItemBelongsToMilestone(item map[string]any, milestoneID string, milLinkedIDs map[string]struct{}) bool {
	if id := koi.ID(item); id != "" {
		if _, ok := milLinkedIDs[id]; ok {
			return true
		}
	}
	if matchesRefID(koi.GetString(item, objects.FieldKeyMilestoneRef), milestoneID) {
		return true
	}
	for _, ref := range extractRefList(item[objects.FieldKeyMilestoneRefs]) {
		if matchesRefID(ref, milestoneID) {
			return true
		}
	}
	return false
}

func matchesRefID(ref, targetID string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || targetID == "" {
		return false
	}
	if ref == targetID {
		return true
	}
	// Handle typed refs such as "milestone:MIL-001" or "priority_plan:PRI-001".
	if idx := strings.IndexByte(ref, ':'); idx >= 0 && idx+1 < len(ref) {
		return strings.TrimSpace(ref[idx+1:]) == targetID
	}
	return false
}

func extractRefList(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

func stringSet(vals []string) map[string]struct{} {
	set := make(map[string]struct{}, len(vals))
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			set[trimmed] = struct{}{}
			if idx := strings.IndexByte(trimmed, ':'); idx >= 0 && idx+1 < len(trimmed) {
				set[strings.TrimSpace(trimmed[idx+1:])] = struct{}{}
			}
		}
	}
	return set
}

func isForecastTerminal(obj map[string]any) bool {
	if koi.IsTerminal(obj) || koi.IsWorkDone(obj) || koi.IsArchive(obj) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(koi.Status(obj))) {
	case quickStatusComplete, "completed", "done", "closed", quickStatusArchived, quickStatusDeferred, "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func isForecastCompleted(obj map[string]any) bool {
	if koi.IsWorkDone(obj) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(koi.Status(obj))) {
	case quickStatusComplete, "completed", "done", "closed":
		return true
	default:
		return false
	}
}

func extractCompletionTime(obj map[string]any) (time.Time, bool) {
	if ts, ok := parseAnyTimestamp(obj[objects.FieldKeyCompletedAt]); ok {
		return ts, true
	}
	if hist, err := objects.GetStatusHistory(obj); err == nil && len(hist) > 0 {
		for i := len(hist) - 1; i >= 0; i-- {
			st := strings.ToLower(strings.TrimSpace(hist[i].Status))
			if (st == quickStatusComplete || st == "completed" || st == "done" || st == "closed") && !hist[i].Timestamp.IsZero() {
				return hist[i].Timestamp.UTC(), true
			}
		}
	}
	if ts, ok := parseAnyTimestamp(obj[objects.FieldKeyUpdatedAt]); ok {
		return ts, true
	}
	if ts, ok := parseAnyTimestamp(obj[objects.FieldKeyCreatedAt]); ok {
		return ts, true
	}
	return time.Time{}, false
}

func parseAnyTimestamp(raw any) (time.Time, bool) {
	switch v := raw.(type) {
	case time.Time:
		if v.IsZero() {
			return time.Time{}, false
		}
		return v.UTC(), true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
			if ts, err := time.Parse(layout, s); err == nil {
				return ts.UTC(), true
			}
		}
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

func outputForecastResult(cmd *cobra.Command, result pkgreports.ForecastResult) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, result)
	default:
		return cli.WriteOutput(cmd, []byte(pkgreports.FormatForecastText(result)))
	}
}
