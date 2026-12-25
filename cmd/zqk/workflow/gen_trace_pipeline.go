package workflow

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/scenario"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

// criteriaFacet defines a standard verification facet for multi-criteria base structure.
type criteriaFacet struct {
	suffix      string
	category    string
	description string
	testSuffix  string
}

// defaultCriteriaFacets provides the base multi-criteria structure for requirements.
// A requirement to criteria ratio is NOT 1:1; multiple orthogonal criteria are necessary
// to verify functional acceptance, boundary conditions/negative cases, documentation, and integration/conformance.
// TRACK: POL-DOC-001 mandates that every requirement must have a documentation criterion with doc_entry refs.
var defaultCriteriaFacets = []criteriaFacet{
	{
		suffix:      "Functional Acceptance",
		category:    "acceptance",
		description: "Primary functional acceptance criteria and core capability deliverables.",
		testSuffix:  "Functional Tests",
	},
	{
		suffix:      "Boundary & Error Handling",
		category:    "functional",
		description: "Boundary condition validation, negative testing, invalid input rejection, and failure recovery.",
		testSuffix:  "Boundary & Error Tests",
	},
	{
		suffix:      "Documentation & Knowledge Base Entry",
		category:    "compliance",
		description: "Complete feature documentation, user guides, or architectural specifications authored and linked via doc_entry reference (DOC-*).",
		testSuffix:  "Documentation Verification",
	},
	{
		suffix:      "Integration & Conformance",
		category:    "test",
		description: "System integration, contract conformance, observability, and regression verification.",
		testSuffix:  "Integration & Conformance Tests",
	},
}

// NewGenTracePipelineCmd creates the workflow gen-trace-pipeline command.
func NewGenTracePipelineCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewWorkflowGenTracePipelineCommandBuilder()
	cmd.Flags().Int("criteria-count", 3, "Target number of base criteria to scaffold (default 3, minimum 2)")
	cli.BindAsyncProgress(cmd, runGenTracePipeline)
	cli.RequireStorage(cmd, true)
	return cmd
}

type traceNeighborState struct {
	existingCriteria  []string
	existingTestCases []string
	hasTestCase       bool
	hasBLI            bool
}

func collectTraceNeighborState(obj map[string]any, criteriaNeighbors []map[string]any) traceNeighborState {
	var state traceNeighborState
	if refs, ok := obj[objects.FieldKeyCriteriaRefs].([]any); ok {
		for _, r := range refs {
			s := strings.TrimSpace(fmt.Sprint(r))
			if s != "" && s != "<nil>" {
				state.existingCriteria = append(state.existingCriteria, s)
			}
		}
	}

	for _, n := range criteriaNeighbors {
		k := objects.GetString(n, "_kind")
		if k == objects.KindTestCase {
			state.hasTestCase = true
			if id := objects.GetString(n, objects.FieldKeyID); id != "" {
				state.existingTestCases = append(state.existingTestCases, id)
			}
		}
		if k == objects.KindBacklogItem {
			state.hasBLI = true
		}
	}
	if tcs, ok := obj[objects.FieldKeyTestCaseRefs].([]any); ok && len(tcs) > 0 {
		state.hasTestCase = true
		for _, tc := range tcs {
			s := strings.TrimSpace(fmt.Sprint(tc))
			if s != "" && s != "<nil>" {
				state.existingTestCases = append(state.existingTestCases, s)
			}
		}
	}
	if blis, ok := obj[objects.FieldKeyBacklogItemRefs].([]any); ok && len(blis) > 0 {
		state.hasBLI = true
	}
	return state
}

func randomTraceHint(prefix string, ts int64) string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s-%d-00000000", prefix, ts)
	}
	return fmt.Sprintf("%s-%d-%x", prefix, ts, buf)
}

