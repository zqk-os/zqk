package traversal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type unknownExprForTest struct{}

func (unknownExprForTest) isExpr() {}

type failingWriterForTest struct{}

func (failingWriterForTest) Write(_ []byte) (int, error) {
	return 0, errors.New("synthetic write error")
}

func writeTestFile(t *testing.T, target string, content []byte) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(target), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(target), err)
	}
	if err := fileutil.WriteFile(target, content, paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
}

func TestExecutor_MetricsAccessorsAndMultiKeyJoin(t *testing.T) {
	// Exercise AST Expr marker methods directly.
	ComparisonExpr{}.isExpr()
	LogicalExpr{}.isExpr()
	NotExpr{}.isExpr()
	ExistsExpr{}.isExpr()

	idx := NewGraphIndex()
	idx.AddNode("G-1", "goal", map[string]any{"status": "active", "priority": 1})
	idx.AddNode("G-2", "goal", map[string]any{"status": "active", "priority": 2})
	idx.AddEdge("G-1", "depends_on", "G-2")

	exec := NewQueryExecutor(idx)
	q := "MATCH (a:goal)-[r:depends_on]->(b:goal) WHERE a.status = 'active' RETURN DISTINCT a.id ORDER BY a.id LIMIT 1"
	ast, err := ParseZPARQL(q)
	if err != nil {
		t.Fatalf("ParseZPARQL failed: %v", err)
	}
	res, err := exec.Execute(context.Background(), ast)
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("Execute failed: res=%+v err=%v", res, err)
	}

	if !exec.SeedElapsedSet() || exec.LastSeedElapsedMs() < 0 {
		t.Fatalf("unexpected seed metrics: set=%v ms=%v", exec.SeedElapsedSet(), exec.LastSeedElapsedMs())
	}
	if !exec.FilterMetricsSet() || exec.LastFilterInput() < 1 || exec.LastFilterOutput() < 1 || exec.LastFilterElapsedMs() < 0 {
		t.Fatalf("unexpected filter metrics: set=%v in=%d out=%d", exec.FilterMetricsSet(), exec.LastFilterInput(), exec.LastFilterOutput())
	}
	if !exec.ProjectMetricsSet() || exec.LastProjectOutput() < 1 || exec.LastProjectElapsedMs() < 0 {
		t.Fatalf("unexpected project metrics: set=%v out=%d", exec.ProjectMetricsSet(), exec.LastProjectOutput())
	}
	if !exec.ExpandMetricsSet() || exec.LastExpandInput() < 1 || exec.LastExpandOutput() < 1 || exec.LastExpandElapsedMs() < 0 {
		t.Fatalf("unexpected expand metrics: set=%v in=%d out=%d", exec.ExpandMetricsSet(), exec.LastExpandInput(), exec.LastExpandOutput())
	}
	if !exec.SortMetricsSet() || exec.LastSortOutput() < 1 || exec.LastSortElapsedMs() < 0 {
		t.Fatalf("unexpected sort metrics: set=%v out=%d", exec.SortMetricsSet(), exec.LastSortOutput())
	}
	if !exec.LimitMetricsSet() || exec.LastLimitOutput() != 1 || exec.LastLimitElapsedMs() < 0 {
		t.Fatalf("unexpected limit metrics: set=%v out=%d", exec.LimitMetricsSet(), exec.LastLimitOutput())
	}
	if !exec.DistinctMetricsSet() || exec.LastDistinctOutput() < 1 || exec.LastDistinctElapsedMs() < 0 {
		t.Fatalf("unexpected distinct metrics: set=%v out=%d", exec.DistinctMetricsSet(), exec.LastDistinctOutput())
	}

	// Exercise joinBindings with 2 shared join keys.
	left := []map[string]string{{"a": "1", "b": "2", "x": "L"}}
	right := []map[string]string{{"a": "1", "b": "2", "y": "R"}, {"a": "1", "b": "3", "y": "N"}}
	joined := joinBindings(left, right)
	if len(joined) != 1 || joined[0]["x"] != "L" || joined[0]["y"] != "R" {
		t.Fatalf("expected 1 multi-key joined row, got %+v", joined)
	}
}

