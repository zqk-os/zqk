package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

// RefreshPM loads the full PM cascade: Mission, Vision, Goals, Workstreams, Priority Plans, BLIs, Requirements, Blockers, Technical Debt.
func (m *UIModel) RefreshPM(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if sp == nil {
		return
	}

	m.refreshPMMissionAndVision(ctx, sp, sec)
	m.refreshPMGoalsAndWorkstreams(ctx, sp, sec)
	m.refreshPMBacklog(ctx, sp, sec)
	m.refreshPMPriorityPlans(ctx, sp, sec)
	m.refreshPMRequirements(ctx, sp, sec)
	m.refreshPMBlockersAndDebt(ctx, sp, sec)
}

func (m *UIModel) refreshPMMissionAndVision(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if mis, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:   objects.KindMission,
		Limit:  1,
		Fields: []string{objects.FieldKeyTitle},
	}); err == nil && len(mis.Objects) > 0 {
		m.MissionTitle = koi.Title(mis.Objects[0])
	}
	if vis, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:   objects.KindVision,
		Limit:  1,
		Fields: []string{objects.FieldKeyTitle},
	}); err == nil && len(vis.Objects) > 0 {
		m.VisionTitle = koi.Title(vis.Objects[0])
	}
}

func (m *UIModel) refreshPMGoalsAndWorkstreams(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if gList, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyMetric, objects.FieldKeyTarget},
	}); err == nil {
		goals := make([]PMGoalRow, 0, len(gList.Objects))
		for _, g := range gList.Objects {
			k := koi.Wrap(g)
			goals = append(goals, PMGoalRow{
				ID:     k.ID(),
				Title:  k.Title(),
				Status: k.Status(),
				Metric: k.GetString(objects.FieldKeyMetric),
				Target: k.GetString(objects.FieldKeyTarget),
			})
		}
		sort.Slice(goals, func(i, j int) bool { return goals[i].ID < goals[j].ID })
		m.Goals = goals
	}

	if wsList, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindWorkstream,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus},
	}); err == nil {
		workstreams := make([]PMWorkstreamRow, 0, len(wsList.Objects))
		for _, ws := range wsList.Objects {
			k := koi.Wrap(ws)
			workstreams = append(workstreams, PMWorkstreamRow{
				ID:     k.ID(),
				Title:  k.Title(),
				Status: k.Status(),
			})
		}
		sort.Slice(workstreams, func(i, j int) bool { return workstreams[i].ID < workstreams[j].ID })
		m.Workstreams = workstreams
	}
}

func (m *UIModel) refreshPMBacklog(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	blis, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields: []string{
			objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus,
			"claimed_by", "priority_tier", "priority", objects.FieldKeyPriorityPlanRef,
		},
	})
	if err != nil {
		return
	}

	var summary PMBacklogSummary
	summary.Total = len(blis.Objects)
	recent := make([]PMBacklogRow, 0, len(blis.Objects))

	for _, b := range blis.Objects {
		k := koi.Wrap(b)
		st := strings.ToLower(k.Status())
		claimed := k.GetString("claimed_by")
		tallyBacklogSummary(&summary, st, claimed)

		prio := k.GetString("priority_tier")
		if prio == "" {
			prio = k.GetString("priority")
		}
		if prio == "" {
			prio = "P2"
		}

		recent = append(recent, PMBacklogRow{
			ID:        k.ID(),
			Title:     k.Title(),
			Status:    st,
			Priority:  prio,
			ClaimedBy: claimed,
			PlanRef:   k.GetString(objects.FieldKeyPriorityPlanRef),
		})
	}

	sort.Slice(recent, func(i, j int) bool {
		ri, rj := backlogStatusRank(recent[i].Status), backlogStatusRank(recent[j].Status)
		if ri != rj {
			return ri < rj
		}
		return recent[i].ID > recent[j].ID
	})
	m.BacklogSummary = summary
	m.RecentBacklog = filterRecentBacklogRows(recent)
}