func resolveBundleTargetReqID(targetID, title, pipelineStatus string, ts int64, obj map[string]any, criteriaNeighbors []map[string]any, bundle *scenario.Bundle) string {
	if strings.HasPrefix(targetID, "GOAL-") {
		var existingReqs []string
		for _, n := range criteriaNeighbors {
			if objects.GetString(n, "_kind") == objects.KindRequirement {
				if id := objects.GetString(n, objects.FieldKeyID); id != "" {
					existingReqs = append(existingReqs, id)
				}
			}
		}
		if len(existingReqs) == 0 {
			if rrefs, ok := obj[objects.FieldKeyRequirementRefs].([]any); ok {
				for _, r := range rrefs {
					s := strings.TrimSpace(fmt.Sprint(r))
					if s != "" && s != "<nil>" {
						existingReqs = append(existingReqs, s)
					}
				}
			}
		}
		if len(existingReqs) > 0 {
			return existingReqs[0]
		}
		reqHint := randomTraceHint("REQ", ts+2)
		bundle.Objects.Requirements = append(bundle.Objects.Requirements, scenario.RequirementTemplate{
			ID:           reqHint,
			IDHint:       reqHint,
			Title:        fmt.Sprintf("Requirement: %s", title),
			Status:       pipelineStatus,
			GoalRefs:     []string{targetID},
			Priority:     "p1",
			DocEntryRefs: []string{},
		})
		return reqHint
	}
	if strings.HasPrefix(targetID, "MIL-") {
		for _, n := range criteriaNeighbors {
			if objects.GetString(n, "_kind") == objects.KindRequirement {
				if id := objects.GetString(n, objects.FieldKeyID); id != "" {
					return id
				}
			}
		}
		if rrefs, ok := obj[objects.FieldKeyRequirementRefs].([]any); ok && len(rrefs) > 0 {
			return strings.TrimSpace(fmt.Sprint(rrefs[0]))
		}
	}
	return targetID
}

func appendBundleCriteria(bundle *scenario.Bundle, title, targetReqID, pipelineStatus string, ts int64, existingCriteria []string, numToGen int) []string {
	allCriteria := append([]string(nil), existingCriteria...)
	for i := 0; i < numToGen; i++ {
		facetIdx := len(existingCriteria) + i
		facet := criteriaFacet{
			suffix:      fmt.Sprintf("Verification Condition %d", facetIdx+1),
			category:    "acceptance",
			description: fmt.Sprintf("Supplemental verification criterion %d", facetIdx+1),
			testSuffix:  fmt.Sprintf("Verification Suite %d", facetIdx+1),
		}
		if facetIdx < len(defaultCriteriaFacets) {
			facet = defaultCriteriaFacets[facetIdx]
		}

		critHint := randomTraceHint("CRIT", ts+int64(i*1000))
		allCriteria = append(allCriteria, critHint)

		critTemplate := scenario.CriteriaTemplate{
			ID:          critHint,
			IDHint:      critHint,
			Title:       fmt.Sprintf("Verify: %s - %s", title, facet.suffix),
			Category:    facet.category,
			Description: facet.description,
			Status:      pipelineStatus,
		}
		if strings.HasPrefix(targetReqID, "REQ-") {
			critTemplate.RequirementRef = targetReqID
			critTemplate.RequirementRefs = []string{targetReqID}
		}
		bundle.Objects.Criteria = append(bundle.Objects.Criteria, critTemplate)
	}
	return allCriteria
}

func appendBundleTestCase(bundle *scenario.Bundle, title, targetReqID, pipelineStatus string, ts int64, allCriteria, existingTestCases []string) []string {
	allTestCases := append([]string(nil), existingTestCases...)
	testHint := randomTraceHint("TST", ts+1)
	allTestCases = append(allTestCases, testHint)

	var tcReqRefs []string
	if strings.HasPrefix(targetReqID, "REQ-") {
		tcReqRefs = []string{targetReqID}
	}
	bundle.Objects.TestCases = append(bundle.Objects.TestCases, scenario.TestCaseTemplate{
		ID:              testHint,
		IDHint:          testHint,
		Title:           fmt.Sprintf("Test Suite: %s", title),
		Status:          pipelineStatus,
		CriteriaRefs:    allCriteria,
		RequirementRefs: tcReqRefs,
		PathOrID:        "",
	})
	return allTestCases
}

