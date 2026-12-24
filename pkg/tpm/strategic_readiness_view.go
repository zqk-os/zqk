package tpm

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/accumulator"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// StrategicReadinessLiteFilePath returns the canonical path for the materialized strategic readiness view.
func StrategicReadinessLiteFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "strategic_readiness_lite.json")
}

// RequirementReadinessNode tracks the functional readiness and fuel status of a single requirement.
type RequirementReadinessNode struct {
	ID                   string   `json:"id"`
	Title                string   `json:"title"`
	Domain               string   `json:"domain"`
	Status               string   `json:"status"`
	CriteriaRefs         []string `json:"criteria_refs"`
	HasCriteria          bool     `json:"has_criteria"`           // Phi_req
	HasAttestationSuites bool     `json:"has_attestation_suites"` // Phi_trace
	HasExecutionLane     bool     `json:"has_execution_lane"`     // Phi_fuel
	PriorityPlanRef      string   `json:"priority_plan_ref,omitempty"`
	BacklogItemRef       string   `json:"backlog_item_ref,omitempty"`
	IsShovelReady        bool     `json:"is_shovel_ready"`
	IsFullyAligned       bool     `json:"is_fully_aligned"`
	MissingElements      []string `json:"missing_elements,omitempty"`
}

// DomainCluster aggregates requirements by architectural subsystem.
type DomainCluster struct {
	Domain               string                      `json:"domain"`
	TotalRequirements    int                         `json:"total_requirements"`
	AlignedRequirements  int                         `json:"aligned_requirements"`
	UnmappedRequirements int                         `json:"unmapped_requirements"`
	Requirements         []*RequirementReadinessNode `json:"requirements,omitempty"`
}

// SynthesisCandidate represents a bundle of unmapped requirements ready for autonomous priority plan staging.
type SynthesisCandidate struct {
	Domain             string   `json:"domain"`
	RequirementIDs     []string `json:"requirement_ids"`
	Title              string   `json:"title"`
	EstimatedBLIs      int      `json:"estimated_blis"`
	SuggestedPlanTitle string   `json:"suggested_plan_title"`
}

