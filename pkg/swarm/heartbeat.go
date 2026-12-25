package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strategicalign"
	"github.com/zqk-os/zqk/pkg/systemcheck/integrity"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

// DefaultHeartbeatCadence is the default interval between heartbeat sweeps.
const DefaultHeartbeatCadence = 30 * time.Minute

// DefaultLockStaleHeartbeatAge is the default cutoff for abandoned lock files.
const DefaultLockStaleHeartbeatAge = 2 * time.Minute

// HeartbeatOptions holds parameters for running the swarm heartbeat cadence.
type HeartbeatOptions struct {
	ProjectRoot     string
	Cadence         time.Duration
	Once            bool
	DryRun          bool
	Storage         storage.ObjectStorageProvider
	SecurityContext *pkgctx.SecurityContext
}

// HeartbeatReport aggregates the outcome of a single heartbeat pulse.
type HeartbeatReport struct {
	Timestamp time.Time            `json:"timestamp"`
	Cadence   time.Duration        `json:"cadence"`
	Hygiene   HygieneSweepReport   `json:"hygiene"`
	Alignment AlignmentPulseReport `json:"alignment"`
	Wakeup    WakeupBusReport      `json:"wakeup"`
}

// HygieneSweepReport summarizes the automated hygiene sweep results.
type HygieneSweepReport struct {
	StaleLocksCleared int      `json:"stale_locks_cleared"`
	ClearedLockPaths  []string `json:"cleared_lock_paths,omitempty"`
	TempFilesCleaned  int      `json:"temp_files_cleaned"`
	CleanedTempPaths  []string `json:"cleaned_temp_paths,omitempty"`
	MembraneHealthy   bool     `json:"membrane_healthy"`
	OrphanObjectCount int      `json:"orphan_object_count"`
	OrphanAlerts      []string `json:"orphan_alerts,omitempty"`
}

// AlignmentPulseReport captures the refreshed ambient strategic alignment state.
type AlignmentPulseReport struct {
	AlignmentScore    float64 `json:"alignment_score"`
	GoalsCount        int     `json:"goals_count"`
	ItemsWithGoals    int     `json:"items_with_goals"`
	ItemsWithoutGoals int     `json:"items_without_goals"`
	ItemsParked       int     `json:"items_parked"`
	ActiveVision      string  `json:"active_vision,omitempty"`
	CachePath         string  `json:"cache_path"`
}

// WakeupBusReport records deterministic wakeup event dispatch and work availability.
type WakeupBusReport struct {
	WakeupDispatched     bool     `json:"wakeup_dispatched"`
	EventID              string   `json:"event_id,omitempty"`
	UnblockedWorkCount   int      `json:"unblocked_work_count"`
	UnblockedWorkIDs     []string `json:"unblocked_work_ids,omitempty"`
	PendingApprovalCount int      `json:"pending_approval_count"`
	PendingApprovalIDs   []string `json:"pending_approval_ids,omitempty"`
	Message              string   `json:"message,omitempty"`
}

// RunHygieneSweep executes the automated hygiene sweep:
// 1. Clears stale .lock files in .zqk/lock/ whose lease heartbeat has expired.
// 2. Cleans orphaned temporary files (*.tmp) in .zqk/metrics/ and .zqk/process/.
// 3. Validates CAS membrane integrity and alerts on orphan objects.
func nonArchivedStatusFilter() map[string]any {
	return map[string]any{
		objects.FieldKeyStatus: map[string]any{
			"$ne": objects.ObjectStatusArchived,
		},
	}
}

func RunHygieneSweep(ctx context.Context, projectRoot string, store storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, lockMaxAge time.Duration, dryRun bool) (HygieneSweepReport, error) {
	report := HygieneSweepReport{
		MembraneHealthy:  true,
		ClearedLockPaths: make([]string, 0),
		CleanedTempPaths: make([]string, 0),
		OrphanAlerts:     make([]string, 0),
	}

	if projectRoot == "" {
		return report, errfmt.Errorf("project root cannot be empty")
	}
	if lockMaxAge <= 0 {
		lockMaxAge = DefaultLockStaleHeartbeatAge
	}

	clearStaleLocks(projectRoot, lockMaxAge, dryRun, &report)
	cleanTempFiles(projectRoot, dryRun, &report)

	if store != nil {
		if sec == nil {
			sec = pkgctx.NewSystemSecurityContext()
		}
		auditKernelMembrane(ctx, projectRoot, store, sec, &report)
	}

	return report, nil
}