// generateTracePipelineBundle contains the deterministic core logic for building the missing pipeline components.
// It generates a multi-criteria base structure (default 3 criteria) because requirement:criteria is not 1:1.
// It is exposed for unit testing.
func generateTracePipelineBundle(targetID string, obj map[string]any, criteriaNeighbors []map[string]any, targetCriteriaCount ...int) (*scenario.Bundle, []string, bool) {
	title := "Untitled"
	if t := objects.GetString(obj, objects.FieldKeyTitle); strings.TrimSpace(t) != "" {
		title = t
	}

	minCriteria := 3
	if len(targetCriteriaCount) > 0 && targetCriteriaCount[0] >= 2 {
		minCriteria = targetCriteriaCount[0]
	}

	state := collectTraceNeighborState(obj, criteriaNeighbors)
	numCriteriaToGenerate := 0
	if len(state.existingCriteria) < minCriteria {
		numCriteriaToGenerate = minCriteria - len(state.existingCriteria)
	}
	needCriteria := numCriteriaToGenerate > 0
	needBLI := !state.hasBLI
	needTestCase := !state.hasTestCase

	if !needCriteria && !needTestCase && !needBLI {
		return nil, append([]string(nil), state.existingCriteria...), false // Fully established multi-criteria pipeline
	}

	bundle := &scenario.Bundle{
		APIVersion: "zqk.io/v2",
		Kind:       "Bundle",
		Metadata: scenario.BundleMeta{
			Name:        "trace-pipeline-gen",
			Description: fmt.Sprintf("Auto-generated multi-criteria traceability pipeline for %s", targetID),
		},
	}

	ts := time.Now().UnixNano()

	// When target is in CAS (non-preliminary), newly minted pipeline components must cross
	// the CAS membrane into CAS (originated) rather than parking on the draft plane (conceptual)
	// so that CAS requirements do not reference draft-plane objects ("crossing the streams").
	targetStatus := objects.GetString(obj, objects.FieldKeyStatus)
	checker := objects.GetGlobalStatusChecker()
	pipelineStatus := objects.ObjectStatusConceptual
	if checker != nil && targetStatus != "" && !checker.IsPreliminary(objects.KindRequirement, targetStatus) {
		pipelineStatus = objects.ObjectStatusOriginated
	}

	targetReqID := resolveBundleTargetReqID(targetID, title, pipelineStatus, ts, obj, criteriaNeighbors, bundle)
	allCriteria := appendBundleCriteria(bundle, title, targetReqID, pipelineStatus, ts, state.existingCriteria, numCriteriaToGenerate)

	allTestCases := append([]string(nil), state.existingTestCases...)
	if needTestCase {
		allTestCases = appendBundleTestCase(bundle, title, targetReqID, pipelineStatus, ts, allCriteria, state.existingTestCases)
	}

	if needBLI {
		atomicBLIs := generateAtomicBacklogItems(title, targetID, targetReqID, pipelineStatus, ts, allCriteria, allTestCases, obj, criteriaNeighbors)
		bundle.Objects.BacklogItems = append(bundle.Objects.BacklogItems, atomicBLIs...)
	}

	return bundle, allCriteria, needCriteria
}

// GenerateTracePipelineBundle is the exported form of generateTracePipelineBundle for testing and community callers.
func GenerateTracePipelineBundle(targetID string, obj map[string]any, criteriaNeighbors []map[string]any, targetCriteriaCount ...int) (*scenario.Bundle, []string, bool) {
	return generateTracePipelineBundle(targetID, obj, criteriaNeighbors, targetCriteriaCount...)
}

// extractGoalRefs extracts goal references from an object map in a type-safe manner.
func extractGoalRefs(obj map[string]any) []string {
	return objects.ExtractGoalRefs(obj)
}

func deduplicateStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it != "" && !seen[it] {
			seen[it] = true
			out = append(out, it)
		}
	}
	return out
}

