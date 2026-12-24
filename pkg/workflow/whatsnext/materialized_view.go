package whatsnext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/accumulator"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultStalenessTolerance is the maximum duration before a materialized view is flagged stale.
	DefaultStalenessTolerance = 2 * time.Minute

	// MaterializedViewSchemaVersion defines the schema for whats_next_lite.json.
	MaterializedViewSchemaVersion = "whats_next_lite_v1"

	// maxRecentEventsCapacity caps the retained event summaries in the materialized view.
	maxRecentEventsCapacity = 20
)

// WhatsNextLiteFilePath returns the canonical path to the materialized view projection.
func WhatsNextLiteFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "whats_next_lite.json")
}

// PlanNode represents an in-memory tracked priority plan.
type PlanNode struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Status      string   `json:"status"`
	ActiveOrder int      `json:"active_order"`
	PersonaRefs []string `json:"persona_refs,omitempty"`
	Shaped      bool     `json:"shaped,omitempty"`
}

// BacklogNode represents an in-memory tracked backlog item.
type BacklogNode struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Status          string   `json:"status"`
	PriorityPlanRef string   `json:"priority_plan_ref"`
	PersonaRefs     []string `json:"persona_refs,omitempty"`
}

// TaskNode represents an in-memory tracked agent task.
type TaskNode struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Status             string `json:"status"`
	AssigneePersonaRef string `json:"assignee_persona_ref"`
	PipelineRef        string `json:"pipeline_ref,omitempty"`
}

// CVSNode represents an active or paused convergence session.
type CVSNode struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	CurrentPhase string `json:"current_phase"`
	Status       string `json:"status"`
}

// ActiveTaskNode describes a seat's active or best proposed task.
type ActiveTaskNode struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
}