func TestExecutor_EvalTruthCompareAndTraversalBoundaries(t *testing.T) {
	idx := NewGraphIndex()
	idx.AddNode("A", "goal", map[string]any{"status": "open", "score": 10})
	idx.AddNode("B", "goal", map[string]any{"status": "open", "score": 20})
	idx.AddNode("C", "goal", map[string]any{"status": "closed", "score": 30})
	idx.AddEdge("A", "rel", "B")
	idx.AddEdge("B", "rel", "C")
	exec := NewQueryExecutor(idx)

	if _, err := exec.ExecutePlanned(context.Background(), nil, nil); err == nil {
		t.Fatal("expected error executing nil AST")
	}

	// traverseEdge: MaxDepth 0, undirected, and 2-hop depth.
	if got := exec.traverseEdge("A", EdgePattern{Direction: DirectionOutgoing, EdgeType: "rel", MinDepth: 1, MaxDepth: 0}); len(got) != 0 {
		t.Fatalf("expected 0 nodes for MaxDepth=0, got %v", got)
	}
	if got := exec.traverseEdge("B", EdgePattern{Direction: DirectionUndirected, EdgeType: "rel", MinDepth: 1, MaxDepth: 1}); len(got) != 2 {
		t.Fatalf("expected 2 undirected neighbors for B, got %v", got)
	}
	if got := exec.traverseEdge("A", EdgePattern{Direction: DirectionOutgoing, EdgeType: "rel", MinDepth: 1, MaxDepth: 2}); len(got) != 2 {
		t.Fatalf("expected 2 nodes within depth 2 from A, got %v", got)
	}

	// evaluateExprTruth edge cases: unknown/false bindings, logical errors, NOT unknown, unsupported expr.
	rightRef := &PropertyRef{Variable: "b", Field: "status"}
	if tv, err := exec.evaluateExprTruth(map[string]string{}, ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, RightRef: rightRef}); err != nil || tv != truthUnknown {
		t.Fatalf("expected truthUnknown for missing var with RightRef, got tv=%v err=%v", tv, err)
	}
	if tv, err := exec.evaluateExprTruth(map[string]string{"a": "MISSING"}, ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, RightRef: rightRef}); err != nil || tv != truthUnknown {
		t.Fatalf("expected truthUnknown for missing node with RightRef, got tv=%v err=%v", tv, err)
	}
	if tv, err := exec.evaluateExprTruth(map[string]string{"a": "MISSING"}, ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, Value: "open"}); err != nil || tv != truthFalse {
		t.Fatalf("expected truthFalse for missing node without RightRef, got tv=%v err=%v", tv, err)
	}

	badExpr := unknownExprForTest{}
	trueCmp := ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, Value: "open"}
	falseCmp := ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, Value: "closed"}
	unkCmp := ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "status"}, Op: OpEq, RightRef: rightRef}
	b := map[string]string{"a": "A"}

	if _, err := exec.evaluateExprTruth(b, LogicalExpr{Op: "AND", Left: trueCmp, Right: badExpr}); err == nil {
		t.Fatal("expected error from AND right expr")
	}
	if _, err := exec.evaluateExprTruth(b, LogicalExpr{Op: "OR", Left: badExpr, Right: trueCmp}); err == nil {
		t.Fatal("expected error from OR left expr")
	}
	if _, err := exec.evaluateExprTruth(b, LogicalExpr{Op: "OR", Left: falseCmp, Right: badExpr}); err == nil {
		t.Fatal("expected error from OR right expr")
	}
	if tv, err := exec.evaluateExprTruth(b, LogicalExpr{Op: "OR", Left: falseCmp, Right: trueCmp}); err != nil || tv != truthTrue {
		t.Fatalf("expected OR false/true -> truthTrue, got tv=%v err=%v", tv, err)
	}
	if tv, err := exec.evaluateExprTruth(b, LogicalExpr{Op: "OR", Left: falseCmp, Right: falseCmp}); err != nil || tv != truthFalse {
		t.Fatalf("expected OR false/false -> truthFalse, got tv=%v err=%v", tv, err)
	}
	if _, err := exec.evaluateExprTruth(b, NotExpr{Inner: badExpr}); err == nil {
		t.Fatal("expected error from NOT inner expr")
	}
	if tv, err := exec.evaluateExprTruth(b, NotExpr{Inner: unkCmp}); err != nil || tv != truthUnknown {
		t.Fatalf("expected NOT unknown -> truthUnknown, got tv=%v err=%v", tv, err)
	}

	// compareValues, orderingTruth, orderingNumber, lookupWithProjection, resolveCaseValue edge cases.
	if ok, err := compareValues("z", OpIn, []any{"a", "b"}); err != nil || ok {
		t.Fatalf("expected false for OpIn []any miss, got ok=%v err=%v", ok, err)
	}
	if ok, err := compareValues("z", OpIn, []string{"a", "b"}); err != nil || ok {
		t.Fatalf("expected false for OpIn []string miss, got ok=%v err=%v", ok, err)
	}
	if ok, err := compareValues("a", ComparisonOp("UNKNOWN"), "a"); err != nil || ok {
		t.Fatalf("expected false for unknown ComparisonOp, got ok=%v err=%v", ok, err)
	}
	if tv := orderingTruth("abc", ComparisonOp("UNKNOWN"), "def"); tv != truthUnknown {
		t.Fatalf("expected unknown for unknown string ordering op, got %v", tv)
	}
	if tv := orderingTruth(1, ComparisonOp("UNKNOWN"), 2); tv != truthUnknown {
		t.Fatalf("expected unknown for unknown numeric ordering op, got %v", tv)
	}
	if _, ok := orderingNumber(true); ok {
		t.Fatal("expected orderingNumber(bool) == false")
	}
	if _, ok := lookupWithProjection([]ProjectionItem{{Variable: "x", Alias: "ax"}}, "missing"); ok {
		t.Fatal("expected lookupWithProjection miss")
	}
	if got := exec.resolveCaseValue(b, nil); got != nil {
		t.Fatalf("expected nil from resolveCaseValue(nil), got %v", got)
	}
	if got := exec.resolveCaseValue(b, &CaseExpr{When: badExpr, Then: "y", Else: "n"}); got != nil {
		t.Fatalf("expected nil from resolveCaseValue with error When, got %v", got)
	}
}