// generateAtomicBacklogItems slices criteria across discrete atomic units of effort.
func generateAtomicBacklogItems(
	title string,
	targetID string,
	targetReqID string,
	pipelineStatus string,
	ts int64,
	allCriteria []string,
	allTestCases []string,
	obj map[string]any,
	criteriaNeighbors ...[]map[string]any,
) []scenario.BacklogTemplate {
	var bliReqRefs []string
	if strings.HasPrefix(targetReqID, "REQ-") {
		bliReqRefs = []string{targetReqID}
	}
	var bliMilRefs []string
	if strings.HasPrefix(targetID, "MIL-") {
		bliMilRefs = []string{targetID}
	}
	bliGoalRefs := resolveAtomicBLIGoalRefs(targetID, targetReqID, obj, criteriaNeighbors...)

	if len(allCriteria) <= 1 {
		bliHint := randomTraceHint("BLI", ts)
		return []scenario.BacklogTemplate{buildAtomicBLITemplate(
			bliHint,
			fmt.Sprintf("Implement: %s", title),
			fmt.Sprintf("Implementation and verification pipeline for: %s", title),
			pipelineStatus, allCriteria, bliReqRefs, bliMilRefs, bliGoalRefs, allTestCases,
		)}
	}

	suffixes := []struct {
		titleSuffix string
		descSuffix  string
	}{
		{
			titleSuffix: "Core Capability & Functional Delivery",
			descSuffix:  "Primary implementation and core deliverables",
		},
		{
			titleSuffix: "Boundary Validation & Error Recovery",
			descSuffix:  "Boundary handling, input validation, and negative testing",
		},
		{
			titleSuffix: "Architecture Specification & Conformance",
			descSuffix:  "Architectural documentation, specification, and compliance",
		},
	}

	var blis []scenario.BacklogTemplate
	for idx, critID := range allCriteria {
		bliHint := randomTraceHint("BLI", ts+int64((idx+1)*500))
		titleSuffix := fmt.Sprintf("Verification Facet %d", idx+1)
		descSuffix := fmt.Sprintf("Implementation and verification for facet %d", idx+1)
		if idx < len(suffixes) {
			titleSuffix = suffixes[idx].titleSuffix
			descSuffix = suffixes[idx].descSuffix
		}
		blis = append(blis, buildAtomicBLITemplate(
			bliHint,
			fmt.Sprintf("Implement: %s - %s", title, titleSuffix),
			fmt.Sprintf("%s for: %s", descSuffix, title),
			pipelineStatus, []string{critID}, bliReqRefs, bliMilRefs, bliGoalRefs, allTestCases,
		))
	}
	return blis
}

func resolveAtomicBLIGoalRefs(targetID, targetReqID string, obj map[string]any, criteriaNeighbors ...[]map[string]any) []string {
	var bliGoalRefs []string
	if strings.HasPrefix(targetID, "GOAL-") {
		bliGoalRefs = []string{targetID}
	} else {
		bliGoalRefs = extractGoalRefs(obj)
	}
	if len(bliGoalRefs) == 0 {
		for _, list := range criteriaNeighbors {
			for _, n := range list {
				k := objects.GetString(n, "_kind")
				id := objects.GetString(n, objects.FieldKeyID)
				if strings.HasPrefix(id, "GOAL-") || k == objects.KindGoal {
					if gid := strings.TrimPrefix(id, "goal:"); gid != "" {
						bliGoalRefs = append(bliGoalRefs, gid)
					}
				} else if id == targetReqID || k == objects.KindRequirement || strings.HasPrefix(id, "REQ-") {
					bliGoalRefs = append(bliGoalRefs, extractGoalRefs(n)...)
				}
			}
		}
	}
	if len(bliGoalRefs) == 0 && strings.HasPrefix(targetReqID, "REQ-") {
		bliGoalRefs = append(bliGoalRefs, lookupRequirementGoalRefsFromStorage(targetReqID)...)
	}
	return deduplicateStrings(bliGoalRefs)
}

func lookupRequirementGoalRefsFromStorage(targetReqID string) []string {
	sp := openTracePipelineStorage()
	if sp == nil {
		return nil
	}
	reqObj, rerr := sp.Read(context.Background(), nil, targetReqID)
	if rerr != nil || reqObj == nil {
		return nil
	}
	return extractGoalRefs(reqObj)
}

func openTracePipelineStorage() storage.ObjectStorageProvider {
	if zqkenv.IsInTest() {
		testRoot := zqkenv.TestRoot().Get()
		if testRoot == "" {
			return nil
		}
		sp, err := storage.GetFileObjectStorageForTest(testRoot)
		if err != nil {
			return nil
		}
		return sp
	}
	root := cli.ResolveProjectRoot(".")
	if root == "" {
		return nil
	}
	sp, err := storage.GetFileObjectStorage(root)
	if err != nil {
		return nil
	}
	return sp
}