func clearStaleLocks(projectRoot string, lockMaxAge time.Duration, dryRun bool, report *HygieneSweepReport) {
	lockDirs := []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.LockDir),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerLocksDir),
	}
	for _, dir := range lockDirs {
		entries, err := fileutil.ReadDir(dir)
		if err != nil || len(entries) == 0 {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".lock") {
				continue
			}
			lockPath := filepath.Join(dir, e.Name())
			if dryRun {
				report.StaleLocksCleared++
				report.ClearedLockPaths = append(report.ClearedLockPaths, lockPath)
				continue
			}
			info, iErr := e.Info()
			if iErr == nil && time.Since(info.ModTime()) > lockMaxAge {
				if errRem := fileutil.Remove(lockPath); errRem == nil {
					report.StaleLocksCleared++
					report.ClearedLockPaths = append(report.ClearedLockPaths, lockPath)
				}
			}
		}
	}
}

func cleanTempFiles(projectRoot string, dryRun bool, report *HygieneSweepReport) {
	cleanDirs := []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, "metrics"),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.ProcessDir),
	}
	var cleanDir func(curr string)
	cleanDir = func(curr string) {
		entries, err := fileutil.ReadDir(curr)
		if err != nil {
			return
		}
		for _, e := range entries {
			full := filepath.Join(curr, e.Name())
			if e.IsDir() {
				cleanDir(full)
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp.") || resourcehygiene.IsTempFileName(name) {
				report.TempFilesCleaned++
				report.CleanedTempPaths = append(report.CleanedTempPaths, full)
				if !dryRun {
					if remErr := fileutil.Remove(full); remErr != nil {
						logging.LogSwallowedError(remErr)
					}
				}
			}
		}
	}
	for _, dir := range cleanDirs {
		if fileutil.Exists(dir) {
			cleanDir(dir)
		}
	}
}

func auditKernelMembrane(ctx context.Context, projectRoot string, store storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, report *HygieneSweepReport) {
	integrityReport, intErr := integrity.BuildKernelIntegrityReport(ctx, projectRoot, store, sec)
	if intErr != nil {
		report.MembraneHealthy = false
		report.OrphanAlerts = append(report.OrphanAlerts, fmt.Sprintf("CAS integrity inspection error: %v", intErr))
	} else if !integrityReport.MembraneHealthy {
		report.MembraneHealthy = false
		if len(integrityReport.MembraneCoverageGaps) > 0 {
			report.OrphanAlerts = append(report.OrphanAlerts, fmt.Sprintf("Membrane coverage gaps: %s", strings.Join(integrityReport.MembraneCoverageGaps, ", ")))
		}
	}

	danglingHits := integrity.ScanDanglingRefs(ctx, sec, store, 50)
	for _, hit := range danglingHits {
		report.OrphanAlerts = append(report.OrphanAlerts, fmt.Sprintf("Dangling reference in %s (%s): %s -> missing %s", hit.ObjectID, hit.ObjectKind, hit.Field, hit.MissingRef))
	}

	resBLI, errBLI := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyGoalRefs, "goal_ref", objects.FieldKeyPriorityPlanRef},
		Limit:   5000,
	})
	if errBLI == nil && resBLI != nil {
		for _, obj := range resBLI.Objects {
			id := objects.GetString(obj, objects.FieldKeyID)
			gRefs := extractGoalRefs(obj)
			planRef := objects.GetString(obj, objects.FieldKeyPriorityPlanRef)
			if len(gRefs) == 0 && strings.TrimSpace(planRef) == "" {
				report.OrphanAlerts = append(report.OrphanAlerts, fmt.Sprintf("Orphan backlog_item %s: no goal_refs or priority_plan_ref assigned", id))
			}
		}
	}

	resCrit, errCrit := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindCriteria,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyRequirementRefs, "requirement_ref"},
		Limit:   5000,
	})
	if errCrit == nil && resCrit != nil {
		for _, obj := range resCrit.Objects {
			id := objects.GetString(obj, objects.FieldKeyID)
			reqRef := objects.GetString(obj, "requirement_ref")
			reqRefs := parseStringSlice(obj[objects.FieldKeyRequirementRefs])
			if strings.TrimSpace(reqRef) == "" && len(reqRefs) == 0 {
				report.OrphanAlerts = append(report.OrphanAlerts, fmt.Sprintf("Orphan criteria %s: missing requirement_refs", id))
			}
		}
	}

	report.OrphanObjectCount = len(report.OrphanAlerts)
	if report.OrphanObjectCount > 0 {
		report.MembraneHealthy = false
	}
}

