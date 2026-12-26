package object

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/teleology"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2ObjectPolicyStudio_SuggestEvalRulesAndDryRun(t *testing.T) {
	// SuggestDSLTokens across empty, logical AND/OR, operator, field, partial, status/priority/default values
	if len(SuggestDSLTokens(objects.KindBacklogItem, "")) == 0 {
		t.Fatal("expected field suggestions on empty input")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "status == 'planned' &&")) == 0 {
		t.Fatal("expected field suggestions after &&")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "status ==")) == 0 {
		t.Fatal("expected status value suggestions")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "priority ==")) == 0 {
		t.Fatal("expected priority value suggestions")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "title ==")) == 0 {
		t.Fatal("expected generic value suggestions")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "status")) == 0 {
		t.Fatal("expected operator suggestions after field")
	}
	if len(SuggestDSLTokens(objects.KindBacklogItem, "is_")) == 0 {
		t.Fatal("expected partial operator suggestions")
	}

	// EvaluateDSLExpression across unary, binary, numeric, slice/string contains, missing, invalid
	obj := map[string]any{
		objects.FieldKeyID:     "BLI-1",
		objects.FieldKeyTitle:  "Build Widget",
		objects.FieldKeyStatus: "planned",
		"score":                10,
		"tags":                 []string{"alpha", "beta"},
		"any_tags":             []any{"one", "two"},
		"empty_slice":          []string{},
	}
	trueExprs := []string{
		"",
		"title is_populated && empty_slice is_empty",
		"status == 'planned' AND status != 'draft'",
		"missing_field != 'x'",
		"tags contains 'alpha' && tags not_contains 'gamma'",
		"any_tags contains 'two' && title contains 'Widget'",
		"score > 5 && score < 20 && score >= 10 && score <= 10",
	}
	for _, expr := range trueExprs {
		if ok, err := EvaluateDSLExpression(expr, obj); err != nil || !ok {
			t.Fatalf("expected true for %q, got ok=%v err=%v", expr, ok, err)
		}
	}
	if ok, err := EvaluateDSLExpression("score > notanumber", obj); err != nil || ok {
		t.Fatalf("expected false for non-numeric compare, got ok=%v err=%v", ok, err)
	}
	if _, err := EvaluateDSLExpression("broken_clause_only", obj); err == nil {
		t.Fatal("expected error for unsupported DSL clause")
	}

	// DefaultPolicyRulesForKind + RunPolicyStudioDryRun (nil sp, list error, pass & fail)
	rules := append(DefaultPolicyRulesForKind(objects.KindBacklogItem), DefaultPolicyRulesForKind(objects.KindCriteria)...)
	rules = append(rules, DefaultPolicyRulesForKind(objects.KindGoal)...)
	if _, err := RunPolicyStudioDryRun(context.Background(), nil, nil, nil, objects.KindGoal, rules); err == nil {
		t.Fatal("expected nil storage error")
	}
	errStub := &objectWave2StubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list err")
		},
	}
	if _, err := RunPolicyStudioDryRun(context.Background(), errStub, nil, nil, objects.KindGoal, rules); err == nil {
		t.Fatal("expected list error")
	}
	okStub := &objectWave2StubStorage{
		listFn: func(context.Context, *storage.SecurityContext, *storage.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{obj, {objects.FieldKeyID: "BLI-2"}}}, nil
		},
	}
	res, err := RunPolicyStudioDryRun(context.Background(), okStub, nil, nil, objects.KindBacklogItem, DefaultPolicyRulesForKind(objects.KindGoal))
	if err != nil || len(res) != 2 || res[0].Passed {
		t.Fatalf("unexpected dry-run results: %+v err=%v", res, err)
	}
}

func TestWave2ObjectDraftPromote_CandidatesStateAndFailureFormatting(t *testing.T) {
	if cmd := NewDraftPromoteCmd(); cmd == nil {
		t.Fatal("expected NewDraftPromoteCmd")
	}
	root := t.TempDir()
	shardDir := filepath.Join(root, "drafts", "ab")
	if err := fileutil.MkdirAll(shardDir, 0755); err != nil {
		t.Fatalf("mkdir shardDir: %v", err)
	}
	draftFile := filepath.Join(shardDir, "GOAL-1.yaml")
	if err := fileutil.WriteFile(draftFile, []byte("id: GOAL-1\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write draftFile: %v", err)
	}

	matched := []storage.ObjectDraftPlaneCandidate{
		{ID: "GOAL-1", Kind: objects.KindGoal, Status: "draft", Path: draftFile},
		{ID: "GOAL-2", Kind: objects.KindGoal, Status: "draft", Path: ""},
	}
	if rej := collectDraftTeleologyRejections(root, matched); len(rej) != 0 {
		t.Fatalf("expected empty rejections when taxonomy disabled, got %v", rej)
	}
	rejections := map[string]*teleology.TeleologicalReceipt{
		"GOAL-2": {Status: "TELEOLOGICAL_DRIFT_REFUSED", Cause: "drift", Boundary: "scope"},
	}

	// buildDraftPromoteCandidates: dryRun true & false
	idsDry, candsDry, failedDry := buildDraftPromoteCandidates(matched, rejections, true)
	if len(idsDry) != 1 || candsDry[0]["action"] != "would_promote" || len(failedDry) != 1 {
		t.Fatalf("unexpected dry candidates: ids=%v cands=%v failed=%v", idsDry, candsDry, failedDry)
	}
	idsLive, candsLive, failedLive := buildDraftPromoteCandidates(matched, rejections, false)
	if len(idsLive) != 1 || candsLive[0]["action"] != "promote_queued" || len(failedLive) != 1 {
		t.Fatalf("unexpected live candidates: ids=%v cands=%v failed=%v", idsLive, candsLive, failedLive)
	}

	// formatDraftPromoteFailureSummary + finalizeDraftPromoteFailure
	errWithTotal := formatDraftPromoteFailureSummary("failed %d of %d:\n%s", failedLive, 2)
	errNoTotal := formatDraftPromoteFailureSummary("refused %d:\n%s", failedLive, 0)
	if !strings.Contains(errWithTotal.Error(), "GOAL-2") || !strings.Contains(errNoTotal.Error(), "GOAL-2") {
		t.Fatalf("unexpected failure summary errors: %v | %v", errWithTotal, errNoTotal)
	}
	cmd, out := newWave2OutputCmd(t, "json")
	if err := finalizeDraftPromoteFailure(cmd, map[string]any{}, 1, failedLive, errWithTotal); err == nil || out.Len() == 0 {
		t.Fatalf("unexpected finalizeDraftPromoteFailure: out=%q err=%v", out.String(), err)
	}

	// draftPromoteBatchState: resolveKind, isPromoted, markPromotedAndPrune, recordFailure
	st := newDraftPromoteBatchState(root, matched, candsLive, failedLive)
	if st.resolveKind("GOAL-1") != objects.KindGoal || st.isPromoted("GOAL-1") {
		t.Fatal("unexpected resolveKind/isPromoted")
	}
	st.markPromotedAndPrune("GOAL-1")
	if len(st.promotedIDs) != 1 || st.candidates[0]["action"] != "promoted" || fileutil.Exists(draftFile) {
		t.Fatalf("markPromotedAndPrune did not prune draft file: promoted=%v cands=%v", st.promotedIDs, st.candidates)
	}
	st.recordFailure("GOAL-2", errors.New("gate failed"))
	if st.candidates[1]["action"] != "failed" || len(st.failedItems) != 2 {
		t.Fatalf("unexpected recordFailure state: cands=%v failed=%v", st.candidates, st.failedItems)
	}
}