func buildAtomicBLITemplate(id, title, desc, status string, criteria, reqs, mils, goals, tests []string) scenario.BacklogTemplate {
	return scenario.BacklogTemplate{
		ID:              id,
		IDHint:          id,
		Title:           title,
		Description:     desc,
		Status:          status,
		CriteriaRefs:    criteria,
		RequirementRefs: reqs,
		MilestoneRefs:   mils,
		GoalRefs:        goals,
		TestCaseRefs:    tests,
		DocEntryRefs:    []string{},
		Priority:        "high",
		PriorityTier:    "P1",
	}
}

func validateTraceTargetKind(targetID string) error {
	if strings.HasPrefix(targetID, "REQ-") || strings.HasPrefix(targetID, "GOAL-") || strings.HasPrefix(targetID, "MIL-") {
		return nil
	}
	return fmt.Errorf("trace pipeline generation is only supported for requirements, goals, and milestones")
}

func runGenTracePipeline(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if len(args) == 0 {
			return fmt.Errorf("missing object ID")
		}
		targetID := args[0]
		if err := validateTraceTargetKind(targetID); err != nil {
			return err
		}

		criteriaCount := 3
		if flagCount, err := cmd.Flags().GetInt("criteria-count"); err == nil && flagCount >= 2 {
			criteriaCount = flagCount
		}

		return applyGeneratedTracePipelineForID(cmd, proc, targetID, criteriaCount)
	})(cmd, args)
}

// ApplyGeneratedTracePipelineFromCmd scaffolds missing criteria, test cases, and
// backlog items for a requirement, goal, or milestone. Used by `new object` so TPM
// mints cannot skip the traceability chain.
// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
func ApplyGeneratedTracePipelineFromCmd(cmd *cobra.Command, targetID string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		return applyGeneratedTracePipelineForID(cmd, proc, targetID, 3)
	})(cmd, nil)
}

func applyGeneratedTracePipelineForID(cmd *cobra.Command, proc *cli.Processor, targetID string, criteriaCount int) error {
	ctx, storageProvider, secCtx := processorContexts(proc)

	obj, err := storageProvider.Read(ctx, secCtx, targetID)
	if err != nil {
		return fmt.Errorf("failed to load target object %s: %w", targetID, err)
	}

	criteriaNeighbors := collectTracePipelineNeighbors(ctx, storageProvider, secCtx, targetID, obj)
	return applyGeneratedTracePipeline(cmd, proc, targetID, obj, criteriaNeighbors, criteriaCount)
}

func collectTracePipelineNeighbors(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, targetID string, obj map[string]any) []map[string]any {
	seenIDs := make(map[string]bool)
	var criteriaNeighbors []map[string]any
	appendNeighbor := func(n map[string]any) {
		id := objects.GetString(n, objects.FieldKeyID)
		if id != "" && !seenIDs[id] {
			seenIDs[id] = true
			criteriaNeighbors = append(criteriaNeighbors, n)
		}
	}

	// 1. Direct incoming & outgoing neighbors for targetID (e.g. BLIs, TestCases, Goals, Requirements)
	if neighbors, nerr := sp.GetNeighbors(ctx, secCtx, targetID, "both"); nerr == nil {
		for _, n := range neighbors {
			appendNeighbor(n)
		}
	} else {
		appendDirectedNeighbors(ctx, sp, secCtx, targetID, "incoming", appendNeighbor)
		appendDirectedNeighbors(ctx, sp, secCtx, targetID, "outgoing", appendNeighbor)
	}

	// 2. If target is a Milestone, inspect linked requirements and their outgoing neighbors
	if strings.HasPrefix(targetID, "MIL-") {
		collectMilestoneNeighbors(ctx, sp, secCtx, obj, appendNeighbor)
	}

	// 3. If target is a Goal, inspect linked requirements and their incoming neighbors
	if strings.HasPrefix(targetID, "GOAL-") {
		collectGoalNeighbors(ctx, sp, secCtx, criteriaNeighbors, appendNeighbor)
	}

	// 4. For any criteria referenced directly on targetID, get incoming neighbors
	if refs, ok := obj[objects.FieldKeyCriteriaRefs].([]any); ok && len(refs) > 0 {
		for _, r := range refs {
			appendDirectedNeighbors(ctx, sp, secCtx, fmt.Sprint(r), "incoming", appendNeighbor)
		}
	}
	return criteriaNeighbors
}