func tallyBacklogSummary(summary *PMBacklogSummary, st, claimed string) {
	if claimed != "" {
		summary.Claimed++
	} else {
		summary.Unclaimed++
	}

	switch st {
	case "draft":
		summary.Draft++
	case "planned", "ready", "originated":
		summary.Planned++
	case "in_progress", "inprog", "active", "claimed", "executing":
		summary.InProgress++
	case "blocked":
		summary.Blocked++
	case "complete", "completed", "done", "approved", "closed":
		summary.Done++
		summary.Completed++
	default:
		if claimed != "" {
			summary.InProgress++
		} else {
			summary.Planned++
		}
	}
}

func backlogStatusRank(s string) int {
	switch s {
	case "in_progress", "inprog", "active", "claimed", "executing":
		return 0
	case "planned", "ready", "originated":
		return 1
	case "blocked":
		return 2
	case "draft":
		return 3
	case "complete", "completed", "done", "approved", "closed":
		return 4
	default:
		return 5
	}
}

func filterRecentBacklogRows(recent []PMBacklogRow) []PMBacklogRow {
	var filtered []PMBacklogRow
	completedCount := 0
	for _, b := range recent {
		st := b.Status
		if st == "complete" || st == "completed" || st == "done" || st == "approved" || st == "closed" {
			if completedCount < 5 {
				filtered = append(filtered, b)
				completedCount++
			}
			continue
		}
		filtered = append(filtered, b)
	}
	return filtered
}

func (m *UIModel) refreshPMPriorityPlans(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	plans, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindPriorityPlan,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyWorkstreamRefs},
	})
	if err != nil {
		return
	}
	planRows := make([]PMPlanRow, 0, len(plans.Objects))
	for _, p := range plans.Objects {
		k := koi.Wrap(p)
		pID := k.ID()
		bCount := 0
		for _, b := range m.RecentBacklog {
			if b.PlanRef == pID {
				bCount++
			}
		}
		planRows = append(planRows, PMPlanRow{
			ID:          pID,
			Title:       k.Title(),
			Status:      k.Status(),
			Workstreams: k.GetStringSlice(objects.FieldKeyWorkstreamRefs),
			BLICount:    bCount,
		})
	}
	sort.Slice(planRows, func(i, j int) bool { return planRows[i].ID < planRows[j].ID })
	m.PriorityPlans = planRows
}

func (m *UIModel) refreshPMRequirements(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	reqs, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindRequirement,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus},
	})
	if err != nil {
		return
	}
	reqRows := make([]PMRequirementRow, 0, len(reqs.Objects))
	for _, r := range reqs.Objects {
		k := koi.Wrap(r)
		reqRows = append(reqRows, PMRequirementRow{
			ID:     k.ID(),
			Title:  k.Title(),
			Status: k.Status(),
		})
	}
	sort.Slice(reqRows, func(i, j int) bool { return reqRows[i].ID < reqRows[j].ID })
	m.Requirements = reqRows
}

func (m *UIModel) refreshPMBlockersAndDebt(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if blockers, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindRiskBlocker,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, "severity", objects.FieldKeyStatus, "impact"},
	}); err == nil {
		blkRows := make([]PMBlockerRow, 0, len(blockers.Objects))
		for _, blk := range blockers.Objects {
			k := koi.Wrap(blk)
			blkRows = append(blkRows, PMBlockerRow{
				ID:       k.ID(),
				Title:    k.Title(),
				Severity: k.GetString("severity"),
				Status:   k.Status(),
				Impact:   k.GetString("impact"),
			})
		}
		sort.Slice(blkRows, func(i, j int) bool { return blkRows[i].ID < blkRows[j].ID })
		m.Blockers = blkRows
	}

	if debts, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind:    objects.KindTechnicalDebt,
		Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, "debt_category", objects.FieldKeyStatus, "priority"},
	}); err == nil {
		debtRows := make([]PMDebtRow, 0, len(debts.Objects))
		for _, d := range debts.Objects {
			k := koi.Wrap(d)
			debtRows = append(debtRows, PMDebtRow{
				ID:       k.ID(),
				Title:    k.Title(),
				Category: k.GetString("debt_category"),
				Status:   k.Status(),
				Priority: k.GetString("priority"),
			})
		}
		sort.Slice(debtRows, func(i, j int) bool { return debtRows[i].ID < debtRows[j].ID })
		m.TechnicalDebt = debtRows
	}
}