func TestIDLookup_PointerVariantsAndNegativeBoundaries(t *testing.T) {
	if _, ok := SingleIDLookup(nil); ok {
		t.Fatal("expected false for nil AST")
	}
	// Non-string inline ID filter and conflicting WHERE ID.
	nonStrAST := &QueryAST{Patterns: []PathPattern{{Nodes: []NodePattern{{Variable: "n", Filters: map[string]any{"id": 123}}}}}}
	if _, ok := SingleIDLookup(nonStrAST); ok {
		t.Fatal("expected false for non-string inline id filter")
	}
	conflictAST := &QueryAST{
		Patterns: []PathPattern{{Nodes: []NodePattern{{Variable: "n", Filters: map[string]any{"id": "G-1"}}}}},
		Where:    ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "id"}, Op: OpEq, Value: "G-2"},
	}
	if _, ok := SingleIDLookup(conflictAST); ok {
		t.Fatal("expected false for conflicting inline and WHERE id")
	}

	// exprNeedsOtherNodes pointer variants.
	rr := &PropertyRef{Variable: "b", Field: "id"}
	if !exprNeedsOtherNodes(ExistsExpr{}) || !exprNeedsOtherNodes(&ExistsExpr{}) {
		t.Fatal("expected ExistsExpr to require other nodes")
	}
	if !exprNeedsOtherNodes(&LogicalExpr{Left: &ComparisonExpr{RightRef: rr}}) {
		t.Fatal("expected *LogicalExpr with RightRef to require other nodes")
	}
	if !exprNeedsOtherNodes(&NotExpr{Inner: &ComparisonExpr{RightRef: rr}}) {
		t.Fatal("expected *NotExpr with RightRef to require other nodes")
	}
	if exprNeedsOtherNodes(unknownExprForTest{}) {
		t.Fatal("expected unknown expr not to require other nodes")
	}

	// conjunctiveID, comparisonID, containsIDPredicate pointer & negative branches.
	idEq1 := ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "id"}, Op: OpEq, Value: "G-1"}
	idEq2 := ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "id"}, Op: OpEq, Value: "G-2"}
	otherEq := ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "status"}, Op: OpEq, Value: "active"}
	badVar := ComparisonExpr{Property: PropertyRef{Variable: "m", Field: "id"}, Op: OpEq, Value: "G-1"}
	neqID := ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "id"}, Op: OpNotEq, Value: "G-1"}
	emptyID := ComparisonExpr{Property: PropertyRef{Variable: "n", Field: "id"}, Op: OpEq, Value: ""}

	if id, found, ok := conjunctiveID((*ComparisonExpr)(nil), "n"); id != "" || found || !ok {
		t.Fatalf("expected empty ok for nil *ComparisonExpr, got %q %v %v", id, found, ok)
	}
	if id, found, ok := conjunctiveID(&idEq1, "n"); id != "G-1" || !found || !ok {
		t.Fatalf("expected G-1 for *ComparisonExpr, got %q %v %v", id, found, ok)
	}
	if id, found, ok := conjunctiveID(LogicalExpr{Op: "AND", Left: idEq1, Right: idEq2}, "n"); id != "G-1" || !found || !ok {
		t.Fatalf("expected left ID for conflicting AND IDs, got %q %v %v", id, found, ok)
	}
	if id, found, ok := conjunctiveID(LogicalExpr{Op: "AND", Left: otherEq, Right: idEq2}, "n"); id != "G-2" || !found || !ok {
		t.Fatalf("expected right ID for AND with right-only ID, got %q %v %v", id, found, ok)
	}
	if _, _, ok := conjunctiveID(LogicalExpr{Op: "AND", Left: badVar, Right: idEq1}, "n"); ok {
		t.Fatal("expected !ok when AND left has wrong variable id comparison")
	}
	if _, found, ok := conjunctiveID(&LogicalExpr{Op: "OR", Left: otherEq, Right: otherEq}, "n"); found || !ok {
		t.Fatalf("expected (false, true) for OR without ID predicate, got found=%v ok=%v", found, ok)
	}
	if _, _, ok := conjunctiveID((*LogicalExpr)(nil), "n"); !ok {
		t.Fatal("expected ok for nil *LogicalExpr")
	}
	if _, found, ok := conjunctiveID(&NotExpr{Inner: otherEq}, "n"); found || !ok {
		t.Fatalf("expected (false, true) for NOT without ID predicate, got found=%v ok=%v", found, ok)
	}
	if _, _, ok := conjunctiveID((*NotExpr)(nil), "n"); !ok {
		t.Fatal("expected ok for nil *NotExpr")
	}
	if _, _, ok := conjunctiveID(unknownExprForTest{}, "n"); !ok {
		t.Fatal("expected ok for unknown expr")
	}
	if _, found, ok := comparisonID(neqID, "n"); found || !ok {
		t.Fatalf("expected (false, true) for != id, got found=%v ok=%v", found, ok)
	}
	if _, _, ok := comparisonID(emptyID, "n"); ok {
		t.Fatal("expected !ok for empty string id equality")
	}

	if !containsIDPredicate(&idEq1, "n") || !containsIDPredicate(&LogicalExpr{Left: &idEq1}, "n") || !containsIDPredicate(&NotExpr{Inner: &idEq1}, "n") {
		t.Fatal("expected containsIDPredicate true for pointer variants")
	}
	if containsIDPredicate(unknownExprForTest{}, "n") {
		t.Fatal("expected containsIDPredicate false for unknown expr")
	}
}