// RunAlignmentPulse recalculates the strategic alignment score and persists the snapshot to
// .zqk/state/ambient/align-latest.json.
func RunAlignmentPulse(ctx context.Context, projectRoot string, store storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, dryRun bool) (AlignmentPulseReport, error) {
	report := AlignmentPulseReport{
		AlignmentScore: 100.0,
		CachePath:      filepath.Join(projectRoot, paths.ProjectDataDir, whatsnext.AlignLatestRelativePath),
	}
	if projectRoot == "" {
		return report, errfmt.Errorf("project root cannot be empty")
	}

	if store == nil {
		return report, nil
	}
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}

	listResult, err := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyGoalRefs, "goal_ref", objects.FieldKeyRequirementRefs, "requirement_ref"},
		Limit:   10000,
	})
	if err != nil {
		return report, errfmt.Newf("list backlog_item for alignment").Wrap(err)
	}

	activeVision, scoringGoals, reqToGoalRefs := loadAlignmentContext(ctx, store, sec)
	total := len(listResult.Objects)
	withCount, parkedCount, gapCount := countAlignmentItems(listResult.Objects, scoringGoals, reqToGoalRefs)

	scorable := withCount + gapCount
	coveragePct := 100.0
	if scorable > 0 {
		coveragePct = math.Round((100.0*float64(withCount)/float64(scorable))*100) / 100
	}

	report.AlignmentScore = coveragePct
	report.GoalsCount = len(scoringGoals)
	report.ItemsWithGoals = withCount
	report.ItemsWithoutGoals = gapCount
	report.ItemsParked = parkedCount
	report.ActiveVision = activeVision

	if err := persistAlignmentSnapshot(report, total, withCount, gapCount, parkedCount, scorable, coveragePct, dryRun); err != nil {
		return report, err
	}
	return report, nil
}

func loadAlignmentContext(ctx context.Context, store storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) (string, map[string]bool, map[string][]string) {
	visionList, vErr := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindVision,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyStatus},
		Limit:   5000,
	})
	if vErr != nil {
		logging.LogSwallowedError(vErr)
	}
	visions := strategicalign.VisionInfos(visionList == nil, func() []map[string]any {
		return visionList.Objects
	})
	activeVision := strategicalign.ActiveVisionID(visions)

	goalList, gErr := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindGoal,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyVisionRef},
		Limit:   5000,
	})
	if gErr != nil {
		logging.LogSwallowedError(gErr)
	}
	var goals []strategicalign.GoalInfo
	if goalList != nil {
		for _, obj := range goalList.Objects {
			goals = append(goals, strategicalign.GoalInfo{
				ID:        objects.GetString(obj, objects.FieldKeyID),
				Status:    objects.GetString(obj, objects.FieldKeyStatus),
				VisionRef: objects.GetString(obj, objects.FieldKeyVisionRef),
			})
		}
	}
	scoringGoals := strategicalign.ScoringGoalIDs(goals, strategicalign.Options{})

	reqList, rErr := store.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindRequirement,
		Filters: nonArchivedStatusFilter(),
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyGoalRefs, "goal_ref"},
		Limit:   10000,
	})
	if rErr != nil {
		logging.LogSwallowedError(rErr)
	}
	reqToGoalRefs := make(map[string][]string)
	if reqList != nil {
		for _, robj := range reqList.Objects {
			if rid := objects.GetString(robj, objects.FieldKeyID); rid != "" {
				if g := objects.ExtractGoalRefs(robj); len(g) > 0 {
					reqToGoalRefs[rid] = g
				}
			}
		}
	}
	return activeVision, scoringGoals, reqToGoalRefs
}