// RefreshMetrics queries telemetry and metrics objects.
func (m *UIModel) RefreshMetrics(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if m.ProjectRoot != "" && m.Ports.State != nil {
		m.TSDB = m.Ports.State.ReadTSDBTelemetry(m.ProjectRoot, 24*time.Hour, 10)
	}
	if sp == nil {
		return
	}

	m.refreshCommandMetrics(ctx, sp, sec)
	m.refreshSchedulerHealthMetrics(ctx, sp, sec)
	m.refreshLockAndQualityMetrics(ctx, sp, sec)
}

func (m *UIModel) refreshCommandMetrics(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindCommandMetric})
	if err != nil {
		return
	}
	cmdMetrics := make([]CommandMetricRow, 0, len(res.Objects))
	for _, obj := range res.Objects {
		k := koi.Wrap(obj)
		cmdMetrics = append(cmdMetrics, CommandMetricRow{
			ID:          k.ID(),
			CommandName: k.GetString("command_name"),
			ExecCount:   k.GetIntOr("execution_count", 0),
			AvgDuration: k.GetString("duration"),
			LastRunAt:   formatTimeVal(obj["last_executed_at"]),
			Status:      k.Status(),
		})
	}
	sort.Slice(cmdMetrics, func(i, j int) bool { return cmdMetrics[i].ID < cmdMetrics[j].ID })
	if len(cmdMetrics) > 8 {
		cmdMetrics = cmdMetrics[:8]
	}
	m.CommandMetrics = cmdMetrics
}

func (m *UIModel) refreshSchedulerHealthMetrics(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindSchedulerHealthMetric})
	if err != nil {
		return
	}
	shRows := make([]SchedulerHealthRow, 0, len(res.Objects))
	for _, obj := range res.Objects {
		k := koi.Wrap(obj)
		hb := formatTimeVal(obj["heartbeat_at"])
		if hb == "--" {
			hb = formatTimeVal(obj["last_seen"])
		}
		if hb == "--" {
			hb = formatTimeVal(obj["timestamp"])
		}
		execs := k.GetIntOr("total_executions", 0)
		if execs == 0 {
			execs = k.GetIntOr("collection_count", 0)
		}
		if execs == 0 {
			execs = k.GetIntOr("executions", 0)
		}
		fails := k.GetIntOr("failure_count", 0)
		if fails == 0 {
			fails = k.GetIntOr("failures", 0)
		}
		st := k.Status()
		if st == "" {
			st = k.GetString("status")
		}
		if st == "" {
			st = "healthy"
		}
		shRows = append(shRows, SchedulerHealthRow{
			ID:          k.ID(),
			HeartbeatAt: hb,
			Status:      st,
			Executions:  execs,
			Failures:    fails,
		})
	}
	sort.Slice(shRows, func(i, j int) bool { return shRows[i].ID > shRows[j].ID })
	if len(shRows) > 6 {
		shRows = shRows[:6]
	}
	m.SchedulerHealth = shRows
}