func TestEphemeralScope_AndGraphIndexSnapshotBoundaries(t *testing.T) {
	// 1. Ephemeral scope collection & exclusion boundaries.
	nilAccess := collectExplicitEphemeralAccess(nil)
	if len(nilAccess.kinds) != 0 || len(nilAccess.ids) != 0 {
		t.Fatalf("expected empty access for nil AST, got %+v", nilAccess)
	}

	ephemKind := "audit_event"
	cmpKind := ComparisonExpr{Property: PropertyRef{Variable: "x", Field: "kind"}, Op: OpIn, Value: []any{ephemKind}}
	cmpID := ComparisonExpr{Property: PropertyRef{Variable: "x", Field: "id"}, Op: OpIn, Value: []string{"MSG-1"}}
	astWithPtrs := &QueryAST{
		Patterns: []PathPattern{{Nodes: []NodePattern{{
			Variable: "n",
			Filters: map[string]any{
				"kind": []string{ephemKind},
				"id":   []any{"MSG-2"},
			},
		}}}},
		Where: &LogicalExpr{
			Op:    "AND",
			Left:  &cmpKind,
			Right: &NotExpr{Inner: &ExistsExpr{Pattern: PathPattern{Nodes: []NodePattern{{Filters: map[string]any{"id": "MSG-3"}}}}}},
		},
	}
	access := collectExplicitEphemeralAccess(astWithPtrs)
	access.collectExpr(&cmpID)
	access.collectExpr(ExistsExpr{Pattern: PathPattern{Nodes: []NodePattern{{Filters: map[string]any{"id": "MSG-4"}}}}})
	if !access.kinds[ephemKind] || !access.ids["MSG-1"] || !access.ids["MSG-2"] || !access.ids["MSG-3"] || !access.ids["MSG-4"] {
		t.Fatalf("expected collected ephemeral kinds & IDs, got %+v", access)
	}

	exec := NewQueryExecutor(NewGraphIndex())
	node := map[string]any{"kind": ephemKind}
	if exec.excludesEphemeralNode("MSG-9", node, NodePattern{Kind: ephemKind}) {
		t.Fatal("explicit pattern kind should not exclude ephemeral node")
	}
	if exec.excludesEphemeralNode("MSG-9", node, NodePattern{Filters: map[string]any{"kind": ephemKind}}) {
		t.Fatal("inline kind filter should not exclude ephemeral node")
	}
	if exec.excludesEphemeralNode("MSG-9", node, NodePattern{Filters: map[string]any{"id": "MSG-9"}}) {
		t.Fatal("inline id filter should not exclude ephemeral node")
	}

	// 2. GraphIndexSnapshot: nil guards, RestoreGraphIndex fallback, CopyKinds, ReplaceNode, DropKind.
	var nilIdx *GraphIndex
	if snap := nilIdx.Snapshot(); len(snap.Nodes) != 0 {
		t.Fatalf("expected empty snapshot from nil index, got %+v", snap)
	}
	if cp := nilIdx.CopyKinds([]string{"goal"}); len(cp.nodes) != 0 {
		t.Fatalf("expected empty copy from nil index, got %+v", cp)
	}
	nilIdx.DropKind("goal")
	nilIdx.DropNode("x")
	nilIdx.ReplaceNode("x", "goal", nil)

	restored := RestoreGraphIndex(GraphIndexSnapshot{
		Nodes: []GraphIndexNode{
			{ID: "", Kind: "goal"},
			{ID: "G-1", Kind: "goal", Fields: map[string]any{"title": "one"}},
			{ID: "R-1", Kind: "requirement", Fields: map[string]any{"title": "req"}},
		},
		Edges: []GraphIndexEdge{
			{Source: "G-1", Relation: "has", Target: "R-1"},
			{Source: "R-1", Relation: "parent", Target: "G-1"},
		},
	})
	if len(restored.CopyKinds(nil).nodes) != 2 {
		t.Fatal("CopyKinds(nil) should copy all nodes")
	}
	if len(restored.CopyKinds([]string{"goal"}).nodes) != 1 {
		t.Fatal("CopyKinds(['goal']) should copy only goal nodes")
	}

	// ReplaceNode drops outgoing edges of G-1 while preserving incoming edges from R-1.
	restored.ReplaceNode("G-1", "goal", map[string]any{"title": "updated"})
	if out := restored.GetOutEdges("G-1", "has"); len(out) != 0 {
		t.Fatalf("expected outgoing edges cleared by ReplaceNode, got %v", out)
	}
	if in := restored.GetInEdges("G-1", "parent"); len(in) != 1 || in[0] != "R-1" {
		t.Fatalf("expected incoming edge preserved by ReplaceNode, got %v", in)
	}
	restored.DropNode("")
	restored.mu.Lock()
	restored.kindIndex["ghost"] = []string{"MISSING-ID"}
	restored.mu.Unlock()
	restored.DropKind("ghost")
}