// WhatsNextEventSummary records recent lifecycle events in the projection.
type WhatsNextEventSummary struct {
	Timestamp time.Time `json:"timestamp"`
	EventType string    `json:"event_type"`
	ObjectID  string    `json:"object_id,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Message   string    `json:"message"`
}

// WhatsNextLitePayload represents the zero-cost materialized state persisted to disk.
type WhatsNextLitePayload struct {
	SchemaVersion           string                     `json:"schema_version"`
	MaterializedAt          time.Time                  `json:"materialized_at"`
	Stale                   bool                       `json:"stale,omitempty"`
	Recovering              bool                       `json:"recovering,omitempty"`
	DegradedReason          string                     `json:"degraded_reason,omitempty"`
	LeadPlan                *WhatsNextPriorityPlan     `json:"lead_plan,omitempty"`
	ActivePlans             []WhatsNextPriorityPlan    `json:"active_plans,omitempty"`
	BacklogCountsByPlan     map[string]map[string]int  `json:"backlog_counts_by_plan,omitempty"`
	TotalBacklogCounts      map[string]int             `json:"total_backlog_counts,omitempty"`
	RunwayDepth             int                        `json:"runway_depth"`
	IsRunwayDepleted        bool                       `json:"is_runway_depleted"`
	ConvergenceSessions     []WhatsNextCVSRow          `json:"convergence_sessions,omitempty"`
	ActiveTasksByAssignee   map[string]*ActiveTaskNode `json:"active_tasks_by_assignee,omitempty"`
	AgentInstructionsByPlan map[string]string          `json:"agent_instructions_by_plan,omitempty"`
	PackagingCuesByPlan     map[string]string          `json:"packaging_cues_by_plan,omitempty"`
	RecentEvents            []WhatsNextEventSummary    `json:"recent_events,omitempty"`
	Plans                   []*PlanNode                `json:"plans,omitempty"`
	Backlogs                []*BacklogNode             `json:"backlogs,omitempty"`
	Tasks                   []*TaskNode                `json:"tasks,omitempty"`
}

// Global debounced reconciler state across goroutines.
var (
	isReconciling uint32
)

// WhatsNextMaterializedView maintains the reactive in-memory execution graph.
type WhatsNextMaterializedView struct {
	mu                     sync.RWMutex
	walWG                  sync.WaitGroup
	projectRoot            string
	plans                  map[string]*PlanNode
	backlogs               map[string]*BacklogNode
	tasks                  map[string]*TaskNode
	cvsSessions            map[string]*CVSNode
	hasNonStarterStrategic bool
	recentEvents           []WhatsNextEventSummary
	lastUpdated            time.Time
	engine                 *accumulator.Engine[*WhatsNextLitePayload]
}

// NewWhatsNextMaterializedView initializes an empty in-memory view.
func NewWhatsNextMaterializedView(projectRoot string) *WhatsNextMaterializedView {
	view := &WhatsNextMaterializedView{
		projectRoot:  projectRoot,
		plans:        make(map[string]*PlanNode),
		backlogs:     make(map[string]*BacklogNode),
		tasks:        make(map[string]*TaskNode),
		cvsSessions:  make(map[string]*CVSNode),
		recentEvents: make([]WhatsNextEventSummary, 0, maxRecentEventsCapacity),
		lastUpdated:  time.Now(),
	}
	spec := accumulator.AccumulatorSpec{
		Name:               "whats_next",
		SchemaVersion:      MaterializedViewSchemaVersion,
		ProjectRoot:        projectRoot,
		StoragePath:        WhatsNextLiteFilePath(projectRoot),
		StalenessTolerance: DefaultStalenessTolerance,
	}
	if eng, err := accumulator.NewEngine[*WhatsNextLitePayload](spec, view); err == nil {
		view.engine = eng
	}
	return view
}

// Name satisfies accumulator.Accumulator interface.
func (v *WhatsNextMaterializedView) Name() string {
	return "whats_next"
}

// DefaultPayload satisfies accumulator.Accumulator interface.
func (v *WhatsNextMaterializedView) DefaultPayload() *WhatsNextLitePayload {
	return &WhatsNextLitePayload{
		SchemaVersion:           MaterializedViewSchemaVersion,
		MaterializedAt:          time.Now().UTC(),
		Stale:                   true,
		Recovering:              true,
		DegradedReason:          "cold_boot_materialized_projection_missing",
		BacklogCountsByPlan:     make(map[string]map[string]int),
		TotalBacklogCounts:      make(map[string]int),
		ActivePlans:             make([]WhatsNextPriorityPlan, 0),
		Plans:                   make([]*PlanNode, 0),
		Backlogs:                make([]*BacklogNode, 0),
		Tasks:                   make([]*TaskNode, 0),
		ActiveTasksByAssignee:   make(map[string]*ActiveTaskNode),
		AgentInstructionsByPlan: make(map[string]string),
		PackagingCuesByPlan:     make(map[string]string),
	}
}

// ApplyEvent satisfies accumulator.Accumulator interface.
func (v *WhatsNextMaterializedView) ApplyEvent(ev *lifecycle.LifecycleEvent) bool {
	v.ApplyLifecycleEvent(ev)
	return true
}

// BuildPayload satisfies accumulator.Accumulator interface.
func (v *WhatsNextMaterializedView) BuildPayload() *WhatsNextLitePayload {
	return v.BuildPayloadLocked()
}

// ScanFromStorage satisfies accumulator.Accumulator interface.
func (v *WhatsNextMaterializedView) ScanFromStorage(ctx context.Context, sp storage.ObjectStorageProvider) error {
	secCtx := pkgctx.NewSystemSecurityContext()
	return v.ScanFromStorageWithSecurity(ctx, sp, secCtx)
}

// Engine returns the underlying generic accumulator engine.
func (v *WhatsNextMaterializedView) Engine() *accumulator.Engine[*WhatsNextLitePayload] {
	return v.engine
}

// ---------------------------------------------------------------------------
// Pure Static Execution Predicates
// ---------------------------------------------------------------------------

// EvaluatePhiLead selects the lead priority plan based on execution priority:
// In-progress > shovel-ready (ordered by active_order asc) > grooming.
func EvaluatePhiLead(plans []*PlanNode, targetPersonaIDs []string) (*PlanNode, []*PlanNode) {
	if len(plans) == 0 {
		return nil, nil
	}

	filtered := excludeStarterPlanIfRealExists(plans)
	matched := collectMatchedPlans(filtered, targetPersonaIDs)
	if len(matched) == 0 {
		return nil, nil
	}

	sort.SliceStable(matched, func(i, j int) bool {
		return comparePlanNodes(matched[i], matched[j])
	})

	return matched[0], matched
}

func hasMatchingPersonaRef(refs, targetPersonaIDs []string) bool {
	if len(targetPersonaIDs) == 0 || len(refs) == 0 {
		return true
	}
	for _, target := range targetPersonaIDs {
		for _, ref := range refs {
			if ref == target {
				return true
			}
		}
	}
	return false
}

// excludeStarterPlanIfRealExists excludes the starter onboarding plan before eligibility/status
// filtering whenever any non-starter plan exists, so an active starter plan never hijacks
// whats-next ahead of a user's planned/originated plan.
func excludeStarterPlanIfRealExists(plans []*PlanNode) []*PlanNode {
	hasNonStarter := false
	for _, p := range plans {
		if strings.TrimSpace(p.ID) == "" || p.ID == defaultAlphaPriorityPlanID || strings.TrimSpace(p.Title) == "" {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(p.Status))
		if st == objects.ObjectStatusArchived || st == "cancelled" {
			continue
		}
		hasNonStarter = true
		break
	}
	if !hasNonStarter {
		return plans
	}
	realOnly := make([]*PlanNode, 0, len(plans))
	for _, p := range plans {
		if p.ID != defaultAlphaPriorityPlanID {
			realOnly = append(realOnly, p)
		}
	}
	return realOnly
}

func isEarlyStagePlanStatus(st string) bool {
	switch st {
	case objects.ObjectStatusPlanned, objects.ObjectStatusOriginated, "draft", "proposed":
		return true
	default:
		return false
	}
}

func collectMatchedPlans(plans []*PlanNode, targetPersonaIDs []string) []*PlanNode {
	var matched []*PlanNode
	for _, p := range plans {
		if strings.TrimSpace(p.Title) == "" {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(p.Status))
		if isEarlyStagePlanStatus(st) || !objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, p.Status) {
			continue
		}
		if hasMatchingPersonaRef(p.PersonaRefs, targetPersonaIDs) {
			matched = append(matched, p)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	for _, p := range plans {
		if strings.TrimSpace(p.Title) == "" {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(p.Status))
		if isEarlyStagePlanStatus(st) && hasMatchingPersonaRef(p.PersonaRefs, targetPersonaIDs) {
			matched = append(matched, p)
		}
	}
	return matched
}

func comparePlanNodes(pi, pj *PlanNode) bool {
	ri := rankPlanStatus(pi.Status)
	rj := rankPlanStatus(pj.Status)
	if ri != rj {
		return ri < rj
	}
	if pi.ActiveOrder != pj.ActiveOrder {
		// For in_progress plans, active_order is unset (0) by invariant rule,
		// which represents top-of-stack execution priority (0 wins).
		if pi.Status == objects.ObjectStatusInProgress && pj.Status == objects.ObjectStatusInProgress {
			return pi.ActiveOrder < pj.ActiveOrder
		}
		if pi.ActiveOrder == 0 {
			return false
		}
		if pj.ActiveOrder == 0 {
			return true
		}
		return pi.ActiveOrder < pj.ActiveOrder
	}
	return pi.ID < pj.ID
}

func rankPlanStatus(status string) int {
	switch strings.ToLower(status) {
	case objects.ObjectStatusInProgress:
		return 1
	case objects.ObjectStatusActive, "shovel_ready":
		return 2
	case objects.ObjectStatusGrooming:
		return 3
	case objects.ObjectStatusPlanned:
		return 4
	case objects.ObjectStatusOriginated:
		return 5
	default:
		return 6
	}
}

// EvaluatePhiCounts calculates O(1) backlog counts by status per plan and aggregate.
func EvaluatePhiCounts(backlogs []*BacklogNode, targetPlanIDs []string, targetPersonaIDs []string) (map[string]map[string]int, map[string]int) {
	byPlan := make(map[string]map[string]int)
	total := make(map[string]int)

	planFilter := make(map[string]bool, len(targetPlanIDs))
	for _, pid := range targetPlanIDs {
		planFilter[pid] = true
	}

	hasPersonaMatch := func(b *BacklogNode) bool {
		return hasMatchingPersonaRef(b.PersonaRefs, targetPersonaIDs)
	}

	for _, b := range backlogs {
		if len(targetPlanIDs) > 0 && !planFilter[b.PriorityPlanRef] {
			continue
		}
		if !hasPersonaMatch(b) {
			continue
		}

		st := strings.ToLower(strings.TrimSpace(b.Status))
		if st == "" {
			st = "unknown"
		}

		if _, ok := byPlan[b.PriorityPlanRef]; !ok {
			byPlan[b.PriorityPlanRef] = make(map[string]int)
		}
		byPlan[b.PriorityPlanRef][st]++
		total[st]++
	}

	return byPlan, total
}

// EvaluatePhiHunger derives agent instruction and packaging cue from backlog status counts.
func EvaluatePhiHunger(counts map[string]int, plan *PlanNode) (string, string) {
	if counts == nil {
		counts = map[string]int{}
	}

	totalWork := counts["in_progress"] + counts["verifying"] + counts["testing"] + counts["planned"] + counts["blocked"] + counts["validated"] + counts["exploring"]
	var instruction string
	switch {
	case totalWork == 0 && counts["completed"] > 0:
		instruction = "shutdown"
	case counts["in_progress"] > 0:
		instruction = "continue"
	case counts["verifying"] > 0 || counts["testing"] > 0:
		instruction = "execute_tests"
	case totalWork == 0:
		instruction = "shutdown"
	default:
		instruction = "continue"
	}

	var cue string
	if plan != nil {
		cue = PriorityPlanPackagingCue(plan.ID, plan.Title, plan.Status, counts)
	}

	return instruction, cue
}

// EvaluatePhiDispatch maps active or candidate tasks to assignees (in_progress > proposed).
func EvaluatePhiDispatch(tasks []*TaskNode) map[string]*ActiveTaskNode {
	out := make(map[string]*ActiveTaskNode)
	for _, t := range tasks {
		if t.AssigneePersonaRef == "" {
			continue
		}
		st := strings.ToLower(t.Status)
		if st != objects.ObjectStatusInProgress && st != objects.ObjectStatusProposed {
			continue
		}

		existing, exists := out[t.AssigneePersonaRef]
		if !exists {
			out[t.AssigneePersonaRef] = &ActiveTaskNode{ID: t.ID, Status: t.Status, Title: t.Title}
			continue
		}

		// in_progress wins over proposed
		if existing.Status != objects.ObjectStatusInProgress && st == objects.ObjectStatusInProgress {
			out[t.AssigneePersonaRef] = &ActiveTaskNode{ID: t.ID, Status: t.Status, Title: t.Title}
		}
	}
	return out
}

// EvaluatePhiRunway counts priority plans in active, in_progress, shovel_ready, or grooming.
func EvaluatePhiRunway(plans []*PlanNode) int {
	depth := 0
	for _, p := range plans {
		switch strings.ToLower(p.Status) {
		case objects.ObjectStatusActive, objects.ObjectStatusInProgress, "shovel_ready", objects.ObjectStatusGrooming:
			depth++
		}
	}
	return depth
}

// ---------------------------------------------------------------------------
// Storage Scanning & Graph Maintenance
// ---------------------------------------------------------------------------

// ScanFromStorageWithSecurity populates the in-memory execution graph from storage and rebuilds the projection.
func (v *WhatsNextMaterializedView) ScanFromStorageWithSecurity(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.scanPlansLocked(ctx, sp, secCtx); err != nil {
		return err
	}
	v.hasNonStarterStrategic = HasNonStarterStrategicObjects(ctx, sp)
	if err := v.scanBacklogsLocked(ctx, sp, secCtx); err != nil {
		return err
	}
	v.scanSessionsLocked(ctx, sp, secCtx)
	v.scanTasksLocked(ctx, sp, secCtx)

	v.lastUpdated = time.Now()
	return nil
}

func (v *WhatsNextMaterializedView) scanPlansLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) error {
	planRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindPriorityPlan).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
		Build())
	if err != nil {
		return fmt.Errorf("list priority plans: %w", err)
	}
	v.plans = make(map[string]*PlanNode, len(planRes.Objects))
	for _, obj := range planRes.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == "" {
			continue
		}
		title, _ := obj[objects.FieldKeyTitle].(string)
		status, _ := obj[objects.FieldKeyStatus].(string)
		order := 0
		if oVal, ok := obj[objects.FieldKeyActiveOrder].(int); ok {
			order = oVal
		} else if oVal, ok := obj[objects.FieldKeyActiveOrder].(float64); ok {
			order = int(oVal)
		}
		personaRefs := lifecycle.StringRefsFromAny(obj[objects.FieldKeyPersonaRefs])
		shaped, _ := obj["shaped"].(bool)
		v.plans[id] = &PlanNode{
			ID:          id,
			Title:       title,
			Status:      status,
			ActiveOrder: order,
			PersonaRefs: personaRefs,
			Shaped:      shaped,
		}
	}
	return nil
}

func (v *WhatsNextMaterializedView) scanBacklogsLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) error {
	bliRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindBacklogItem).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPersonaRefs).
		Build())
	if err != nil {
		return fmt.Errorf("list backlog items: %w", err)
	}
	v.backlogs = make(map[string]*BacklogNode, len(bliRes.Objects))
	for _, obj := range bliRes.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == "" {
			continue
		}
		title, _ := obj[objects.FieldKeyTitle].(string)
		status, _ := obj[objects.FieldKeyStatus].(string)
		planRef, _ := obj[objects.FieldKeyPriorityPlanRef].(string)
		personaRefs := lifecycle.StringRefsFromAny(obj[objects.FieldKeyPersonaRefs])
		v.backlogs[id] = &BacklogNode{
			ID:              id,
			Title:           title,
			Status:          status,
			PriorityPlanRef: planRef,
			PersonaRefs:     personaRefs,
		}
	}
	return nil
}

func (v *WhatsNextMaterializedView) scanSessionsLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) {
	cvsRes, err := sp.List(ctx, secCtx, nil, storage.NewQueryBuilder(objects.KindConvergenceSession).
		StatusIn("active", "paused").
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyCurrentPhase, objects.FieldKeyStatus).
		Build())
	if err != nil {
		return
	}
	v.cvsSessions = make(map[string]*CVSNode, len(cvsRes.Objects))
	for _, obj := range cvsRes.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == "" {
			continue
		}
		st, _ := obj[objects.FieldKeyStatus].(string)
		title, _ := obj[objects.FieldKeyTitle].(string)
		phase, _ := obj[objects.FieldKeyCurrentPhase].(string)
		v.cvsSessions[id] = &CVSNode{
			ID:           id,
			Title:        title,
			CurrentPhase: phase,
			Status:       st,
		}
	}
}

func (v *WhatsNextMaterializedView) scanTasksLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) {
	taskRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindAgentTask).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyAssigneePersonaRef, objects.FieldKeyPipelineRef).
		Build())
	if err != nil {
		return
	}
	v.tasks = make(map[string]*TaskNode, len(taskRes.Objects))
	for _, obj := range taskRes.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == "" {
			continue
		}
		title, _ := obj[objects.FieldKeyTitle].(string)
		status, _ := obj[objects.FieldKeyStatus].(string)
		assignee, _ := obj[objects.FieldKeyAssigneePersonaRef].(string)
		pRef, _ := obj[objects.FieldKeyPipelineRef].(string)
		v.tasks[id] = &TaskNode{
			ID:                 id,
			Title:              title,
			Status:             status,
			AssigneePersonaRef: assignee,
			PipelineRef:        pRef,
		}
	}
}

// ApplyLifecycleEvent incrementally updates the in-memory execution graph from a WAL event.
func (v *WhatsNextMaterializedView) ApplyLifecycleEvent(ev *lifecycle.LifecycleEvent) {
	if ev == nil {
		return
	}
	ts := ev.Timestamp()

	v.mu.Lock()
	defer v.mu.Unlock()

	switch ev.EventType {
	case lifecycle.EventTypeStatusTransition:
		switch strings.ToLower(ev.Kind) {
		case objects.KindPriorityPlan:
			if p, exists := v.plans[ev.ID]; exists {
				p.Status = ev.ToStatus
			} else {
				v.plans[ev.ID] = &PlanNode{
					ID:     ev.ID,
					Status: ev.ToStatus,
				}
			}
			v.appendRecentEventLocked(WhatsNextEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				ObjectID:  ev.ID,
				Kind:      objects.KindPriorityPlan,
				Message:   fmt.Sprintf("PLAN %s: %s -> %s", ev.ID, ev.FromStatus, ev.ToStatus),
			})

		case objects.KindBacklogItem:
			if b, exists := v.backlogs[ev.ID]; exists {
				b.Status = ev.ToStatus
			} else {
				v.backlogs[ev.ID] = &BacklogNode{
					ID:     ev.ID,
					Status: ev.ToStatus,
				}
			}
			v.appendRecentEventLocked(WhatsNextEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				ObjectID:  ev.ID,
				Kind:      objects.KindBacklogItem,
				Message:   fmt.Sprintf("BLI %s: %s -> %s", ev.ID, ev.FromStatus, ev.ToStatus),
			})

		case objects.KindAgentTask:
			if t, exists := v.tasks[ev.ID]; exists {
				t.Status = ev.ToStatus
			} else {
				v.tasks[ev.ID] = &TaskNode{
					ID:     ev.ID,
					Status: ev.ToStatus,
				}
			}
			v.appendRecentEventLocked(WhatsNextEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				ObjectID:  ev.ID,
				Kind:      objects.KindAgentTask,
				Message:   fmt.Sprintf("TASK %s: %s -> %s", ev.ID, ev.FromStatus, ev.ToStatus),
			})

		case objects.KindConvergenceSession:
			if c, exists := v.cvsSessions[ev.ID]; exists {
				c.Status = ev.ToStatus
			} else {
				v.cvsSessions[ev.ID] = &CVSNode{
					ID:     ev.ID,
					Status: ev.ToStatus,
				}
			}
		}
	}

	v.lastUpdated = time.Now()
}

func (v *WhatsNextMaterializedView) appendRecentEventLocked(ev WhatsNextEventSummary) {
	v.recentEvents = append(v.recentEvents, ev)
	if len(v.recentEvents) > maxRecentEventsCapacity {
		v.recentEvents = v.recentEvents[len(v.recentEvents)-maxRecentEventsCapacity:]
	}
}

// BuildPayloadLocked creates a snapshot payload from the current graph state.
func (v *WhatsNextMaterializedView) BuildPayloadLocked() *WhatsNextLitePayload {
	plansList := make([]*PlanNode, 0, len(v.plans))
	for _, p := range v.plans {
		if v.hasNonStarterStrategic && p.ID == defaultAlphaPriorityPlanID {
			continue
		}
		plansList = append(plansList, p)
	}

	sort.Slice(plansList, func(i, j int) bool {
		return plansList[i].ID < plansList[j].ID
	})

	lead, ranked := EvaluatePhiLead(plansList, nil)

	activePlans := make([]WhatsNextPriorityPlan, 0, len(ranked))
	for _, p := range ranked {
		if strings.TrimSpace(p.Title) == "" {
			continue
		}
		activePlans = append(activePlans, WhatsNextPriorityPlan{
			ID:     p.ID,
			Title:  p.Title,
			Status: p.Status,
		})
	}

	var leadPlanSumm *WhatsNextPriorityPlan
	if lead != nil {
		leadPlanSumm = &WhatsNextPriorityPlan{
			ID:     lead.ID,
			Title:  lead.Title,
			Status: lead.Status,
		}
	}

	backlogsList := make([]*BacklogNode, 0, len(v.backlogs))
	for _, b := range v.backlogs {
		backlogsList = append(backlogsList, b)
	}
	sort.Slice(backlogsList, func(i, j int) bool {
		return backlogsList[i].ID < backlogsList[j].ID
	})

	byPlan, total := EvaluatePhiCounts(backlogsList, nil, nil)

	tasksList := make([]*TaskNode, 0, len(v.tasks))
	for _, t := range v.tasks {
		tasksList = append(tasksList, t)
	}
	sort.Slice(tasksList, func(i, j int) bool {
		return tasksList[i].ID < tasksList[j].ID
	})
	dispatch := EvaluatePhiDispatch(tasksList)

	depth := EvaluatePhiRunway(plansList)

	cvsList := make([]WhatsNextCVSRow, 0, len(v.cvsSessions))
	for _, c := range v.cvsSessions {
		cvsList = append(cvsList, WhatsNextCVSRow{
			ID:           c.ID,
			Title:        c.Title,
			CurrentPhase: c.CurrentPhase,
			Status:       c.Status,
		})
	}
	sort.Slice(cvsList, func(i, j int) bool {
		return cvsList[i].ID < cvsList[j].ID
	})

	instructionsByPlan := make(map[string]string)
	packagingCues := make(map[string]string)
	for _, p := range ranked {
		inst, cue := EvaluatePhiHunger(byPlan[p.ID], p)
		instructionsByPlan[p.ID] = inst
		packagingCues[p.ID] = cue
	}

	return &WhatsNextLitePayload{
		SchemaVersion:           MaterializedViewSchemaVersion,
		MaterializedAt:          v.lastUpdated,
		LeadPlan:                leadPlanSumm,
		ActivePlans:             activePlans,
		Plans:                   plansList,
		Backlogs:                backlogsList,
		Tasks:                   tasksList,
		BacklogCountsByPlan:     byPlan,
		TotalBacklogCounts:      total,
		RunwayDepth:             depth,
		IsRunwayDepleted:        depth <= 1,
		ConvergenceSessions:     cvsList,
		ActiveTasksByAssignee:   dispatch,
		AgentInstructionsByPlan: instructionsByPlan,
		PackagingCuesByPlan:     packagingCues,
		RecentEvents:            v.recentEvents,
	}
}

// SaveToLiteFile atomically serializes the payload to .zqk/state/whats_next_lite.json via the accumulator Engine.
func (v *WhatsNextMaterializedView) SaveToLiteFile() error {
	if v.engine != nil {
		v.engine.SetLastUpdated(v.lastUpdated)
		return v.engine.SaveToLiteFile()
	}

	v.mu.RLock()
	payload := v.BuildPayloadLocked()
	v.mu.RUnlock()

	targetPath := WhatsNextLiteFilePath(v.projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(targetPath)); err != nil {
		return fmt.Errorf("mkdir .zqk/state: %w", err)
	}
	if info, lstatErr := fileutil.Lstat(targetPath); lstatErr == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular whats_next_lite file %s", targetPath)
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal whats_next_lite: %w", err)
	}

	if err := fileutil.WriteFileAtomic(targetPath, data, paths.FilePerm600); err != nil {
		return fmt.Errorf("write whats_next_lite: %w", err)
	}

	return nil
}

// LoadFromLiteFile reads the materialized payload directly from disk via the accumulator Engine.
func (v *WhatsNextMaterializedView) LoadFromLiteFile() (*WhatsNextLitePayload, error) {
	var env *accumulator.Envelope[*WhatsNextLitePayload]
	var err error
	if v.engine != nil {
		env, err = v.engine.LoadFromLiteFile()
	} else {
		targetPath := WhatsNextLiteFilePath(v.projectRoot)
		env, err = accumulator.LoadEnvelopeFromLiteFile[*WhatsNextLitePayload](targetPath, MaterializedViewSchemaVersion)
	}
	if err != nil {
		return nil, err
	}
	if env == nil || env.Payload == nil {
		return nil, fmt.Errorf("empty payload in envelope")
	}
	v.mu.Lock()
	v.lastUpdated = env.MaterializedAt
	if v.plans == nil {
		v.plans = make(map[string]*PlanNode)
	}
	if v.backlogs == nil {
		v.backlogs = make(map[string]*BacklogNode)
	}
	if v.tasks == nil {
		v.tasks = make(map[string]*TaskNode)
	}
	if v.cvsSessions == nil {
		v.cvsSessions = make(map[string]*CVSNode)
	}
	if env.Payload.LeadPlan != nil && env.Payload.LeadPlan.ID != "" {
		v.plans[env.Payload.LeadPlan.ID] = &PlanNode{
			ID:     env.Payload.LeadPlan.ID,
			Title:  env.Payload.LeadPlan.Title,
			Status: env.Payload.LeadPlan.Status,
		}
	}
	for _, p := range env.Payload.ActivePlans {
		if p.ID != "" {
			v.plans[p.ID] = &PlanNode{
				ID:     p.ID,
				Title:  p.Title,
				Status: p.Status,
			}
		}
	}
	for _, c := range env.Payload.ConvergenceSessions {
		if c.ID != "" {
			v.cvsSessions[c.ID] = &CVSNode{
				ID:           c.ID,
				Title:        c.Title,
				CurrentPhase: c.CurrentPhase,
				Status:       c.Status,
			}
		}
	}
	for _, p := range env.Payload.Plans {
		if p != nil && p.ID != "" {
			v.plans[p.ID] = p
		}
	}
	for _, b := range env.Payload.Backlogs {
		if b != nil && b.ID != "" {
			v.backlogs[b.ID] = b
		}
	}
	for _, t := range env.Payload.Tasks {
		if t != nil && t.ID != "" {
			v.tasks[t.ID] = t
		}
	}
	for assignee, t := range env.Payload.ActiveTasksByAssignee {
		if t != nil && t.ID != "" {
			v.tasks[t.ID] = &TaskNode{
				ID:                 t.ID,
				Title:              t.Title,
				Status:             t.Status,
				AssigneePersonaRef: assignee,
			}
		}
	}
	if len(env.Payload.RecentEvents) > 0 {
		v.recentEvents = append([]WhatsNextEventSummary(nil), env.Payload.RecentEvents...)
	}
	v.mu.Unlock()
	return env.Payload, nil
}

// Plans returns a snapshot of all tracked plan nodes.
func (v *WhatsNextMaterializedView) Plans() []*PlanNode {
	v.mu.RLock()
	defer v.mu.RUnlock()
	res := make([]*PlanNode, 0, len(v.plans))
	for _, p := range v.plans {
		res = append(res, p)
	}
	return res
}

// Backlogs returns a snapshot of all tracked backlog nodes.
func (v *WhatsNextMaterializedView) Backlogs() []*BacklogNode {
	v.mu.RLock()
	defer v.mu.RUnlock()
	res := make([]*BacklogNode, 0, len(v.backlogs))
	for _, b := range v.backlogs {
		res = append(res, b)
	}
	return res
}

// Tasks returns a snapshot of all tracked task nodes.
func (v *WhatsNextMaterializedView) Tasks() []*TaskNode {
	v.mu.RLock()
	defer v.mu.RUnlock()
	res := make([]*TaskNode, 0, len(v.tasks))
	for _, t := range v.tasks {
		res = append(res, t)
	}
	return res
}

// ---------------------------------------------------------------------------
// Zero-Cost Hot Path & Async Recovery Circuit Breaker
// ---------------------------------------------------------------------------

// IsPlanStatusCompleted reports whether a priority plan's status represents completion, archive, or cancellation.
func IsPlanStatusCompleted(status string) bool {
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		return false
	}
	switch st {
	case objects.ObjectStatusComplete, objects.ObjectStatusCompleted, objects.ObjectStatusArchived,
		objects.ObjectStatusCancelled, objects.ObjectStatusRejected, "done":
		return true
	default:
		return !objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, st) &&
			st != objects.ObjectStatusPlanned &&
			st != objects.ObjectStatusOriginated &&
			st != "draft" &&
			st != "proposed"
	}
}

// IsCachedPlanStale checks whether the cached priority plan has transitioned to complete,
// archived, or no longer exists in storage, or is no longer the highest active_order / execution lead plan.
func IsCachedPlanStale(ctx context.Context, sp storage.ObjectStorageProvider, plan *WhatsNextPriorityPlan) bool {
	if plan == nil || strings.TrimSpace(plan.ID) == "" {
		return false
	}
	if IsPlanStatusCompleted(plan.Status) {
		return true
	}
	if sp == nil {
		return false
	}
	secCtx := resolveWhatsNextSecurityContext(ctx)
	obj, err := sp.Read(ctx, secCtx, plan.ID)
	if err != nil || obj == nil {
		// Object was not found via Read. If storage has other priority plans, this plan no longer exists.
		res, lErr := sp.List(ctx, secCtx, nil, storage.NewQueryBuilder(objects.KindPriorityPlan).Limit(1).Build())
		if lErr == nil && len(res.Objects) > 0 {
			return true
		}
		return false
	}

	st := koi.Status(obj)
	if IsPlanStatusCompleted(st) || koi.IsArchive(obj) {
		return true
	}
	if !objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, st) &&
		st != objects.ObjectStatusPlanned &&
		st != objects.ObjectStatusOriginated &&
		st != "draft" &&
		st != "proposed" {
		return true
	}

	if plan.ID == defaultAlphaPriorityPlanID && HasNonStarterStrategicObjects(ctx, sp) {
		return true
	}

	// An in_progress plan confirmed in storage is at the top of the execution stack (rank 1).
	// Avoid redundant storage scans on the hot path when an in_progress lead plan is active.
	if st == objects.ObjectStatusInProgress && plan.Status == objects.ObjectStatusInProgress {
		return false
	}

	// Verify if plan is no longer the highest active_order / execution lead plan in storage
	res, lErr := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindPriorityPlan).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
		Build())
	if lErr == nil && len(res.Objects) > 0 {
		plansList := make([]*PlanNode, 0, len(res.Objects))
		for _, pObj := range res.Objects {
			id, _ := pObj[objects.FieldKeyID].(string)
			if id == "" {
				continue
			}
			title, _ := pObj[objects.FieldKeyTitle].(string)
			pStatus, _ := pObj[objects.FieldKeyStatus].(string)
			order := 0
			if oVal, ok := pObj[objects.FieldKeyActiveOrder].(int); ok {
				order = oVal
			} else if oVal, ok := pObj[objects.FieldKeyActiveOrder].(float64); ok {
				order = int(oVal)
			}
			personaRefs := lifecycle.StringRefsFromAny(pObj[objects.FieldKeyPersonaRefs])
			plansList = append(plansList, &PlanNode{
				ID:          id,
				Title:       title,
				Status:      pStatus,
				ActiveOrder: order,
				PersonaRefs: personaRefs,
			})
		}
		if len(plansList) > 0 {
			lead, rankedPlans := EvaluatePhiLead(plansList, nil)
			if len(rankedPlans) > 0 && lead != nil && lead.ID != plan.ID {
				return true
			}
		}
	}

	return false
}

func newBootstrapPayload(reason string) *WhatsNextLitePayload {
	return &WhatsNextLitePayload{
		SchemaVersion:       MaterializedViewSchemaVersion,
		MaterializedAt:      time.Now(),
		Stale:               true,
		Recovering:          true,
		DegradedReason:      reason,
		BacklogCountsByPlan: make(map[string]map[string]int),
		TotalBacklogCounts:  make(map[string]int),
		ActivePlans:         make([]WhatsNextPriorityPlan, 0),
		Plans:               make([]*PlanNode, 0),
		Backlogs:            make([]*BacklogNode, 0),
		Tasks:               make([]*TaskNode, 0),
	}
}

// GetOrRecoverPayload implements the strict Zero-Hot-Path-Scan Invariant.
// Hot path reads the pre-computed lite file in sub-5ms.
// If missing or stale, it serves available state with degraded flags and dispatches
// a non-blocking background reconciler to rebuild without delaying the caller.
func GetOrRecoverPayload(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string, stalenessTolerance time.Duration) (*WhatsNextLitePayload, error) {
	if stalenessTolerance <= 0 {
		stalenessTolerance = DefaultStalenessTolerance
	}

	view := NewWhatsNextMaterializedView(projectRoot)
	payload, err := view.LoadFromLiteFile()
	if err != nil || payload == nil {
		reason := "cold_boot_materialized_projection_missing"
		if errors.Is(err, os.ErrPermission) {
			reason = "materialized_projection_permission_denied"
		} else if err != nil && !fileutil.IsNotExist(err) {
			reason = fmt.Sprintf("materialized_projection_corrupted: %v", err)
		}
		bootstrap := newBootstrapPayload(reason)
		TriggerAsyncRebuild(projectRoot, sp)
		return bootstrap, nil
	}

	// Auto-invalidation check: If the cached lead plan (or first active plan) has transitioned to complete,
	// archived, or no longer exists in CAS, automatically trigger a synchronous refresh from storage so
	// callers never receive a stale completed plan.
	candidatePlan := payload.LeadPlan
	if candidatePlan == nil && len(payload.ActivePlans) > 0 {
		candidatePlan = &payload.ActivePlans[0]
	}
	if candidatePlan != nil && IsCachedPlanStale(ctx, sp, candidatePlan) {
		if sp != nil {
			secCtx := pkgctx.GetSecurityContext(ctx)
			if secCtx == nil {
				secCtx = pkgctx.NewSystemSecurityContext()
			}
			rebuildView := NewWhatsNextMaterializedView(projectRoot)
			if scanErr := rebuildView.ScanFromStorageWithSecurity(ctx, sp, secCtx); scanErr == nil {
				if saveErr := rebuildView.SaveToLiteFile(); saveErr != nil {
					logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
						Warn(fmt.Sprintf("failed to save refreshed lite file: %v", saveErr)).Log()
				}
				refreshed := rebuildView.BuildPayloadLocked()
				refreshed.Stale = false
				refreshed.Recovering = false
				refreshed.DegradedReason = ""
				return refreshed, nil
			}
		}
		payload.Stale = true
		payload.Recovering = true
		payload.DegradedReason = fmt.Sprintf("cached priority plan %s is completed or inactive", candidatePlan.ID)
		payload.LeadPlan = nil
		active := make([]WhatsNextPriorityPlan, 0, len(payload.ActivePlans))
		for _, p := range payload.ActivePlans {
			if !IsPlanStatusCompleted(p.Status) {
				active = append(active, p)
			}
		}
		payload.ActivePlans = active
		TriggerAsyncRebuild(projectRoot, sp)
		return payload, nil
	}

	age := time.Since(payload.MaterializedAt)
	if age > stalenessTolerance {
		// Inactivity-resilient watermark touch:
		// If the lifecycle WAL has not received new mutations since payload.MaterializedAt,
		// the graph is fully synchronized and quiescent. Refresh watermark without triggering
		// a redundant storage scan across CAS objects.
		walPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
		if fi, err := fileutil.Stat(walPath); err == nil && !fi.ModTime().After(payload.MaterializedAt.Add(1*time.Second)) {
			payload.MaterializedAt = time.Now().UTC()
			payload.Stale = false
			payload.Recovering = false
			payload.DegradedReason = ""
			targetPath := WhatsNextLiteFilePath(projectRoot)
			if info, lstatErr := fileutil.Lstat(targetPath); lstatErr != nil || info.Mode().IsRegular() {
				if data, errM := json.MarshalIndent(payload, "", "  "); errM == nil {
					if wErr := fileutil.WriteFileAtomic(targetPath, data, paths.FilePerm600); wErr != nil {
						// write attempted
						logging.LogSwallowedError(wErr)
					}
				}
			}
			return payload, nil
		}

		payload.Stale = true
		payload.Recovering = true
		payload.DegradedReason = fmt.Sprintf("materialized view watermark exceeds tolerance (%s > %s)", age.Round(time.Second), stalenessTolerance)
		TriggerAsyncRebuild(projectRoot, sp)
		return payload, nil
	}

	payload.Stale = false
	payload.Recovering = false
	payload.DegradedReason = ""
	return payload, nil
}

// TriggerAsyncRebuild launches a debounced background scan to rebuild the projection.
func TriggerAsyncRebuild(projectRoot string, sp storage.ObjectStorageProvider) bool {
	if sp == nil || projectRoot == "" {
		return false
	}

	if !atomic.CompareAndSwapUint32(&isReconciling, 0, 1) {
		return false
	}

	goroutinelabels.NewGoroutine("whatsnext-materialized-view-reconciler", "rebuilding whats-next projection").
		StartSimple(func() {
			defer atomic.StoreUint32(&isReconciling, 0)

			bgCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()

			secCtx := pkgctx.NewSystemSecurityContext()
			rebuildView := NewWhatsNextMaterializedView(projectRoot)
			if scanErr := rebuildView.ScanFromStorageWithSecurity(bgCtx, sp, secCtx); scanErr != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
					Error("async whats-next projection rebuild failed", scanErr).
					Log()
				return
			}

			if saveErr := rebuildView.SaveToLiteFile(); saveErr != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
					Error("async whats-next projection save failed", saveErr).
					Log()
				return
			}
		})

	return true
}

// WaitForReconcile blocks until any active background reconciliation completes or timeout is exceeded.
func WaitForReconcile(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if atomic.LoadUint32(&isReconciling) == 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return atomic.LoadUint32(&isReconciling) == 0
}

// SubscribeWAL starts an incremental background listener on lifecycle_events.wal.
func (v *WhatsNextMaterializedView) SubscribeWAL(ctx context.Context, updateCh chan<- struct{}) {
	// Hydrate in-memory graph from any existing projection on disk so WAL events
	// or heartbeats never clobber a populated whats_next_lite.json with an empty view.
	if _, loadErr := v.LoadFromLiteFile(); loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
		logging.LogSwallowedError(loadErr)
	}
	if v.engine != nil {
		v.engine.SubscribeWAL(ctx, updateCh)
		return
	}

	lifecycle.PollLifecycleWAL(ctx, v.projectRoot, 200*time.Millisecond, v.ApplyLifecycleEvent, func() {
		if saveErr := v.SaveToLiteFile(); saveErr != nil {
			// save attempted
			logging.LogSwallowedError(saveErr)
		}
		if updateCh != nil {
			select {
			case updateCh <- struct{}{}:
			default:
			}
		}
	})
}

// StartBackgroundWALSubscriber helper to launch SubscribeWAL with proper goroutine tracking.
func (v *WhatsNextMaterializedView) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	if v == nil {
		return
	}
	if v.engine != nil {
		v.engine.StartBackgroundWALSubscriber(ctx, updateCh)
		return
	}
	accumulator.StartTrackedWALSubscriber(
		ctx,
		&v.walWG,
		"whatsnext-wal-subscriber",
		"subscribing to whats-next lifecycle events",
		func() {
			v.SubscribeWAL(ctx, updateCh)
		},
	)
}

// WaitBackgroundWALSubscribers blocks until all background WAL subscriber goroutines
// started on this whats-next materialized view have exited.
func (v *WhatsNextMaterializedView) WaitBackgroundWALSubscribers() {
	if v == nil {
		return
	}
	if v.engine != nil {
		v.engine.WaitBackgroundWALSubscribers()
	}
	v.walWG.Wait()
}

var _ accumulator.WaitableWALSubscriber = (*WhatsNextMaterializedView)(nil)

func init() {
	accumulator.RegisterSubscriber("whats_next", func(projectRoot string) accumulator.WALSubscriber {
		return NewWhatsNextMaterializedView(projectRoot)
	})
}