func (m *UIModel) refreshLockAndQualityMetrics(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindFileLockMetric}); err == nil {
		flRows := make([]FileLockMetricRow, 0, len(res.Objects))
		for _, obj := range res.Objects {
			k := koi.Wrap(obj)
			flRows = append(flRows, FileLockMetricRow{
				ID:         k.ID(),
				TargetKind: k.GetString("target_kind"),
				Contention: k.GetIntOr("contention_count", 0),
				Duration:   k.GetString("lock_duration"),
				Status:     k.Status(),
			})
		}
		m.LockMetrics = flRows
	}

	if res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindAuditAggregationMetric}); err == nil {
		qmRows := make([]QualityMetricRow, 0, len(res.Objects))
		for _, obj := range res.Objects {
			k := koi.Wrap(obj)
			qmRows = append(qmRows, QualityMetricRow{
				ID:         k.ID(),
				MetricType: "Audit Aggregation",
				Value:      fmt.Sprintf("%v events", obj["events_processed"]),
				Status:     k.Status(),
				Window:     k.GetString("aggregation_window"),
			})
		}
		m.QualityMetrics = qmRows
	}
}

// RefreshScheduler queries scheduler jobs.
func (m *UIModel) RefreshScheduler(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if sp == nil {
		return
	}
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{
		Kind: objects.KindSchedulerJob,
	})
	if err != nil || res == nil {
		return
	}

	jobs := make([]SchedulerJobRow, 0, len(res.Objects))
	for _, obj := range res.Objects {
		k := koi.Wrap(obj)
		id := k.ID()
		trigType := k.GetString("trigger_type")
		if trigType == "" {
			trigType = "timer"
		}

		sch := k.GetString("schedule_expression")
		if sch == "" {
			sch = k.GetString("schedule")
		}
		if sch == "" {
			sch = k.GetString("interval")
		}
		if sch == "" || sch == "--" {
			switch trigType {
			case "event":
				filter := k.GetString("event_filter")
				if filter != "" {
					sch = "⚡ event: " + filter
				} else {
					sch = "⚡ on-event"
				}
			case "manual":
				sch = "⚡ manual"
			default:
				sch = "--"
			}
		}

		lastRun := formatTimeVal(obj["last_run_at"])
		nextRun := formatTimeVal(obj["next_run_at"])

		status := k.GetString("last_status")
		if status == "" {
			status = k.Status()
		}
		if status == "" {
			status = "active"
		}

		title := k.Title()
		if title == "" {
			title = id
		}
		desc := k.GetString(objects.FieldKeyDescription)
		cat := k.GetString("category")
		if cat == "" {
			cat = "system"
		}
		jType := k.GetString("job_type")
		if jType == "" {
			jType = "standard"
		}
		execMode := k.GetString("execution_mode")
		if execMode == "" {
			execMode = "standard"
		}
		maxRun := k.GetIntOr("max_runtime_seconds", 0)
		cmd := k.GetString("command")
		cmdArgs := k.GetStringSlice("command_args")
		lastErr := k.GetString("last_error")

		jobs = append(jobs, SchedulerJobRow{
			ID:            id,
			Title:         title,
			Description:   desc,
			Category:      cat,
			JobType:       jType,
			TriggerType:   trigType,
			ExecutionMode: execMode,
			MaxRuntimeSec: maxRun,
			Schedule:      sch,
			LastRunAt:     lastRun,
			NextRunAt:     nextRun,
			Status:        status,
			Command:       cmd,
			CommandArgs:   cmdArgs,
			LastError:     lastErr,
		})
	}

	sort.Slice(jobs, func(i, j int) bool {
		return jobs[i].ID < jobs[j].ID
	})
	m.SchedulerJobs = jobs
}