func TestPersistedQueryIndex_AndFingerprintBoundaries(t *testing.T) {
	root := t.TempDir()

	// 1. LoadPersistedQueryIndex early bypass paths: nil source, ActiveVocabularySchemes, non-subset kinds.
	if idx := LoadPersistedQueryIndex(PersistedQueryIndexRequest{}); len(idx.nodes) != 0 {
		t.Fatalf("expected empty index for empty request, got %d nodes", len(idx.nodes))
	}
	src := &countingQueryIndexSource{
		lists: map[string]int{},
		fail: map[string]error{
			"unknown_kind": errors.New("unknown object kind: unknown_kind"),
			"denied_kind":  storage.ErrPermissionDenied,
			"broken_kind":  errors.New("transient io failure"),
		},
		objects: map[string][]map[string]any{
			"goal": {
				{
					"id":         "G-1",
					"depends_on": "G-2",
					"parent_ref": "E-1",
					"goal_refs":  []string{"G-3", ""},
					"extra_refs": []any{"X-1", 42},
				},
				{"title": "missing-id"},
			},
			"epic": {
				{"id": "E-1"},
			},
		},
	}

	secWithVocab := &pkgctx.SecurityContext{ActiveVocabularySchemes: []string{"VOC-1"}}
	vocabIdx := LoadPersistedQueryIndex(PersistedQueryIndexRequest{
		ProjectRoot: root, Source: src, Security: secWithVocab, AllKinds: []string{"goal"},
	})
	if _, ok := vocabIdx.GetNode("G-1"); !ok {
		t.Fatal("expected G-1 loaded with ActiveVocabularySchemes bypass")
	}
	if len(kindsForBuild(PersistedQueryIndexRequest{Kinds: []string{"goal"}, AllKinds: []string{"goal", "epic"}})) != 1 {
		t.Fatal("expected kindsForBuild to prefer non-empty Kinds")
	}

	nonSubsetIdx := LoadPersistedQueryIndex(PersistedQueryIndexRequest{
		ProjectRoot: root, Source: src, AllKinds: []string{"goal"}, Kinds: []string{"epic"},
	})
	if len(nonSubsetIdx.nodes) != 1 {
		t.Fatalf("expected 1 node from non-subset build, got %d", len(nonSubsetIdx.nodes))
	}

	// AddQueryObject & AddQueryObjectEdges nil/edge branches.
	AddQueryObject(nil, "goal", map[string]any{"id": "G-1"})
	AddQueryObject(vocabIdx, "goal", map[string]any{"title": "no-id"})
	AddQueryObjectEdges(nil, "G-1", map[string]any{"depends_on": "G-2"})

	// refreshChangedKinds: unknown kind, permission denied, empty result, transient error.
	if ok := refreshChangedKinds(PersistedQueryIndexRequest{Context: context.Background(), Source: src}, vocabIdx,
		[]string{"unknown_kind", "denied_kind"}, []string{"unknown_kind", "denied_kind"}); !ok {
		t.Fatal("expected refreshChangedKinds to tolerate unknown/denied kinds")
	}
	if ok := refreshChangedKinds(PersistedQueryIndexRequest{Context: context.Background(), Source: src}, vocabIdx,
		[]string{"broken_kind"}, []string{"broken_kind"}); ok {
		t.Fatal("expected refreshChangedKinds to return false on transient error")
	}
	if _, complete := buildQueryIndexChecked(PersistedQueryIndexRequest{Source: src}, []string{"broken_kind"}); complete {
		t.Fatal("expected incomplete build on transient error")
	}

	// readPersistedQueryIndex negative boundaries: bad checksum, bad gob, mismatched header, mismatched kind set.
	cachePath := filepath.Join(root, "bad.gob")
	writeTestFile(t, cachePath, make([]byte, sha256.Size+4))
	if _, ok := readPersistedQueryIndex(cachePath, root, "s", []string{"goal"}); ok {
		t.Fatal("expected false for bad checksum")
	}
	badGob := []byte("not-a-valid-gob-stream")
	badSum := sha256.Sum256(badGob)
	writeTestFile(t, cachePath, append(badGob, badSum[:]...))
	if _, ok := readPersistedQueryIndex(cachePath, root, "s", []string{"goal"}); ok {
		t.Fatal("expected false for invalid gob payload")
	}
	var goodBuf bytes.Buffer
	if err := gob.NewEncoder(&goodBuf).Encode(persistedQueryIndexFile{
		Version: persistedQueryIndexVersion, ProjectRoot: filepath.Clean(root), Scope: "wrong-scope", Kinds: []string{"goal"},
	}); err != nil {
		t.Fatalf("encode gob: %v", err)
	}
	goodSum := sha256.Sum256(goodBuf.Bytes())
	writeTestFile(t, cachePath, append(goodBuf.Bytes(), goodSum[:]...))
	if _, ok := readPersistedQueryIndex(cachePath, root, "s", []string{"goal"}); ok {
		t.Fatal("expected false for mismatched scope")
	}
	if sameKindSet([]string{"a"}, []string{"a", "b"}) || sameKindSet([]string{"a"}, []string{"b"}) {
		t.Fatal("expected sameKindSet false for mismatched slices")
	}
}