func countAlignmentItems(items []map[string]any, scoringGoals map[string]bool, reqToGoalRefs map[string][]string) (withCount, parkedCount, gapCount int) {
	for _, obj := range items {
		grefs := objects.ExtractGoalRefs(obj)
		if len(grefs) == 0 {
			reqRefs := parseStringSlice(obj[objects.FieldKeyRequirementRefs])
			if singleReq := strings.TrimSpace(objects.GetString(obj, "requirement_ref")); singleReq != "" {
				reqRefs = append(reqRefs, singleReq)
			}
			for _, rID := range reqRefs {
				if parentGoals, ok := reqToGoalRefs[rID]; ok && len(parentGoals) > 0 {
					grefs = parentGoals
					break
				}
			}
		}
		refSet := make(map[string]bool, len(grefs))
		for _, g := range grefs {
			refSet[g] = true
		}
		switch strategicalign.ClassifyRefs(refSet, scoringGoals) {
		case strategicalign.WorkAligned:
			withCount++
		case strategicalign.WorkParked:
			parkedCount++
		default:
			gapCount++
		}
	}
	return withCount, parkedCount, gapCount
}

func persistAlignmentSnapshot(report AlignmentPulseReport, total, withCount, gapCount, parkedCount, scorable int, coveragePct float64, dryRun bool) error {
	if dryRun {
		return nil
	}
	snapshot := map[string]any{
		"alignment": map[string]any{
			"goal_work": map[string]any{
				"total_work_items":    total,
				"items_with_goals":    withCount,
				"items_without_goals": gapCount,
				"items_parked":        parkedCount,
				"goal_coverage_pct":   coveragePct,
				"scorable_items":      scorable,
			},
			"alignment_score": coveragePct,
		},
		"alignment_score": coveragePct,
		"goals_count":     report.GoalsCount,
		"active_vision":   report.ActiveVision,
		"measured_at":     time.Now().UTC().Format(time.RFC3339),
	}

	cacheDir := filepath.Dir(report.CachePath)
	if mkErr := fileutil.MkdirAll(cacheDir, paths.DirPerm755); mkErr != nil {
		return errfmt.Newf("create ambient alignment directory").Wrap(mkErr)
	}
	data, mErr := json.MarshalIndent(snapshot, "", "  ")
	if mErr != nil {
		return errfmt.Newf("marshal ambient alignment snapshot").Wrap(mErr)
	}
	if wErr := fileutil.WriteFile(report.CachePath, data, paths.FilePerm644); wErr != nil {
		return errfmt.Newf("write ambient alignment snapshot").Wrap(wErr)
	}
	return nil
}

// RunWakeupBus checks for unblocked work items and pending approvals, then dispatches a deterministic
// wakeup event onto the agent feed bus.
func RunWakeupBus(ctx context.Context, projectRoot string, store storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, dryRun bool) (WakeupBusReport, error) {
	report := WakeupBusReport{
		UnblockedWorkIDs:   make([]string, 0),
		PendingApprovalIDs: make([]string, 0),
	}
	if projectRoot == "" {
		return report, errfmt.Errorf("project root cannot be empty")
	}

	if store != nil {
		if sec == nil {
			sec = pkgctx.NewSystemSecurityContext()
		}

		// Check for unblocked work (active/planned BLIs without unresolved blockers)
		bliList, err := store.List(ctx, sec, nil, storage.ListFilter{
			Kind: objects.KindBacklogItem,
			Filters: map[string]any{
				objects.FieldKeyStatus: map[string]any{
					"$in": []any{
						objects.ObjectStatusPlanned,
						objects.ObjectStatusInProgress,
						objects.ObjectStatusActive,
					},
				},
			},
			Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyBlockers, objects.FieldKeyRiskBlockerRefs, "blocker_refs"},
			Limit:  1000,
		})
		if err == nil && bliList != nil {
			for _, obj := range bliList.Objects {
				id, _ := obj[objects.FieldKeyID].(string)
				blockers := parseStringSlice(obj[objects.FieldKeyBlockers])
				if len(blockers) == 0 {
					blockers = parseStringSlice(obj[objects.FieldKeyRiskBlockerRefs])
				}
				if len(blockers) == 0 {
					blockers = parseStringSlice(obj["blocker_refs"])
				}
				if len(blockers) == 0 {
					report.UnblockedWorkIDs = append(report.UnblockedWorkIDs, id)
				}
			}
		}
		report.UnblockedWorkCount = len(report.UnblockedWorkIDs)

		// Check for pending approvals (objects with pending_approval status or TDE envelopes)
		approvalList, errApp := store.List(ctx, sec, nil, storage.ListFilter{
			Filters: map[string]any{
				objects.FieldKeyStatus: map[string]any{
					"$in": []any{
						"pending_approval",
						"blocked_pending_approval",
						"pending",
					},
				},
			},
			Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus},
			Limit:  500,
		})
		if errApp == nil && approvalList != nil {
			for _, obj := range approvalList.Objects {
				id, _ := obj[objects.FieldKeyID].(string)
				if id != "" {
					report.PendingApprovalIDs = append(report.PendingApprovalIDs, id)
				}
			}
		}
		report.PendingApprovalCount = len(report.PendingApprovalIDs)
	}

	report.Message = fmt.Sprintf("[SWARM HEARTBEAT] Cadence pulse: %d unblocked work item(s), %d pending approval(s)",
		report.UnblockedWorkCount, report.PendingApprovalCount)

	if !dryRun {
		// Deterministic feed append
		appendRes, appErr := agentfeed.AppendEvent(agentfeed.AppendEventInput{
			ProjectRoot:      projectRoot,
			Message:          report.Message,
			AgentID:          agentfeed.FeedKernelAgentID,
			EventType:        agentfeed.FeedEventTypeWake,
			Sender:           "swarm_heartbeat",
			SkipEnabledCheck: true,
		})
		if appErr == nil {
			report.WakeupDispatched = true
			report.EventID = appendRes.EventID
		}

		// Broadcast peer wake signal to active mesh seats
		if wakeRes := agentfeed.WakePeer(ctx, projectRoot, report.Message); wakeRes.Error != "" {
			logging.LogSwallowedError(errfmt.Errorf("wake peer: %s", wakeRes.Error))
		}
	} else {
		report.WakeupDispatched = true
		report.EventID = "dry-run-wake-event"
	}

	return report, nil
}

