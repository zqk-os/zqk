package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func (m *UIModel) matchesQuery(targets ...string) bool {
	if m.SearchQuery == "" {
		return true
	}
	q := strings.ToLower(m.SearchQuery)
	for _, t := range targets {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	return false
}

// GetVisibleMutations returns mutations matching active search query.
func (m *UIModel) GetVisibleMutations() []JournalMutation {
	if m.SearchQuery == "" {
		return m.Mutations
	}
	var res []JournalMutation
	for _, mut := range m.Mutations {
		if m.matchesQuery(mut.ID, mut.ObjectRef, mut.ChangeType, mut.Actor, mut.DiffSummary) {
			res = append(res, mut)
		}
	}
	return res
}

// GetVisibleAuditEvents returns audit events matching active search query.
func (m *UIModel) GetVisibleAuditEvents() []JournalMutation {
	if m.SearchQuery == "" {
		return m.AuditEvents
	}
	var res []JournalMutation
	for _, a := range m.AuditEvents {
		if m.matchesQuery(a.ID, a.ObjectRef, a.ChangeType, a.Actor, a.CreatedBy, a.DiffSummary) {
			res = append(res, a)
		}
	}
	return res
}

// GetVisibleBacklog returns backlog items matching active search query.
func (m *UIModel) GetVisibleBacklog() []PMBacklogRow {
	if m.SearchQuery == "" {
		return m.RecentBacklog
	}
	var res []PMBacklogRow
	for _, b := range m.RecentBacklog {
		if m.matchesQuery(b.ID, b.Title, b.Status, b.Priority, b.ClaimedBy, b.PlanRef) {
			res = append(res, b)
		}
	}
	return res
}

// GetVisibleTechnicalDebt returns technical debt items matching active search query.
func (m *UIModel) GetVisibleTechnicalDebt() []PMDebtRow {
	if m.SearchQuery == "" {
		return m.TechnicalDebt
	}
	var res []PMDebtRow
	for _, d := range m.TechnicalDebt {
		if m.matchesQuery(d.ID, d.Title, d.Category, d.Status, d.Priority) {
			res = append(res, d)
		}
	}
	return res
}

// GetVisibleCommandMetrics returns command metrics matching active search query.
func (m *UIModel) GetVisibleCommandMetrics() []CommandMetricRow {
	if m.SearchQuery == "" {
		return m.CommandMetrics
	}
	var res []CommandMetricRow
	for _, cm := range m.CommandMetrics {
		if m.matchesQuery(cm.ID, cm.CommandName, cm.Status) {
			res = append(res, cm)
		}
	}
	return res
}

// GetVisibleSchedulerJobs returns scheduler jobs matching active search query.
func (m *UIModel) GetVisibleSchedulerJobs() []SchedulerJobRow {
	if m.SearchQuery == "" {
		return m.SchedulerJobs
	}
	var res []SchedulerJobRow
	for _, j := range m.SchedulerJobs {
		if m.matchesQuery(j.ID, j.Title, j.Description, j.Category, j.Schedule, j.Status, j.Command) {
			res = append(res, j)
		}
	}
	return res
}

// GetVisibleTestCases returns test cases matching active search query.
func (m *UIModel) GetVisibleTestCases() []*TestCaseModel {
	if m.SearchQuery == "" {
		return m.TestCases
	}
	var res []*TestCaseModel
	for _, tc := range m.TestCases {
		if tc != nil && m.matchesQuery(tc.ID, tc.Title, tc.Status, tc.PathOrID, tc.Scope, tc.Category) {
			res = append(res, tc)
		}
	}
	return res
}

// GetVisibleHealthViolations returns health violations matching active search query.
func (m *UIModel) GetVisibleHealthViolations() []HealthViolationRow {
	if m.SearchQuery == "" {
		return m.HealthViolations
	}
	var res []HealthViolationRow
	for _, v := range m.HealthViolations {
		if m.matchesQuery(v.ObjectID, v.Kind, v.Severity, v.Category, v.Message, v.Path) {
			res = append(res, v)
		}
	}
	return res
}

// GetVisiblePriorityPlans returns priority plans matching active search query.
func (m *UIModel) GetVisiblePriorityPlans() []PMPlanRow {
	if m.SearchQuery == "" {
		return m.PriorityPlans
	}
	var res []PMPlanRow
	for _, p := range m.PriorityPlans {
		if m.matchesQuery(p.ID, p.Title, p.Status, strings.Join(p.Workstreams, " ")) {
			res = append(res, p)
		}
	}
	return res
}

// GetVisibleBlockers returns active risks/blockers matching active search query.
func (m *UIModel) GetVisibleBlockers() []PMBlockerRow {
	if m.SearchQuery == "" {
		return m.Blockers
	}
	var res []PMBlockerRow
	for _, b := range m.Blockers {
		if m.matchesQuery(b.ID, b.Title, b.Impact, b.Status, b.Severity) {
			res = append(res, b)
		}
	}
	return res
}

// GetCurrentRowCount returns the number of selectable rows in the active tab.
func (m *UIModel) GetCurrentRowCount() int {
	switch m.ActiveTab {
	case TabState:
		return len(m.GetVisibleMutations())
	case TabAudit:
		return len(m.GetVisibleAuditEvents())
	case TabSwarm:
		return len(m.GetVisibleInboxItems())
	case TabPM:
		return len(m.GetVisiblePriorityPlans()) + len(m.GetVisibleBlockers()) + len(m.GetVisibleBacklog()) + len(m.GetVisibleTechnicalDebt())
	case TabMetrics:
		return len(m.GetVisibleCommandMetrics())
	case TabScheduler:
		return len(m.GetVisibleSchedulerJobs())
	case TabQA:
		return len(m.GetVisibleTestCases())
	case TabHealth:
		return len(m.GetVisibleHealthViolations())
	default:
		return 0
	}
}

// OpenSelectedItemDetail constructs an ItemDetailModel for the currently selected row in the active tab.
func (m *UIModel) OpenSelectedItemDetail() {
	idx := m.SelectedIndex
	if idx < 0 {
		return
	}

	switch m.ActiveTab {
	case TabState:
		m.openStateDetail(idx)
	case TabAudit:
		m.openAuditDetail(idx)
	case TabSwarm:
		m.openSwarmInboxDetail(idx)
	case TabPM:
		m.openPMDetail(idx)
	case TabMetrics:
		m.openMetricsDetail(idx)
	case TabScheduler:
		m.openSchedulerDetail(idx)
	case TabQA:
		m.openQADetail(idx)
	case TabHealth:
		m.openHealthDetail(idx)
	}
}

func (m *UIModel) openStateDetail(idx int) {
	mutations := m.GetVisibleMutations()
	if idx >= len(mutations) {
		return
	}
	mut := mutations[idx]
	tStr := "--"
	if mut.CreatedAt > 0 {
		tStr = time.Unix(mut.CreatedAt, 0).Format("2006-01-02 15:04:05")
	}
	details := []string{
		fmt.Sprintf("Event Type    : %s", mut.ChangeType),
		fmt.Sprintf("Object Target : %s", mut.ObjectRef),
		fmt.Sprintf("Recorded At   : %s", tStr),
	}
	if mut.DiffSummary != "" {
		details = append(details, fmt.Sprintf("Diff Summary  : %s", mut.DiffSummary))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:      "state_mutation",
		ID:        mut.ID,
		Status:    mut.ChangeType,
		Title:     mut.ObjectRef,
		Timestamp: tStr,
		Actor:     mut.Actor,
		Summary:   mut.DiffSummary,
		Details:   details,
	}
}

func (m *UIModel) openAuditDetail(idx int) {
	audits := m.GetVisibleAuditEvents()
	if idx >= len(audits) {
		return
	}
	aud := audits[idx]
	tStr := "--"
	if aud.CreatedAt > 0 {
		tStr = time.Unix(aud.CreatedAt, 0).Format("2006-01-02 15:04:05")
	}
	act := aud.CreatedBy
	if act == "" {
		act = aud.Actor
	}
	details := []string{
		fmt.Sprintf("Actor         : %s", act),
		fmt.Sprintf("Operation     : %s", aud.Operation),
		fmt.Sprintf("Object Ref    : %s", aud.ObjectRef),
		fmt.Sprintf("Change Type   : %s", aud.ChangeType),
		fmt.Sprintf("Timestamp     : %s", tStr),
	}
	if aud.DiffSummary != "" {
		details = append(details, fmt.Sprintf("Diff / Payload: %s", aud.DiffSummary))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:      "audit_event",
		ID:        aud.ID,
		Status:    aud.Operation,
		Title:     aud.ObjectRef,
		Timestamp: tStr,
		Actor:     act,
		Summary:   aud.DiffSummary,
		Details:   details,
	}
}

func (m *UIModel) openPMDetail(idx int) {
	plans := m.GetVisiblePriorityPlans()
	if idx < len(plans) {
		m.openPMPlanDetail(plans[idx])
		return
	}
	idx -= len(plans)

	blks := m.GetVisibleBlockers()
	if idx < len(blks) {
		m.openPMBlockerDetail(blks[idx])
		return
	}
	idx -= len(blks)

	backlog := m.GetVisibleBacklog()
	if idx < len(backlog) {
		m.openPMBacklogDetail(backlog[idx])
		return
	}
	idx -= len(backlog)

	debt := m.GetVisibleTechnicalDebt()
	if idx < len(debt) {
		m.openPMDebtDetail(debt[idx])
	}
}

func (m *UIModel) openPMPlanDetail(p PMPlanRow) {
	m.DetailModal = &ItemDetailModel{
		Kind:   objects.KindPriorityPlan,
		ID:     p.ID,
		Status: p.Status,
		Title:  p.Title,
		Details: []string{
			fmt.Sprintf("Plan ID       : %s", p.ID),
			fmt.Sprintf("Status        : %s", p.Status),
			fmt.Sprintf("Workstreams   : %s", strings.Join(p.Workstreams, ", ")),
			fmt.Sprintf("Backlog Units : %d", p.BLICount),
		},
	}
}

func (m *UIModel) openPMBlockerDetail(blk PMBlockerRow) {
	details := []string{
		fmt.Sprintf("Risk ID       : %s", blk.ID),
		fmt.Sprintf("Severity      : %s", blk.Severity),
		fmt.Sprintf("Status        : %s", blk.Status),
	}
	if blk.Impact != "" {
		details = append(details, fmt.Sprintf("Impact        : %s", blk.Impact))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:    objects.KindRiskBlocker,
		ID:      blk.ID,
		Status:  blk.Status,
		Title:   blk.Title,
		Details: details,
	}
}

func (m *UIModel) openPMBacklogDetail(bli PMBacklogRow) {
	claimed := bli.ClaimedBy
	if claimed == "" || claimed == "<nil>" {
		claimed = "unassigned"
	}
	plan := bli.PlanRef
	if plan == "" || plan == "<nil>" {
		plan = "none"
	}
	var lineage []string
	if plan != "none" {
		lineage = append(lineage, fmt.Sprintf("[plan %s] ➔ [%s %s]", plan, bli.ID, bli.Title))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:   objects.KindBacklogItem,
		ID:     bli.ID,
		Status: bli.Status,
		Title:  bli.Title,
		Actor:  claimed,
		Details: []string{
			fmt.Sprintf("Priority Tier : %s", bli.Priority),
			fmt.Sprintf("Workflow State: %s", bli.Status),
			fmt.Sprintf("Claimed Owner : %s", claimed),
			fmt.Sprintf("Priority Plan : %s", plan),
		},
		Lineage: lineage,
	}
}

func (m *UIModel) openPMDebtDetail(d PMDebtRow) {
	m.DetailModal = &ItemDetailModel{
		Kind:   objects.KindTechnicalDebt,
		ID:     d.ID,
		Status: d.Status,
		Title:  d.Title,
		Details: []string{
			fmt.Sprintf("Debt ID       : %s", d.ID),
			fmt.Sprintf("Category      : %s", d.Category),
			fmt.Sprintf("Priority      : %s", d.Priority),
			fmt.Sprintf("Workflow State: %s", d.Status),
		},
	}
}

func (m *UIModel) openMetricsDetail(idx int) {
	cmdMetrics := m.GetVisibleCommandMetrics()
	if idx >= len(cmdMetrics) {
		return
	}
	cm := cmdMetrics[idx]
	m.DetailModal = &ItemDetailModel{
		Kind:      objects.KindCommandMetric,
		ID:        cm.ID,
		Status:    cm.Status,
		Title:     cm.CommandName,
		Timestamp: cm.LastRunAt,
		Details: []string{
			fmt.Sprintf("Command Name  : %s", cm.CommandName),
			fmt.Sprintf("Invocations   : %d", cm.ExecCount),
			fmt.Sprintf("Duration      : %s", cm.AvgDuration),
			fmt.Sprintf("Last Execution: %s", cm.LastRunAt),
			fmt.Sprintf("Status        : %s", cm.Status),
		},
	}
}

func (m *UIModel) openSchedulerDetail(idx int) {
	jobs := m.GetVisibleSchedulerJobs()
	if idx >= len(jobs) {
		return
	}
	job := jobs[idx]
	details := []string{
		fmt.Sprintf("Job Title     : %s", job.Title),
		fmt.Sprintf("Category      : %s", job.Category),
		fmt.Sprintf("Job Type      : %s", job.JobType),
		fmt.Sprintf("Trigger Type  : %s", job.TriggerType),
		fmt.Sprintf("Execution Mode: %s", job.ExecutionMode),
		fmt.Sprintf("Max Runtime   : %d seconds", job.MaxRuntimeSec),
		fmt.Sprintf("Cron Schedule : %s", job.Schedule),
		fmt.Sprintf("Last Executed : %s", job.LastRunAt),
		fmt.Sprintf("Next Scheduled: %s", job.NextRunAt),
		fmt.Sprintf("Job Status    : %s", job.Status),
	}
	if job.Command != "" {
		cmdStr := job.Command
		if len(job.CommandArgs) > 0 {
			cmdStr += " " + strings.Join(job.CommandArgs, " ")
		}
		details = append(details, fmt.Sprintf("Command Exec  : %s", cmdStr))
	}
	if job.LastError != "" {
		details = append(details, fmt.Sprintf("Last Error    : %s", job.LastError))
	}
	actions := []string{
		"Trigger Now   : Press [t] to enqueue immediate execution",
		"Trigger Delay : Press [d] to enqueue execution with 10s delay",
	}
	m.DetailModal = &ItemDetailModel{
		Kind:      objects.KindSchedulerJob,
		ID:        job.ID,
		Status:    job.Status,
		Title:     job.Title,
		Timestamp: job.LastRunAt,
		Summary:   job.Description,
		Details:   details,
		Criteria:  actions,
	}
}

func (m *UIModel) openQADetail(idx int) {
	testCases := m.GetVisibleTestCases()
	if idx >= len(testCases) {
		return
	}
	tc := testCases[idx]
	details := []string{
		fmt.Sprintf("Scope / Suite : %s (%s)", tc.Scope, tc.Category),
		fmt.Sprintf("Target File   : %s", tc.PathOrID),
		fmt.Sprintf("Criteria State: %d / %d satisfied (%d open)", tc.CompletedCriteria, tc.TotalCriteria, tc.RemainingOpenCount),
	}

	var lineageStrs []string
	if tc.Lineage != nil {
		if tc.Lineage.RootObject != nil {
			lineageStrs = append(lineageStrs, fmt.Sprintf("Root Object : [%s %s] %s", tc.Lineage.RootObject.Kind, tc.Lineage.RootObject.ID, tc.Lineage.RootObject.Title))
		}
		for _, req := range tc.Lineage.Requirements {
			lineageStrs = append(lineageStrs, fmt.Sprintf("Requirement : [%s %s] %s", req.Kind, req.ID, req.Title))
		}
		for _, bli := range tc.Lineage.BacklogItems {
			lineageStrs = append(lineageStrs, fmt.Sprintf("Backlog Item: [%s %s] %s", bli.Kind, bli.ID, bli.Title))
		}
		if tc.Lineage.IsIntact {
			lineageStrs = append(lineageStrs, "Lineage Chain: "+strutil.GlyphSuccess+" INTACT (Full downward traceability confirmed)")
		} else {
			lineageStrs = append(lineageStrs, fmt.Sprintf("Lineage Chain: "+strutil.GlyphFailure+" BROKEN (%s)", tc.Lineage.BrokenReason))
		}
	}

	var critStrs []string
	for _, cr := range tc.Criteria {
		satTime := "--"
		if !cr.LastSatisfied.IsZero() {
			satTime = cr.LastSatisfied.Format("2006-01-02 15:04:05")
		}
		critStrs = append(critStrs, fmt.Sprintf("[%s] %s (status: %s, satisfied: %s)", cr.ID, cr.Description, cr.Status, satTime))
	}

	m.DetailModal = &ItemDetailModel{
		Kind:     objects.KindTestCase,
		ID:       tc.ID,
		Status:   tc.Status,
		Title:    tc.Title,
		Details:  details,
		Lineage:  lineageStrs,
		Criteria: critStrs,
	}
}

func (m *UIModel) openHealthDetail(idx int) {
	violations := m.GetVisibleHealthViolations()
	if idx >= len(violations) {
		return
	}
	v := violations[idx]
	details := []string{
		fmt.Sprintf("Violation Tier: Tier %d (%s)", v.Tier, v.Severity),
		fmt.Sprintf("Category      : %s", v.Category),
		fmt.Sprintf("Object Target : [%s] %s", v.Kind, v.ObjectID),
		fmt.Sprintf("Full Message  : %s", v.Message),
		fmt.Sprintf("Auto-Fixable  : %v", v.AutoFixable),
		fmt.Sprintf("CAS File Path : %s", v.Path),
	}
	var actions []string
	if v.AutoFixable {
		actions = append(actions, "Remediation  : Press [a] in Health Tab to run batch auto-fix")
	} else {
		actions = append(actions, fmt.Sprintf("Remediation  : Run '%s' for targeted diagnosis", paths.CLIInvocation("system check "+v.ObjectID)))
	}
	m.DetailModal = &ItemDetailModel{
		Kind:     v.Kind,
		ID:       v.ObjectID,
		Status:   v.Severity,
		Title:    v.ObjectID,
		Summary:  v.Message,
		Details:  details,
		Criteria: actions,
	}
}