func TestQueryStorageFingerprint_StreamStateAndClassificationBoundaries(t *testing.T) {
	if _, err := QueryStorageFingerprint(""); err == nil {
		t.Fatal("expected error for blank projectRoot")
	}

	root := t.TempDir()
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	writeTestFile(t, filepath.Join(stateDir, "stream_deleted_goal.jsonl"), []byte("{}\n"))
	writeTestFile(t, filepath.Join(stateDir, "stream_registry_goal_001.json"), []byte("{}\n"))
	writeTestFile(t, filepath.Join(stateDir, "other.json"), []byte("{}\n"))
	if err := fileutil.MkdirAll(filepath.Join(stateDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	writeTestFile(t, filepath.Join(root, paths.ProcessDir, "goal", ".goal.index"), []byte("idx"))

	fp1, err := QueryStorageFingerprint(root)
	if err != nil || fp1 == "" {
		t.Fatalf("QueryStorageFingerprint failed: fp=%q err=%v", fp1, err)
	}

	dirs := newKindDirectoryIndex([]string{"goal"})
	if got := dirs.kindForName(".goal.index"); got != "goal" {
		t.Fatalf("expected goal from .goal.index, got %q", got)
	}
	if got := dirs.kindForName(".goal.hashes"); got != "goal" {
		t.Fatalf("expected goal from .goal.hashes, got %q", got)
	}
	if k, assign := classifyChildFingerprint(dirs, "process", true, true, true, ""); k != "" || !assign {
		t.Fatalf("expected ('', true) for top process dir, got (%q, %v)", k, assign)
	}
	if k, assign := classifyChildFingerprint(dirs, "plain.txt", false, true, false, "parent"); k != "parent" || assign {
		t.Fatalf("expected ('parent', false) for plain file, got (%q, %v)", k, assign)
	}
	if _, ok := (queryStorageState{Global: "a"}).changedKinds(queryStorageState{Global: "b"}); ok {
		t.Fatal("expected changedKinds ok=false when global fingerprints differ")
	}

	// Blocked stateDir (regular file) returns ReadDir error in queryStorageFingerprint.
	blockedRoot := t.TempDir()
	writeTestFile(t, filepath.Join(blockedRoot, paths.ProjectDataDir, paths.StateDir), []byte("file-not-dir"))
	if _, err := QueryStorageFingerprint(blockedRoot); err == nil {
		t.Fatal("expected error when .zqk/state is a regular file")
	}
}

func TestPlannerPushdownAndStreamingPortable_Boundaries(t *testing.T) {
	// 1. Planner & Pushdown boundaries.
	p := NewQueryPlanner(NewGraphIndex())
	if _, err := p.PlanAST(nil); err == nil {
		t.Fatal("expected error planning nil AST")
	}
	if _, err := p.PlanAST(&QueryAST{}); err == nil {
		t.Fatal("expected error planning AST without patterns")
	}
	if wrapProjection(nil, []ProjectionItem{{Variable: "a"}}) != nil {
		t.Fatal("expected nil from wrapProjection(nil, ...)")
	}
	if PlanScanRoot(nil) != nil || SeedOperator(nil) != nil {
		t.Fatal("expected nil scan root and seed operator for nil plan")
	}
	if SeedOperator(&PhysicalPlan{Root: &PhysicalOperator{Type: OpSort}}) != nil {
		t.Fatal("expected nil seed operator when root is non-scan OpSort")
	}
	if got := withPushedSeedFilters(PathPattern{}, nil); len(got.Nodes) != 0 {
		t.Fatal("expected empty pattern returned unchanged")
	}
	if _, ok := querySpecFromPathPattern(PathPattern{}); ok {
		t.Fatal("expected false for empty pattern spec")
	}
	if formatPredicateValue(true) != "true" || formatPredicateValue(42) != "42" || formatPredicateValue([]int{1}) == "" {
		t.Fatal("unexpected formatPredicateValue output")
	}

	offSeed := ComparisonExpr{Property: PropertyRef{Variable: "b", Field: "status"}, Op: OpEq, Value: "open"}
	if got := extractPushableEqualities(LogicalExpr{Op: "OR", Left: offSeed, Right: offSeed}, "a"); got != nil {
		t.Fatalf("expected nil pushable equalities for off-seed OR, got %v", got)
	}
	if got := extractPushableEqualities(NotExpr{Inner: offSeed}, "a"); got != nil {
		t.Fatalf("expected nil pushable equalities for off-seed NOT, got %v", got)
	}
	if exprTouchesSeed(LogicalExpr{Left: offSeed, Right: offSeed}, "a") || exprTouchesSeed(NotExpr{Inner: offSeed}, "a") || exprTouchesSeed(ExistsExpr{}, "a") {
		t.Fatal("expected exprTouchesSeed false for off-seed/exists expressions")
	}

	// pushdown.go boundaries.
	if got := ExtractEqualityPushdown(LogicalExpr{Op: "AND", Left: offSeed, Right: NotExpr{Inner: offSeed}}, "a"); got != nil {
		t.Fatalf("expected nil equality pushdown, got %v", got)
	}
	if got := ExtractEqualityPushdown(unknownExprForTest{}, "a"); got != nil {
		t.Fatalf("expected nil equality pushdown for unknown expr, got %v", got)
	}
	if !NodeMatchesPushdownFilters(map[string]any{"a": 1}, nil) {
		t.Fatal("expected true for empty filters")
	}
	if NodeMatchesPushdownFilters(nil, map[string]any{"a": 1}) || NodeMatchesPushdownFilters(map[string]any{"a": 1}, map[string]any{"": 1}) {
		t.Fatal("expected false for nil node or blank filter key")
	}
	if got := ApplyPushdownFilters(nil, nil, map[string]any{"a": 1}); got != nil {
		t.Fatalf("expected nil for empty candidates, got %v", got)
	}
}

func TestStreamingPortable_EnvelopeAndNilContextBoundaries(t *testing.T) {
	// Streaming & Portable envelope boundaries.
	hdr := HeaderFromQueryResult("MATCH (n) RETURN n", nil)
	if len(hdr.Columns) != 0 {
		t.Fatalf("expected empty columns for nil QueryResult, got %v", hdr.Columns)
	}
	for _, badFrame := range []StreamFrame{
		{Type: FrameTypeHeader, Header: nil},
		{Type: FrameTypeChunk, Chunk: nil},
		{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 0}},
		{Type: FrameTypeTrailer, Trailer: nil},
		{Type: FrameTypeTrailer, Trailer: &TrailerFrame{EndToken: "   "}},
		{Type: FrameType("bogus")},
		{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 1, Records: []map[string]any{{"ch": make(chan int)}}}},
	} {
		if _, err := EncodePortableFrame(badFrame); err == nil {
			t.Fatalf("expected EncodePortableFrame error for %+v", badFrame)
		}
	}
	if err := WritePortableFrame(&bytes.Buffer{}, StreamFrame{Type: FrameType("bogus")}); err == nil {
		t.Fatal("expected WritePortableFrame error for invalid frame")
	}
	if _, err := portableToStreamFrame(portableFrameWire{FrameType: FrameTypeChunk, Sequence: 1, Records: nil}); err != nil {
		t.Fatalf("expected nil records normalized in portableToStreamFrame, got %v", err)
	}
	if _, err := PortableFrameToStream(PortableFrame{"frame_type": "header", "physical_plan": make(chan int)}); err == nil {
		t.Fatal("expected error marshaling bad physical_plan")
	}
	if _, err := PortableFrameToStream(PortableFrame{"frame_type": "header", "operators": make(chan int)}); err == nil {
		t.Fatal("expected error marshaling bad operators")
	}
	if got := recordsFromAny("not-records"); got != nil {
		t.Fatalf("expected nil recordsFromAny for string, got %v", got)
	}

	// StreamFramesToWriter write error + StreamRecordsToWriter default chunk/buffer + Stream/Consume nil ctx.
	errCh := make(chan StreamFrame, 1)
	errCh <- StreamFrame{Type: FrameTypeHeader, Header: &HeaderFrame{QueryHash: "h"}}
	close(errCh)
	if err := StreamFramesToWriter(context.Background(), failingWriterForTest{}, errCh); err == nil {
		t.Fatal("expected write error from StreamFramesToWriter")
	}
	var ndjson bytes.Buffer
	if err := StreamRecordsToWriter(context.Background(), &ndjson, hdr, []map[string]any{{"id": "1"}}, 0, 0); err != nil {
		t.Fatalf("StreamRecordsToWriter failed: %v", err)
	}
	stream := NewStreamProducer().Stream(nil, hdr, []map[string]any{{"id": "1"}}, 0, 0) //nolint:staticcheck // intentional nil-context safety test
	consumed, err := NewStreamConsumer().Consume(nil, stream)                           //nolint:staticcheck // intentional nil-context safety test
	if err != nil || !consumed.Finalized || consumed.TotalRecords != 1 {
		t.Fatalf("Consume with nil ctx failed: res=%+v err=%v", consumed, err)
	}
}