func appendDirectedNeighbors(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id, dir string, appendNeighbor func(map[string]any)) {
	if neighbors, err := sp.GetNeighbors(ctx, secCtx, id, dir); err == nil {
		for _, n := range neighbors {
			appendNeighbor(n)
		}
	}
}

func collectMilestoneNeighbors(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, obj map[string]any, appendNeighbor func(map[string]any)) {
	var reqIDs []string
	if rrefs, ok := obj[objects.FieldKeyRequirementRefs].([]any); ok {
		for _, r := range rrefs {
			reqIDs = append(reqIDs, fmt.Sprint(r))
		}
	} else if rrefs, ok := obj[objects.FieldKeyRequirementRefs].([]string); ok {
		reqIDs = append(reqIDs, rrefs...)
	}
	for _, rID := range reqIDs {
		if reqObj, rerr := sp.Read(ctx, secCtx, rID); rerr == nil && reqObj != nil {
			appendNeighbor(reqObj)
			appendDirectedNeighbors(ctx, sp, secCtx, rID, "outgoing", appendNeighbor)
		}
	}
}

func collectGoalNeighbors(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, criteriaNeighbors []map[string]any, appendNeighbor func(map[string]any)) {
	for _, n := range criteriaNeighbors {
		if objects.GetString(n, "_kind") != objects.KindRequirement {
			continue
		}
		reqID := objects.GetString(n, objects.FieldKeyID)
		if reqID == "" {
			continue
		}
		appendDirectedNeighbors(ctx, sp, secCtx, reqID, "incoming", appendNeighbor)
		if reqObj, roErr := sp.Read(ctx, secCtx, reqID); roErr == nil {
			if crs, ok := reqObj[objects.FieldKeyCriteriaRefs].([]any); ok {
				for _, cr := range crs {
					appendDirectedNeighbors(ctx, sp, secCtx, fmt.Sprint(cr), "incoming", appendNeighbor)
				}
			}
		}
	}
}

func resolveTraceTargetKind(targetID string) string {
	switch {
	case strings.HasPrefix(targetID, "REQ-"):
		return objects.KindRequirement
	case strings.HasPrefix(targetID, "GOAL-"):
		return objects.KindGoal
	case strings.HasPrefix(targetID, "MIL-"):
		return objects.KindMilestone
	default:
		return "unknown"
	}
}