// StrategicLifecycleEventSummary records recent strategic state transitions.
type StrategicLifecycleEventSummary struct {
	Timestamp time.Time `json:"timestamp"`
	EventType string    `json:"event_type"`
	ObjectID  string    `json:"object_id,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Message   string    `json:"message"`
}

// StrategicReadinessLitePayload represents the zero-cost materialized state persisted to disk.
type StrategicReadinessLitePayload struct {
	SchemaVersion           string                               `json:"schema_version"`
	MaterializedAt          time.Time                            `json:"materialized_at"`
	RunwayDepth             int                                  `json:"runway_depth"`
	IsRunwayDepleted        bool                                 `json:"is_runway_depleted"`
	TotalActiveRequirements int                                  `json:"total_active_requirements"`
	AlignedRequirements     int                                  `json:"aligned_requirements"`
	GapRequirementsCount    int                                  `json:"gap_requirements_count"`
	DomainClusters          map[string]*DomainCluster            `json:"domain_clusters"`
	SynthesisCandidates     []*SynthesisCandidate                `json:"synthesis_candidates"`
	Requirements            map[string]*RequirementReadinessNode `json:"requirements,omitempty"`
	RecentEvents            []StrategicLifecycleEventSummary     `json:"recent_events,omitempty"`
	PlanStatuses            map[string]string                    `json:"plan_statuses,omitempty"`
}

// StrategicReadinessView maintains the in-memory graph of requirements, criteria, test cases, and priority plans.
type StrategicReadinessView struct {
	mu                  sync.RWMutex
	walWG               sync.WaitGroup
	projectRoot         string
	requirements        map[string]*RequirementReadinessNode
	critToReqs          map[string][]string // criterionID -> []reqID
	critToTests         map[string][]string // criterionID -> []testID
	reqToBLIs           map[string][]string // reqID -> []bliID
	bliToPlan           map[string]string   // bliID -> planID
	planStatuses        map[string]string   // planID -> status
	domainClusters      map[string]*DomainCluster
	synthesisCandidates []*SynthesisCandidate
	recentEvents        []StrategicLifecycleEventSummary
	lastUpdated         time.Time
	engine              *accumulator.Engine[*StrategicReadinessLitePayload]
}

// NewStrategicReadinessView initializes an empty in-memory strategic view.
func NewStrategicReadinessView(projectRoot string) *StrategicReadinessView {
	view := &StrategicReadinessView{
		projectRoot:         projectRoot,
		requirements:        make(map[string]*RequirementReadinessNode),
		critToReqs:          make(map[string][]string),
		critToTests:         make(map[string][]string),
		reqToBLIs:           make(map[string][]string),
		bliToPlan:           make(map[string]string),
		planStatuses:        make(map[string]string),
		domainClusters:      make(map[string]*DomainCluster),
		synthesisCandidates: make([]*SynthesisCandidate, 0),
		recentEvents:        make([]StrategicLifecycleEventSummary, 0, 20),
		lastUpdated:         time.Now(),
	}
	spec := accumulator.AccumulatorSpec{
		Name:               "strategic_readiness",
		SchemaVersion:      "1.0.0",
		ProjectRoot:        projectRoot,
		StoragePath:        StrategicReadinessLiteFilePath(projectRoot),
		StalenessTolerance: 5 * time.Minute,
	}
	eng, err := accumulator.NewEngine[*StrategicReadinessLitePayload](spec, view)
	if err != nil {
		logging.LogSwallowedError(err)
	}
	view.engine = eng
	return view
}

// Name satisfies accumulator.Accumulator interface.
func (v *StrategicReadinessView) Name() string {
	return "strategic_readiness"
}

// DefaultPayload satisfies accumulator.Accumulator interface.
func (v *StrategicReadinessView) DefaultPayload() *StrategicReadinessLitePayload {
	return &StrategicReadinessLitePayload{
		SchemaVersion:       "1.0.0",
		MaterializedAt:      time.Now().UTC(),
		DomainClusters:      make(map[string]*DomainCluster),
		SynthesisCandidates: make([]*SynthesisCandidate, 0),
		RecentEvents:        make([]StrategicLifecycleEventSummary, 0),
	}
}

// ApplyEvent satisfies accumulator.Accumulator interface.
func (v *StrategicReadinessView) ApplyEvent(ev *lifecycle.LifecycleEvent) bool {
	v.ApplyLifecycleEvent(ev)
	return true
}

// BuildPayload satisfies accumulator.Accumulator interface.
func (v *StrategicReadinessView) BuildPayload() *StrategicReadinessLitePayload {
	if v == nil {
		return nil
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.buildPayloadLocked()
}

// ScanFromStorage satisfies accumulator.Accumulator interface.
func (v *StrategicReadinessView) ScanFromStorage(ctx context.Context, sp storage.ObjectStorageProvider) error {
	secCtx := pkgctx.NewSystemSecurityContext()
	return v.ScanFromStorageWithSecurity(ctx, sp, secCtx)
}

// Engine returns the underlying generic accumulator engine.
func (v *StrategicReadinessView) Engine() *accumulator.Engine[*StrategicReadinessLitePayload] {
	return v.engine
}

// EvaluatePhiReq evaluates Requirement Completeness: len(criteria_refs) > 0 and status is active.
func EvaluatePhiReq(req *RequirementReadinessNode) bool {
	if req == nil {
		return false
	}
	return len(req.CriteriaRefs) > 0 && strings.EqualFold(req.Status, objects.ObjectStatusActive)
}

// EvaluatePhiTrace evaluates Traceability Integrity: all criteria have at least one test case binding.
func EvaluatePhiTrace(req *RequirementReadinessNode, critToTests map[string][]string) bool {
	if req == nil || len(req.CriteriaRefs) == 0 {
		return false
	}
	for _, critID := range req.CriteriaRefs {
		if len(critToTests[critID]) == 0 {
			return false
		}
	}
	return true
}

// EvaluatePhiFuel evaluates Execution Fuel: requirement is linked to an active/shovel_ready/grooming priority plan via a BLI.
func EvaluatePhiFuel(reqID string, reqToBLIs map[string][]string, bliToPlan map[string]string, planStatuses map[string]string) (bool, string, string) {
	blis, ok := reqToBLIs[reqID]
	if !ok || len(blis) == 0 {
		return false, "", ""
	}
	for _, bliID := range blis {
		planID, ok := bliToPlan[bliID]
		if !ok || planID == "" {
			continue
		}
		status, ok := planStatuses[planID]
		if !ok {
			continue
		}
		switch strings.ToLower(status) {
		case objects.ObjectStatusActive, objects.ObjectStatusInProgress, "shovel_ready", "grooming":
			return true, planID, bliID
		}
	}
	return false, "", ""
}

// EvaluateRunwayDepth counts priority plans currently in active, in_progress, shovel_ready, or grooming states.
func EvaluateRunwayDepth(planStatuses map[string]string) int {
	depth := 0
	for _, st := range planStatuses {
		switch strings.ToLower(st) {
		case objects.ObjectStatusActive, objects.ObjectStatusInProgress, "shovel_ready", objects.ObjectStatusGrooming:
			depth++
		}
	}
	return depth
}

// IsRunwayDepleted checks if the execution runway is at or below the replenishment threshold (<= 1).
func IsRunwayDepleted(depth int) bool {
	return depth <= 1
}

// DetectDomain classifies a requirement into an architectural domain based on ID, title, and keywords.
func DetectDomain(id, title string) string {
	lower := strings.ToLower(id + " " + title)
	switch {
	case strings.Contains(lower, "storage") || strings.Contains(lower, "cas") || strings.Contains(lower, "git") || strings.Contains(lower, "lock"):
		return "storage"
	case strings.Contains(lower, "scheduler") || strings.Contains(lower, "daemon") || strings.Contains(lower, "cron") || strings.Contains(lower, "retention"):
		return "scheduler"
	case strings.Contains(lower, "mcp") || strings.Contains(lower, "mesh") || strings.Contains(lower, "agent") || strings.Contains(lower, "feed"):
		return "mesh_agent"
	case strings.Contains(lower, "cap") || strings.Contains(lower, "orchestrat") || strings.Contains(lower, "whats-next") || strings.Contains(lower, "tpm") || strings.Contains(lower, "plan"):
		return "tpm_orchestration"
	case strings.Contains(lower, "doc") || strings.Contains(lower, "policy") || strings.Contains(lower, "pol-") || strings.Contains(lower, "audit") || strings.Contains(lower, "governance"):
		return "governance"
	case strings.Contains(lower, "perf") || strings.Contains(lower, "metric") || strings.Contains(lower, "timeseries") || strings.Contains(lower, "cache"):
		return "performance"
	case strings.Contains(lower, "test") || strings.Contains(lower, "trace") || strings.Contains(lower, "attest") || strings.Contains(lower, "criteria"):
		return "qa_traceability"
	default:
		return "core_kernel"
	}
}

// LoadFromLiteFile reads the materialized strategic readiness payload from disk via accumulator Engine.
func (v *StrategicReadinessView) LoadFromLiteFile() (bool, error) {
	if v == nil {
		return false, fmt.Errorf("strategic readiness view is nil")
	}
	if v.engine != nil {
		env, err := v.engine.LoadFromLiteFile()
		if err != nil {
			if fileutil.IsNotExist(err) {
				return false, nil
			}
			return false, fmt.Errorf("read strategic readiness lite file: %w", err)
		}
		if env == nil || env.Payload == nil {
			return false, nil
		}
		payload := env.Payload
		v.mu.Lock()
		defer v.mu.Unlock()

		v.domainClusters = payload.DomainClusters
		if v.domainClusters == nil {
			v.domainClusters = make(map[string]*DomainCluster)
		}
		v.synthesisCandidates = payload.SynthesisCandidates
		if v.synthesisCandidates == nil {
			v.synthesisCandidates = make([]*SynthesisCandidate, 0)
		}
		v.recentEvents = payload.RecentEvents
		if payload.Requirements != nil {
			v.requirements = payload.Requirements
		}
		v.planStatuses = payload.PlanStatuses
		if v.planStatuses == nil {
			v.planStatuses = make(map[string]string)
		}
		v.lastUpdated = env.MaterializedAt
		return true, nil
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	litePath := StrategicReadinessLiteFilePath(v.projectRoot)
	data, err := fileutil.ReadFile(litePath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read strategic readiness lite file: %w", err)
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return false, fmt.Errorf("unmarshal strategic readiness lite file: %w", err)
	}

	var payload *StrategicReadinessLitePayload
	var matAt time.Time

	if rawPayload, ok := rawMap[objects.FieldKeyPayload]; ok && len(rawPayload) > 0 && string(rawPayload) != "null" {
		var env accumulator.Envelope[*StrategicReadinessLitePayload]
		if err := json.Unmarshal(data, &env); err == nil && env.Payload != nil {
			payload = env.Payload
			matAt = env.MaterializedAt
		}
	}

	if payload == nil {
		var flat StrategicReadinessLitePayload
		if err := json.Unmarshal(data, &flat); err != nil {
			return false, fmt.Errorf("unmarshal strategic readiness payload: %w", err)
		}
		payload = &flat
		matAt = flat.MaterializedAt
		if matAt.IsZero() {
			if fi, err := fileutil.Stat(litePath); err == nil {
				matAt = fi.ModTime().UTC()
			}
		}
	}

	v.domainClusters = payload.DomainClusters
	if v.domainClusters == nil {
		v.domainClusters = make(map[string]*DomainCluster)
	}
	v.synthesisCandidates = payload.SynthesisCandidates
	if v.synthesisCandidates == nil {
		v.synthesisCandidates = make([]*SynthesisCandidate, 0)
	}
	v.recentEvents = payload.RecentEvents
	if payload.Requirements != nil {
		v.requirements = payload.Requirements
	}
	v.planStatuses = payload.PlanStatuses
	if v.planStatuses == nil {
		v.planStatuses = make(map[string]string)
	}
	v.lastUpdated = matAt
	return true, nil
}

// SaveToLiteFile atomically flushes the current in-memory view to .zqk/state/strategic_readiness_lite.json via accumulator Engine.
func (v *StrategicReadinessView) SaveToLiteFile() error {
	if v == nil {
		return fmt.Errorf("strategic readiness view is nil")
	}
	if v.engine != nil {
		v.mu.RLock()
		lastUpdated := v.lastUpdated
		v.mu.RUnlock()
		v.engine.SetLastUpdated(lastUpdated)
		return v.engine.SaveToLiteFile()
	}

	v.mu.RLock()
	payload := v.buildPayloadLocked()
	v.mu.RUnlock()

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal strategic readiness payload: %w", err)
	}

	stateDir := filepath.Join(v.projectRoot, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	litePath := StrategicReadinessLiteFilePath(v.projectRoot)
	return fileutil.WriteFileAtomic(litePath, data, paths.FilePerm644)
}

func cloneRequirementNode(req *RequirementReadinessNode) *RequirementReadinessNode {
	if req == nil {
		return nil
	}
	cp := *req
	if req.CriteriaRefs != nil {
		cp.CriteriaRefs = append([]string(nil), req.CriteriaRefs...)
	}
	if req.MissingElements != nil {
		cp.MissingElements = append([]string(nil), req.MissingElements...)
	}
	return &cp
}

func cloneSynthesisCandidates(src []*SynthesisCandidate) []*SynthesisCandidate {
	out := make([]*SynthesisCandidate, 0, len(src))
	for _, cand := range src {
		if cand == nil {
			continue
		}
		cp := *cand
		if cand.RequirementIDs != nil {
			cp.RequirementIDs = append([]string(nil), cand.RequirementIDs...)
		}
		out = append(out, &cp)
	}
	return out
}

func (v *StrategicReadinessView) buildPayloadLocked() *StrategicReadinessLitePayload {
	runwayDepth := EvaluateRunwayDepth(v.planStatuses)
	totalActive := 0
	aligned := 0
	gapCount := 0

	copiedRequirements := make(map[string]*RequirementReadinessNode, len(v.requirements))
	nodeMap := make(map[*RequirementReadinessNode]*RequirementReadinessNode, len(v.requirements))
	for k, req := range v.requirements {
		if req == nil {
			continue
		}
		cp := cloneRequirementNode(req)
		copiedRequirements[k] = cp
		nodeMap[req] = cp
		if strings.EqualFold(req.Status, objects.ObjectStatusActive) {
			totalActive++
			if req.IsFullyAligned {
				aligned++
			} else {
				gapCount++
			}
		}
	}

	copiedPlanStatuses := make(map[string]string, len(v.planStatuses))
	for k, st := range v.planStatuses {
		copiedPlanStatuses[k] = st
	}

	copiedRecentEvents := make([]StrategicLifecycleEventSummary, len(v.recentEvents))
	copy(copiedRecentEvents, v.recentEvents)

	copiedDomainClusters := make(map[string]*DomainCluster, len(v.domainClusters))
	for k, cl := range v.domainClusters {
		if cl == nil {
			continue
		}
		cp := *cl
		if cl.Requirements != nil {
			cpReqs := make([]*RequirementReadinessNode, 0, len(cl.Requirements))
			for _, r := range cl.Requirements {
				if r == nil {
					continue
				}
				if mapped, ok := nodeMap[r]; ok {
					cpReqs = append(cpReqs, mapped)
				} else {
					cpReqs = append(cpReqs, cloneRequirementNode(r))
				}
			}
			cp.Requirements = cpReqs
		}
		copiedDomainClusters[k] = &cp
	}

	copiedSynthesis := cloneSynthesisCandidates(v.synthesisCandidates)

	return &StrategicReadinessLitePayload{
		SchemaVersion:           "1.0.0",
		MaterializedAt:          time.Now().UTC(),
		RunwayDepth:             runwayDepth,
		IsRunwayDepleted:        IsRunwayDepleted(runwayDepth),
		TotalActiveRequirements: totalActive,
		AlignedRequirements:     aligned,
		GapRequirementsCount:    gapCount,
		DomainClusters:          copiedDomainClusters,
		SynthesisCandidates:     copiedSynthesis,
		Requirements:            copiedRequirements,
		RecentEvents:            copiedRecentEvents,
		PlanStatuses:            copiedPlanStatuses,
	}
}

// ScanFromStorageWithSecurity performs a full load from the Knowledge Kernel storage and re-evaluates all predicates.
func (v *StrategicReadinessView) ScanFromStorageWithSecurity(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	if v == nil {
		return fmt.Errorf("strategic readiness view is nil")
	}
	if sp == nil {
		return fmt.Errorf("storage provider is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.scanPriorityPlansLocked(ctx, sp, secCtx); err != nil {
		return err
	}
	if err := v.scanBacklogItemsLocked(ctx, sp, secCtx); err != nil {
		return err
	}
	if err := v.scanTestCasesLocked(ctx, sp, secCtx); err != nil {
		return err
	}
	if err := v.scanRequirementsLocked(ctx, sp, secCtx); err != nil {
		return err
	}

	v.evaluateAllPredicatesLocked()
	v.clusterAndSynthesizeLocked()
	v.lastUpdated = time.Now()
	return nil
}

func (v *StrategicReadinessView) scanPriorityPlansLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	planRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindPriorityPlan).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
		Build())
	if err != nil {
		return fmt.Errorf("list priority plans: %w", err)
	}
	v.planStatuses = make(map[string]string, len(planRes.Objects))
	for _, p := range planRes.Objects {
		id := objects.GetString(p, objects.FieldKeyID)
		status := objects.GetString(p, objects.FieldKeyStatus)
		if id != "" {
			v.planStatuses[id] = status
		}
	}
	return nil
}

func (v *StrategicReadinessView) scanBacklogItemsLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	bliRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindBacklogItem).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyRequirementRefs).
		Build())
	if err != nil {
		return fmt.Errorf("list backlog items: %w", err)
	}
	v.reqToBLIs = make(map[string][]string)
	v.bliToPlan = make(map[string]string)
	for _, b := range bliRes.Objects {
		bID := objects.GetString(b, objects.FieldKeyID)
		pRef := objects.GetString(b, objects.FieldKeyPriorityPlanRef)
		if bID != "" && pRef != "" {
			v.bliToPlan[bID] = pRef
		}
		for _, rID := range lifecycle.StringRefsFromAny(b[objects.FieldKeyRequirementRefs]) {
			v.reqToBLIs[rID] = append(v.reqToBLIs[rID], bID)
		}
	}
	return nil
}

func (v *StrategicReadinessView) scanTestCasesLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	tcRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindTestCase).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyCriteriaRefs).
		Build())
	if err != nil {
		return fmt.Errorf("list test cases: %w", err)
	}
	v.critToTests = make(map[string][]string)
	for _, tc := range tcRes.Objects {
		tcID := objects.GetString(tc, objects.FieldKeyID)
		for _, cID := range lifecycle.StringRefsFromAny(tc[objects.FieldKeyCriteriaRefs]) {
			v.critToTests[cID] = append(v.critToTests[cID], tcID)
		}
	}
	return nil
}

func (v *StrategicReadinessView) scanRequirementsLocked(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *storage.SecurityContext) error {
	reqRes, err := sp.List(ctx, secCtx, nil, storage.DefaultQueryFactory.
		NotArchived(objects.KindRequirement).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyCriteriaRefs).
		Build())
	if err != nil {
		return fmt.Errorf("list requirements: %w", err)
	}
	v.requirements = make(map[string]*RequirementReadinessNode, len(reqRes.Objects))
	v.critToReqs = make(map[string][]string)

	for _, r := range reqRes.Objects {
		rID := objects.GetString(r, objects.FieldKeyID)
		title := objects.GetString(r, objects.FieldKeyTitle)
		status := objects.GetString(r, objects.FieldKeyStatus)
		cRefs := lifecycle.StringRefsFromAny(r[objects.FieldKeyCriteriaRefs])

		for _, cID := range cRefs {
			v.critToReqs[cID] = append(v.critToReqs[cID], rID)
		}

		v.requirements[rID] = &RequirementReadinessNode{
			ID:           rID,
			Title:        title,
			Domain:       DetectDomain(rID, title),
			Status:       status,
			CriteriaRefs: cRefs,
		}
	}
	return nil
}

// evaluateAllPredicatesLocked calculates Phi_req, Phi_trace, and Phi_fuel for all nodes.
func (v *StrategicReadinessView) evaluateAllPredicatesLocked() {
	for _, req := range v.requirements {
		v.evaluateSingleRequirementLocked(req)
	}
}

func (v *StrategicReadinessView) evaluateSingleRequirementLocked(req *RequirementReadinessNode) {
	req.HasCriteria = EvaluatePhiReq(req)
	req.HasAttestationSuites = EvaluatePhiTrace(req, v.critToTests)
	isFueled, planID, bliID := EvaluatePhiFuel(req.ID, v.reqToBLIs, v.bliToPlan, v.planStatuses)
	req.HasExecutionLane = isFueled
	req.PriorityPlanRef = planID
	req.BacklogItemRef = bliID

	req.IsShovelReady = req.HasCriteria && req.HasAttestationSuites
	req.IsFullyAligned = req.IsShovelReady && req.HasExecutionLane

	var missing []string
	if !req.HasCriteria {
		missing = append(missing, "missing_criteria")
	}
	if !req.HasAttestationSuites {
		missing = append(missing, "missing_test_attestation")
	}
	if !req.HasExecutionLane {
		missing = append(missing, "unmapped_execution_lane")
	}
	req.MissingElements = missing
}

// clusterAndSynthesizeLocked groups requirements by domain and derives synthesis candidates when runway is depleted.
func (v *StrategicReadinessView) clusterAndSynthesizeLocked() {
	v.domainClusters = make(map[string]*DomainCluster)
	for _, req := range v.requirements {
		if !strings.EqualFold(req.Status, objects.ObjectStatusActive) {
			continue
		}
		cluster, ok := v.domainClusters[req.Domain]
		if !ok {
			cluster = &DomainCluster{
				Domain:       req.Domain,
				Requirements: make([]*RequirementReadinessNode, 0),
			}
			v.domainClusters[req.Domain] = cluster
		}
		cluster.TotalRequirements++
		if req.IsFullyAligned {
			cluster.AlignedRequirements++
		} else {
			cluster.UnmappedRequirements++
		}
		cluster.Requirements = append(cluster.Requirements, req)
	}

	// Synthesis Candidates: For unmapped active requirements meeting synthesis threshold
	v.synthesisCandidates = make([]*SynthesisCandidate, 0)
	runwayDepth := EvaluateRunwayDepth(v.planStatuses)

	// Sort domain keys for deterministic ordering
	domainKeys := make([]string, 0, len(v.domainClusters))
	for k := range v.domainClusters {
		domainKeys = append(domainKeys, k)
	}
	sort.Strings(domainKeys)

	for _, dom := range domainKeys {
		cluster := v.domainClusters[dom]
		sort.Slice(cluster.Requirements, func(i, j int) bool {
			return cluster.Requirements[i].ID < cluster.Requirements[j].ID
		})
		var unmappedIDs []string
		for _, r := range cluster.Requirements {
			if !r.HasExecutionLane {
				unmappedIDs = append(unmappedIDs, r.ID)
			}
		}
		if len(unmappedIDs) > 0 {
			candidate := &SynthesisCandidate{
				Domain:             dom,
				RequirementIDs:     unmappedIDs,
				Title:              fmt.Sprintf("Autonomous Runway Replenishment: %s Subsystem", titleCaseWords(strings.ReplaceAll(dom, "_", " "))),
				EstimatedBLIs:      len(unmappedIDs),
				SuggestedPlanTitle: fmt.Sprintf("Autonomous %s Alignment & Stabilization Runway", titleCaseWords(strings.ReplaceAll(dom, "_", " "))),
			}
			v.synthesisCandidates = append(v.synthesisCandidates, candidate)
		}
	}

	_ = runwayDepth
}

// ApplyLifecycleEvent performs an incremental O(degree) in-memory delta update without storage scans.
func (v *StrategicReadinessView) ApplyLifecycleEvent(ev *lifecycle.LifecycleEvent) {
	if v == nil || ev == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.planStatuses == nil {
		v.planStatuses = make(map[string]string)
	}

	ts := ev.Timestamp()

	switch ev.EventType {
	case lifecycle.EventTypeCriterionSatisfied:
		// Criterion satisfied: check affected requirements
		critID := ev.CriterionID
		if reqIDs, ok := v.critToReqs[critID]; ok {
			for _, rID := range reqIDs {
				if req, exists := v.requirements[rID]; exists {
					v.evaluateSingleRequirementLocked(req)
				}
			}
		}
		v.appendRecentEventLocked(StrategicLifecycleEventSummary{
			Timestamp: ts,
			EventType: string(ev.EventType),
			ObjectID:  critID,
			Kind:      objects.KindCriteria,
			Message:   fmt.Sprintf("CRITERION SATISFIED: %s", critID),
		})

	case lifecycle.EventTypeStatusTransition:
		switch strings.ToLower(ev.Kind) {
		case objects.KindRequirement:
			rID := ev.ID
			if req, exists := v.requirements[rID]; exists {
				req.Status = ev.ToStatus
				v.evaluateSingleRequirementLocked(req)
			}
			v.appendRecentEventLocked(StrategicLifecycleEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				ObjectID:  rID,
				Kind:      objects.KindRequirement,
				Message:   fmt.Sprintf("REQUIREMENT %s: %s -> %s", rID, ev.FromStatus, ev.ToStatus),
			})

		case objects.KindPriorityPlan:
			pID := ev.ID
			v.planStatuses[pID] = ev.ToStatus
			// Re-evaluate fuel for affected requirements
			for _, req := range v.requirements {
				if req.PriorityPlanRef == pID || !req.HasExecutionLane {
					v.evaluateSingleRequirementLocked(req)
				}
			}
			v.appendRecentEventLocked(StrategicLifecycleEventSummary{
				Timestamp: ts,
				EventType: string(ev.EventType),
				ObjectID:  pID,
				Kind:      objects.KindPriorityPlan,
				Message:   fmt.Sprintf("PLAN %s: %s -> %s", pID, ev.FromStatus, ev.ToStatus),
			})
		}
	}

	v.clusterAndSynthesizeLocked()
	v.lastUpdated = time.Now()
}

func (v *StrategicReadinessView) appendRecentEventLocked(ev StrategicLifecycleEventSummary) {
	v.recentEvents = append(v.recentEvents, ev)
	if len(v.recentEvents) > 20 {
		v.recentEvents = v.recentEvents[len(v.recentEvents)-20:]
	}
}

// CheckRunwayReplenishment returns true and the synthesis candidate bundles if the runway watermark <= 1.
func (v *StrategicReadinessView) CheckRunwayReplenishment() (bool, []*SynthesisCandidate) {
	if v == nil {
		return false, nil
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	depth := EvaluateRunwayDepth(v.planStatuses)
	if IsRunwayDepleted(depth) && len(v.synthesisCandidates) > 0 {
		return true, cloneSynthesisCandidates(v.synthesisCandidates)
	}
	return false, nil
}

// GetSnapshot returns a copy of the materialized payload.
func (v *StrategicReadinessView) GetSnapshot() *StrategicReadinessLitePayload {
	return v.BuildPayload()
}

// SubscribeWAL starts a background listener on the lifecycle WAL for continuous incremental updates.
func (v *StrategicReadinessView) SubscribeWAL(ctx context.Context, updateCh chan<- struct{}) {
	if v.engine != nil {
		v.engine.SubscribeWAL(ctx, updateCh)
		return
	}
	lifecycle.PollLifecycleWAL(ctx, v.projectRoot, 200*time.Millisecond, v.ApplyLifecycleEvent, func() {
		if err := v.SaveToLiteFile(); err != nil {
			logging.LogSwallowedError(err)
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
func (v *StrategicReadinessView) StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{}) {
	if v == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	if v.engine != nil {
		v.engine.StartBackgroundWALSubscriber(ctx, updateCh)
		return
	}
	accumulator.StartTrackedWALSubscriber(
		ctx,
		&v.walWG,
		"strategic-readiness-wal-subscriber",
		"subscribing to strategic lifecycle events",
		func() {
			v.SubscribeWAL(ctx, updateCh)
		},
	)
}

// WaitBackgroundWALSubscribers blocks until all background WAL subscriber goroutines
// started on this strategic readiness view have exited.
func (v *StrategicReadinessView) WaitBackgroundWALSubscribers() {
	if v == nil {
		return
	}
	if v.engine != nil {
		v.engine.WaitBackgroundWALSubscribers()
	}
	v.walWG.Wait()
}

var _ accumulator.WaitableWALSubscriber = (*StrategicReadinessView)(nil)

func init() {
	accumulator.RegisterSubscriber("strategic_readiness", func(projectRoot string) accumulator.WALSubscriber {
		return NewStrategicReadinessView(projectRoot)
	})
}

// EvaluateAndReplenishRunway loads the strategic readiness view, refreshes from storage if needed,
// persists the lite file, and returns whether the runway is depleted (depth <= 1) along with synthesis candidates.
func EvaluateAndReplenishRunway(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string) (*StrategicReadinessLitePayload, []*SynthesisCandidate, error) {
	view := NewStrategicReadinessView(projectRoot)
	loaded, err := view.LoadFromLiteFile()
	view.mu.RLock()
	needsScan := err != nil || !loaded || len(view.planStatuses) == 0 || time.Since(view.lastUpdated) > 5*time.Minute
	view.mu.RUnlock()
	if needsScan {
		secCtx := pkgctx.NewSystemSecurityContext()
		if scanErr := view.ScanFromStorageWithSecurity(ctx, sp, secCtx); scanErr != nil {
			return nil, nil, fmt.Errorf("scan strategic readiness from storage: %w", scanErr)
		}
		if saveErr := view.SaveToLiteFile(); saveErr != nil {
			logging.LogSwallowedError(saveErr)
		}
	}
	depleted, candidates := view.CheckRunwayReplenishment()
	snap := view.GetSnapshot()
	if depleted {
		return snap, candidates, nil
	}
	return snap, nil, nil
}

// titleCaseWords reproduces the word capitalization of the deprecated strings.Title.
func titleCaseWords(s string) string {
	prev := ' '
	return strings.Map(func(r rune) rune {
		if titleCaseSeparator(prev) {
			prev = r
			return unicode.ToTitle(r)
		}
		prev = r
		return r
	}, s)
}

func titleCaseSeparator(r rune) bool {
	if r <= 0x7F {
		switch {
		case '0' <= r && r <= '9':
			return false
		case 'a' <= r && r <= 'z':
			return false
		case 'A' <= r && r <= 'Z':
			return false
		case r == '_':
			return false
		}
		return true
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return false
	}
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
}