func getIntVal(v any) int {
	if v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func formatTimeVal(v any) string {
	s := fmt.Sprintf("%v", v)
	if s == "<nil>" || s == "" {
		return "--"
	}
	if len(s) > 19 {
		return s[:19]
	}
	return s
}

// RefreshQA loads test dashboard metrics, test cases, and lineage status.
// It delegates loading/self-healing to the injected QADashboardPort when available.
func (m *UIModel) RefreshQA(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if m.ProjectRoot == "" || m.Ports.QA == nil {
		return
	}

	payload, err := m.Ports.QA.LoadQADashboard(ctx, m.ProjectRoot, sp)
	if err != nil || payload == nil {
		return
	}
	m.applyQAPayload(ctx, sp, sec, payload)
}

func (m *UIModel) applyQAPayload(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, payload *QADashboardPayload) {
	// Order test cases according to TestCaseOrder
	var tcs []*TestCaseModel
	for _, id := range payload.TestCaseOrder {
		if tc, ok := payload.TestCases[id]; ok {
			tcs = append(tcs, tc)
		}
	}
	// Fallback if order list was empty
	if len(tcs) == 0 && len(payload.TestCases) > 0 {
		for _, tc := range payload.TestCases {
			tcs = append(tcs, tc)
		}
		sort.Slice(tcs, func(i, j int) bool { return tcs[i].ID < tcs[j].ID })
	}

	// Evaluate DoD compliance: all active test cases must have intact lineage
	dodOk := len(tcs) > 0
	for _, tc := range tcs {
		if tc.Status == objects.ObjectStatusActive {
			if tc.Lineage == nil || !tc.Lineage.IsIntact {
				dodOk = false
				break
			}
		}
	}
	if len(payload.UnboundTestCriteria) > 0 {
		dodOk = false
	}

	// Calculate BLI test coverage
	verifiedBLIs := make(map[string]bool)
	for _, tc := range tcs {
		if tc.Lineage != nil {
			for _, bli := range tc.Lineage.BacklogItems {
				if bli.ID != "" {
					verifiedBLIs[bli.ID] = true
				}
			}
		}
		for _, ref := range tc.BacklogItemRefs {
			if ref != "" {
				verifiedBLIs[ref] = true
			}
		}
	}
	totalBLIs := m.BacklogSummary.Total
	if totalBLIs == 0 && sp != nil && sec != nil {
		if c, err := sp.Count(ctx, sec, storage.ListFilter{
			Kind:    objects.KindBacklogItem,
			Filters: map[string]any{objects.FieldKeyStatus: map[string]any{"$ne": objects.ObjectStatusArchived}},
		}); err == nil {
			totalBLIs = c
		}
	}

	m.QASummary = QASummaryRow{
		TotalTestCases:    payload.TotalTestCases,
		InFlightCount:     payload.InFlightCount,
		RegressionCount:   payload.RegressionCount,
		SatisfiedCriteria: payload.SatisfiedCriteria,
		TotalCriteria:     payload.TotalCriteria,
		IntactChains:      payload.IntactChains,
		UnboundCriteria:   len(payload.UnboundTestCriteria),
		VerifiedBLICount:  len(verifiedBLIs),
		TotalBLICount:     totalBLIs,
		DoDCompliant:      dodOk,
	}
	m.TestCases = tcs
	m.UnboundCriteria = payload.UnboundTestCriteria
	m.RecentQAEvents = payload.RecentEvents
}

// TriggerQARescan forces a full re-scan of the QA test matrix and criteria from storage into the Lite file and UIModel.
func (m *UIModel) TriggerQARescan() {
	if m.ProjectRoot == "" || m.Ports.QA == nil {
		m.SetDynamicMessage("🧪 QA re-scan skipped (no project root configured)")
		return
	}
	ctx := context.Background()
	sp := m.Storage
	sec := m.SecCtx
	if payload, err := m.Ports.QA.RescanQADashboard(ctx, m.ProjectRoot, sp); err == nil && payload != nil {
		m.applyQAPayload(ctx, sp, sec, payload)
	}
	m.SetDynamicMessage(fmt.Sprintf("🧪 QA test matrix rescanned (%d test suites, %d criteria)", m.QASummary.TotalTestCases, m.QASummary.TotalCriteria))
}