func applyGeneratedTracePipeline(cmd *cobra.Command, proc *cli.Processor, targetID string, obj map[string]any, criteriaNeighbors []map[string]any, criteriaCount int) error {
	ctx, storageProvider, secCtx := processorContexts(proc)

	bundle, allCriteria, needCriteria := generateTracePipelineBundle(targetID, obj, criteriaNeighbors, criteriaCount)
	if bundle == nil {
		fmt.Fprintf(cmd.OutOrStdout(), "Pipeline is already fully established for %s (criteria: %s)\n", targetID, strings.Join(allCriteria, ", "))
		return nil
	}

	data, err := yaml.Marshal(bundle)
	if err != nil {
		return fmt.Errorf("failed to marshal dynamically generated bundle: %w", err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Generating missing traceability pipeline components for %s...\n", targetID)

	if strings.HasPrefix(targetID, "REQ-") {
		coerceRequirementPriorityForCASUpdate(obj)
		if uerr := storageProvider.Update(ctx, secCtx, targetID, obj); uerr != nil {
			return fmt.Errorf("failed to normalize requirement %s before trace pipeline: %w", targetID, uerr)
		}
	}

	targetKind := resolveTraceTargetKind(targetID)
	targetTitle := objects.GetString(obj, objects.FieldKeyTitle)

	applyOpts := &scenario.ApplyOptions{
		Storage:           storageProvider,
		TargetObjectID:    targetID,
		TargetKind:        targetKind,
		TargetTitle:       targetTitle,
		TargetPreExisted:  true,
		LinkedExistingIDs: []string{targetID},
		LinkageNote:       fmt.Sprintf("Target %s %s pre-existed in Knowledge Kernel. Generated pipeline components are being linked to it.", targetKind, targetID),
	}

	stopPulse := pulseMeaningfulActivityWhileWaiting(proc)
	summary, err := scenario.ApplyScenarioBundle(ctx, proc.ProjectRoot(), bytes.NewReader(data), scenario.ApplyObjectsOnly, applyOpts)
	stopPulse()
	process.TouchMeaningfulActivity()

	if err != nil {
		return fmt.Errorf("failed to apply generated bundle: %w", err)
	}

	if strings.HasPrefix(targetID, "REQ-") && needCriteria && len(summary.CreatedCriteriaIDs) > 0 {
		linkGeneratedCriteriaToRequirement(ctx, cmd, storageProvider, secCtx, proc.ProjectRoot(), targetID, obj, summary)
	}

	if strings.HasPrefix(targetID, "GOAL-") {
		if len(summary.CreatedRequirementIDs) > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "Minted requirement(s) referencing %s: %s\n", targetID, strings.Join(summary.CreatedRequirementIDs, ", "))
			summary.LinkageNote = fmt.Sprintf("Target goal %s pre-existed in Knowledge Kernel. Minted requirement (%s) with goal_refs and linked criteria, test cases, and backlog items to it.", targetID, strings.Join(summary.CreatedRequirementIDs, ", "))
		} else {
			summary.LinkageNote = fmt.Sprintf("Target goal %s pre-existed in Knowledge Kernel. Pipeline criteria, test cases, and backlog items linked to existing requirement hierarchy.", targetID)
		}
		emitTraceSummaryWithWarn(proc.ProjectRoot(), summary)
	}

	if strings.HasPrefix(targetID, "MIL-") {
		summary.LinkageNote = fmt.Sprintf("Target milestone %s pre-existed in Knowledge Kernel. Generated pipeline backlog items linked to milestone.", targetID)
		emitTraceSummaryWithWarn(proc.ProjectRoot(), summary)
	}

	printGeneratedPipelineSummary(cmd, summary)
	return nil
}

func linkGeneratedCriteriaToRequirement(ctx context.Context, cmd *cobra.Command, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot, targetID string, obj map[string]any, summary *scenario.BundleSummary) {
	if !storage.IsDraftPlaneOnly(projectRoot, objects.KindRequirement, targetID) {
		promoteDraftObjectsToOriginated(ctx, sp, secCtx, projectRoot, objects.KindCriteria, summary.CreatedCriteriaIDs)
		promoteDraftObjectsToOriginated(ctx, sp, secCtx, projectRoot, objects.KindTestCase, summary.CreatedTestCaseIDs)
		flushAndSyncCASIndices(projectRoot, objects.KindCriteria, summary.CreatedCriteriaIDs)
		flushAndSyncCASIndices(projectRoot, objects.KindTestCase, summary.CreatedTestCaseIDs)
	}

	reqRefs, ok := obj[objects.FieldKeyCriteriaRefs].([]any)
	if !ok {
		reqRefs = []any{}
	}
	for _, cid := range summary.CreatedCriteriaIDs {
		found := false
		for _, existing := range reqRefs {
			if fmt.Sprint(existing) == cid {
				found = true
				break
			}
		}
		if !found {
			reqRefs = append(reqRefs, cid)
		}
	}
	obj[objects.FieldKeyCriteriaRefs] = reqRefs
	coerceRequirementPriorityForCASUpdate(obj)

	if err := sp.Update(ctx, secCtx, targetID, obj); err != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "Warning: could not link requirement to new criteria due to lifecycle disparity: %v\n", err)
		fmt.Fprintf(cmd.OutOrStdout(), "Pipeline components were successfully generated but left unlinked in the draft plane.\n")
		summary.LinkageNote = fmt.Sprintf("Target requirement %s pre-existed. Pipeline components were generated but unlinked due to lifecycle disparity: %v", targetID, err)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "Linked %d new criteria to %s: %s\n", len(summary.CreatedCriteriaIDs), targetID, strings.Join(summary.CreatedCriteriaIDs, ", "))
		summary.LinkageNote = fmt.Sprintf("Target requirement %s pre-existed in Knowledge Kernel. Successfully linked %d criteria (%s), %d test case (%s), and %d backlog item (%s) to it.",
			targetID,
			len(summary.CreatedCriteriaIDs), strings.Join(summary.CreatedCriteriaIDs, ", "),
			len(summary.CreatedTestCaseIDs), strings.Join(summary.CreatedTestCaseIDs, ", "),
			len(summary.CreatedBacklogItemIDs), strings.Join(summary.CreatedBacklogItemIDs, ", "),
		)
	}
	emitTraceSummaryWithWarn(projectRoot, summary)
}