func TestParserAndWhereRef_ErrorBoundaries(t *testing.T) {
	invalidQueries := []string{
		"MATCH (n:goal) RETURN CASE WHEN u.x = 1 THEN 'a' ELSE 'b' END",
		"MATCH (n:goal) RETURN CASE WHEN n.x = 1 AND u.y = 2 THEN 'a' ELSE 'b' END",
		"MATCH (n:goal) RETURN CASE WHEN NOT u.y = 2 THEN 'a' ELSE 'b' END",
		"MATCH (n:) RETURN n",
		"MATCH (n:goal {123: 'a'}) RETURN n",
		"MATCH (n:goal {k: @}) RETURN n",
		"MATCH (a)<-(b) RETURN a",
		"MATCH (a)<-[:dep](b) RETURN a",
		"MATCH (a)<-[:](b) RETURN a",
		"MATCH (a)-[:dep]x(b) RETURN a",
		"MATCH (a)-[:dep*999999999999999999999999]->(b) RETURN a",
		"MATCH (a)-[:dep*1..999999999999999999999999]->(b) RETURN a",
		"MATCH (a) OPTIONAL MATCH bad RETURN a",
		"MATCH (a) WHERE a.x = 1 AND RETURN a",
		"MATCH (a) RETURN a ORDER BY a.",
		"MATCH (a) RETURN CASE a.x = 1 THEN 'a' ELSE 'b' END",
		"MATCH (a) RETURN CASE WHEN a.x = 1 THEN 'a' ELSE 'b'",
	}
	for _, q := range invalidQueries {
		if _, err := ParseZPARQL(q); err == nil {
			t.Fatalf("expected parse error for query %q", q)
		}
	}

	// Valid empty node property map and open-ended depth *1..
	if _, err := ParseZPARQL("MATCH (a:goal {})-[:dep*1..]->(b:goal) RETURN a.id"); err != nil {
		t.Fatalf("expected valid query with empty {} and *1.., got %v", err)
	}

	// Direct helper boundary checks: validProjectionNumber, parser/lexer bounds, validateExprReferences.
	if validProjectionNumber("1.2.3") || validProjectionNumber("1e") || validProjectionNumber("-") {
		t.Fatal("expected invalid projection numbers rejected")
	}
	lex := NewLexer("")
	lex.pos = 99
	if lex.current() != 0 {
		t.Fatalf("expected 0 from out-of-bounds lexer.current(), got %v", lex.current())
	}
	p, err := NewParser("")
	if err != nil {
		t.Fatalf("NewParser failed: %v", err)
	}
	p.pos = 99
	if p.current().Type != TokenEOF || p.peek().Type != TokenEOF {
		t.Fatal("expected TokenEOF for out-of-bounds parser cursor")
	}
	if err := p.validateCaseBound(nil); err != nil {
		t.Fatalf("expected nil from validateCaseBound(nil), got %v", err)
	}
	if _, err := p.parseEdgePattern(); err == nil {
		t.Fatal("expected error from parseEdgePattern at EOF")
	}
	if err := validateExprReferences(NotExpr{Inner: ComparisonExpr{Property: PropertyRef{Variable: "a", Field: "x"}, RightRef: &PropertyRef{Variable: "u", Field: "y"}}}, map[string]bool{"a": true}); err == nil {
		t.Fatal("expected unbound RightRef error inside NotExpr")
	}
}