// RunHeartbeatPulse performs a single unified cadence execution cycle.
func RunHeartbeatPulse(ctx context.Context, opts HeartbeatOptions) (*HeartbeatReport, error) {
	if opts.ProjectRoot == "" {
		opts.ProjectRoot = paths.ResolveProjectRoot(".")
	}
	if opts.Cadence <= 0 {
		opts.Cadence = DefaultHeartbeatCadence
	}
	if opts.SecurityContext == nil {
		opts.SecurityContext = pkgctx.NewSystemSecurityContext()
	}

	report := &HeartbeatReport{
		Timestamp: time.Now().UTC(),
		Cadence:   opts.Cadence,
	}

	// 1. Automated Hygiene Sweep
	hygiene, err := RunHygieneSweep(ctx, opts.ProjectRoot, opts.Storage, opts.SecurityContext, opts.Cadence, opts.DryRun)
	if err != nil {
		return nil, errfmt.Newf("hygiene sweep failed").Wrap(err)
	}
	report.Hygiene = hygiene

	// 2. Ambient Alignment Pulse
	alignment, err := RunAlignmentPulse(ctx, opts.ProjectRoot, opts.Storage, opts.SecurityContext, opts.DryRun)
	if err != nil {
		return nil, errfmt.Newf("alignment pulse failed").Wrap(err)
	}
	report.Alignment = alignment

	// 3. Reactive Wakeup Bus
	wakeup, err := RunWakeupBus(ctx, opts.ProjectRoot, opts.Storage, opts.SecurityContext, opts.DryRun)
	if err != nil {
		return nil, errfmt.Newf("wakeup bus failed").Wrap(err)
	}
	report.Wakeup = wakeup

	return report, nil
}

// RunHeartbeatLoop executes continuous or one-shot heartbeat pulses.
func RunHeartbeatLoop(ctx context.Context, opts HeartbeatOptions, onPulse func(*HeartbeatReport)) error {
	if opts.Cadence <= 0 {
		opts.Cadence = DefaultHeartbeatCadence
	}

	pulse, err := RunHeartbeatPulse(ctx, opts)
	if err != nil {
		return err
	}
	if onPulse != nil {
		onPulse(pulse)
	}

	if opts.Once {
		return nil
	}

	ticker := time.NewTicker(opts.Cadence)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			pulse, err := RunHeartbeatPulse(ctx, opts)
			if err != nil {
				return err
			}
			if onPulse != nil {
				onPulse(pulse)
			}
		}
	}
}

func extractGoalRefs(obj map[string]any) []string {
	return objects.ExtractGoalRefs(obj)
}

func parseStringSlice(v any) []string {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case string:
		if strings.TrimSpace(val) == "" {
			return nil
		}
		return []string{strings.TrimSpace(val)}
	case []string:
		return val
	case []any:
		var res []string
		for _, item := range val {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				res = append(res, strings.TrimSpace(s))
			}
		}
		return res
	default:
		return nil
	}
}