func promoteDraftObjectsToOriginated(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot, kind string, ids []string) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	for _, id := range ids {
		if !storage.IsDraftPlaneOnly(projectRoot, kind, id) {
			continue
		}
		obj, readErr := sp.Read(ctx, secCtx, id)
		if readErr != nil || obj == nil {
			continue
		}
		obj[objects.FieldKeyStatus] = objects.ObjectStatusOriginated
		if uerr := sp.Update(ctx, secCtx, id, obj); uerr != nil {
			logging.Fluent(logger).Warn("Failed to promote generated object to originated").
				String("kind", kind).
				String("id", id).
				String("error", uerr.Error()).
				Log()
		}
	}
}

func flushAndSyncCASIndices(projectRoot, kind string, ids []string) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if err := storage.FlushListingIndexForProjectRoot(projectRoot, kind); err != nil {
		logging.Fluent(logger).Warn("Failed to flush listing index").
			String("kind", kind).
			String("error", err.Error()).
			Log()
	}
	for _, id := range ids {
		if err := storage.SyncCASIndexMapping(projectRoot, kind, id); err != nil {
			logging.Fluent(logger).Warn("Failed to sync CAS index mapping").
				String("kind", kind).
				String("id", id).
				String("error", err.Error()).
				Log()
		}
	}
}

func emitTraceSummaryWithWarn(projectRoot string, summary *scenario.BundleSummary) {
	if err := scenario.EmitScenarioSummary(projectRoot, summary); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn("Failed to emit scenario summary").
			String("error", err.Error()).
			Log()
	}
}

func printGeneratedPipelineSummary(cmd *cobra.Command, summary *scenario.BundleSummary) {
	fmt.Fprintf(cmd.OutOrStdout(), "Pipeline updated successfully.\n")
	printCreatedIDSection(cmd, "Criteria", summary.CreatedCriteriaIDs)
	printCreatedIDSection(cmd, "Test Cases", summary.CreatedTestCaseIDs)
	printCreatedIDSection(cmd, "Backlog Items", summary.CreatedBacklogItemIDs)
}

func printCreatedIDSection(cmd *cobra.Command, label string, ids []string) {
	if len(ids) == 0 {
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "  - %s (%d):\n", label, len(ids))
	for _, id := range ids {
		fmt.Fprintf(cmd.OutOrStdout(), "    • %s\n", id)
	}
}

// coerceRequirementPriorityForCASUpdate maps legacy critical/high/medium/low onto
// requirement spec p0–p3 so gen-trace-pipeline can Update criteria_refs.
// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
func coerceRequirementPriorityForCASUpdate(obj map[string]any) {
	if obj == nil {
		return
	}
	raw, _ := obj[objects.FieldKeyPriority].(string)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "critical", "p0":
		obj[objects.FieldKeyPriority] = "p0"
	case "high", "p1":
		obj[objects.FieldKeyPriority] = "p1"
	case "medium", "p2":
		obj[objects.FieldKeyPriority] = "p2"
	case "low", "p3":
		obj[objects.FieldKeyPriority] = "p3"
	}
}

// pulseMeaningfulActivityWhileWaiting keeps the CLI idle watchdog from canceling while
// graph application takes a long time. Returns a stop func.
func pulseMeaningfulActivityWhileWaiting(proc *cli.Processor) (stop func()) {
	process.TouchMeaningfulActivity()
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("gen_trace_pipeline_pulse", "touch meaningful activity during scenario apply").
		StartSimple(func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					process.TouchMeaningfulActivity()
				}
			}
		})
	return func() {
		close(done)
	}
}
