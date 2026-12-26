package mutation

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

type unsupportedBoundaryExpr struct{}

func (unsupportedBoundaryExpr) isZQLExpr() {}

func TestZQLExecutor_ObjectResolverErrorAndRollbackLog(t *testing.T) {
	ctx := context.Background()

	exec := NewZQLExecutor(NewTransactionEngine()).WithObjectResolver(func(_ context.Context, _ string) (map[string]any, bool, error) {
		return nil, false, errors.New("resolver storage offline")
	})
	defVal, ok := exec.validator.(*DefaultPreflightValidator)
	if !ok || defVal.statusResolver == nil {
		t.Fatal("expected DefaultPreflightValidator with statusResolver")
	}
	if st, found := defVal.statusResolver(ctx, "GOAL-OFFLINE-1"); found || st != "" {
		t.Fatalf("statusResolver on error = (%q, %v), want (\"\", false)", st, found)
	}

	mut, err := exec.buildMutation(&UpsertExpr{
		Kind: "goal",
		ID:   LiteralExpr{Value: "GOAL-OFFLINE-1"},
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"title": LiteralExpr{Value: "Offline fallback goal"},
		}},
	}, map[string]any{})
	if err != nil {
		t.Fatalf("buildMutation with failing resolver returned unexpected error: %v", err)
	}
	if mut.Action != ActionCreateNode {
		t.Fatalf("expected ActionCreateNode fallback when resolver errors, got %s", mut.Action)
	}

	tx := NewTransaction("tx-committed-rb", IsolationDryRun)
	if err := tx.Begin(); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := tx.Stage(Mutation{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-DRY-1"}); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := tx.PreCheck(ctx, nil); err != nil {
		t.Fatalf("PreCheck: %v", err)
	}
	if err := tx.Commit(ctx, nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	rollbackTxWithLog(ctx, tx)
	if tx.State() != StateCommit {
		t.Fatalf("expected committed transaction to stay StateCommit, got %s", tx.State())
	}
}

func TestZQLExecutor_DuplicateCommitAndStagingErrors(t *testing.T) {
	ctx := context.Background()
	exec := NewZQLExecutor(NewTransactionEngine())

	prog := &ZQLProgram{
		Version: "1.0.0",
		Type:    "Program",
		Statements: []Statement{
			{NodeType: StmtBeginTransaction, IsolationLevel: IsolationStagedSnapshot},
			{NodeType: StmtCommitTransaction},
			{NodeType: StmtCommitTransaction},
		},
	}
	rec, err := exec.Execute(ctx, prog)
	if err == nil || !strings.Contains(err.Error(), "duplicate COMMIT") {
		t.Fatalf("expected duplicate COMMIT error, got err=%v rec=%+v", err, rec)
	}
	if rec == nil || rec.Committed {
		t.Fatalf("expected uncommitted receipt on duplicate COMMIT, got %+v", rec)
	}

	initialTx := NewTransaction("tx-unstarted", IsolationAllOrNothing)
	if mut, err := exec.stageOptionalUpsert(nil, initialTx, map[string]any{}); err != nil || mut != nil {
		t.Fatalf("stageOptionalUpsert(nil) = (%v, %v), want (nil, nil)", mut, err)
	}

	validUpsert := &UpsertExpr{
		Kind: "goal",
		ID:   LiteralExpr{Value: "GOAL-STAGE-ERR"},
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"title": LiteralExpr{Value: "Stage failure test"},
		}},
	}
	if _, err := exec.stageOptionalUpsert(validUpsert, initialTx, map[string]any{}); !errors.Is(err, ErrInvalidStateTransition) {
		t.Fatalf("stageOptionalUpsert on StateInitial = %v, want ErrInvalidStateTransition", err)
	}

	badUpsertProg := &ZQLProgram{
		Version: "1.0.0",
		Type:    "Program",
		Statements: []Statement{
			{
				NodeType: StmtUpsert,
				Upsert: &UpsertExpr{
					Kind: "goal",
					ID:   VariableRefExpr{VariableName: "unbound_id"},
					Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
						"title": LiteralExpr{Value: "Unbound ID"},
					}},
				},
			},
		},
	}
	if _, err := exec.Execute(ctx, badUpsertProg); err == nil || !strings.Contains(err.Error(), ErrCodeZQLUnboundVariable) {
		t.Fatalf("expected unbound variable error on StmtUpsert, got %v", err)
	}
}

func TestZQLExecutor_LetUpsertAndBuildMutationErrors(t *testing.T) {
	ctx := context.Background()
	exec := NewZQLExecutor(NewTransactionEngine())

	badLetUpsertProg := &ZQLProgram{
		Version: "1.0.0",
		Type:    "Program",
		Statements: []Statement{
			{
				NodeType:     StmtLet,
				VariableName: "bound",
				Expression:   LiteralExpr{Value: "ok"},
				Upsert: &UpsertExpr{
					Kind: "goal",
					Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
						"id":    VariableRefExpr{VariableName: "missing_payload_id"},
						"title": LiteralExpr{Value: "Bad payload ID"},
					}},
				},
			},
		},
	}
	if _, err := exec.Execute(ctx, badLetUpsertProg); err == nil || !strings.Contains(err.Error(), ErrCodeZQLUnboundVariable) {
		t.Fatalf("expected unbound variable error on StmtLet upsert payload id, got %v", err)
	}

	if _, err := exec.buildMutation(&UpsertExpr{
		Kind: "goal",
		ID:   LiteralExpr{Value: "GOAL-BAD-FIELD"},
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"title": VariableRefExpr{VariableName: "missing_field_var"},
		}},
	}, map[string]any{}); err == nil || !strings.Contains(err.Error(), ErrCodeZQLUnboundVariable) {
		t.Fatalf("expected unbound variable error on buildMutation field, got %v", err)
	}
}

func TestZQLExecutor_ResolveExpressionsAndKindPrefixFallbacks(t *testing.T) {
	exec := NewZQLExecutor(NewTransactionEngine())
	bindings := map[string]any{"known_id": "GOAL-RES-1"}

	objVal, err := exec.resolveExpression(ObjectLiteralExpr{
		Fields: map[string]ZQLExpression{
			"title": LiteralExpr{Value: "Resolved Title"},
			"ref":   VariableRefExpr{VariableName: "known_id"},
		},
	}, bindings)
	if err != nil {
		t.Fatalf("resolveExpression(ObjectLiteralExpr) unexpected error: %v", err)
	}
	objMap, ok := objVal.(map[string]any)
	if !ok || objMap["title"] != "Resolved Title" || objMap["ref"] != "GOAL-RES-1" {
		t.Fatalf("unexpected ObjectLiteralExpr result: %#v", objVal)
	}

	upVal, err := exec.resolveExpression(UpsertExpr{
		Kind: "goal",
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"id":    VariableRefExpr{VariableName: "known_id"},
			"title": LiteralExpr{Value: "Payload ID Goal"},
		}},
	}, bindings)
	if err != nil {
		t.Fatalf("resolveExpression(UpsertExpr payload id) unexpected error: %v", err)
	}
	upMap, ok := upVal.(map[string]any)
	if !ok || upMap["id"] != "GOAL-RES-1" || upMap["kind"] != "goal" {
		t.Fatalf("unexpected UpsertExpr result: %#v", upVal)
	}

	if _, err := exec.resolveExpression(UpsertExpr{
		Kind: "goal",
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"id": VariableRefExpr{VariableName: "nope"},
		}},
	}, bindings); err == nil {
		t.Fatal("expected error for unresolved UpsertExpr payload id")
	}

	if _, err := exec.resolveExpression(UpsertExpr{
		Kind: "goal",
		ID:   LiteralExpr{Value: "GOAL-OK"},
		Payload: ObjectLiteralExpr{Fields: map[string]ZQLExpression{
			"title": VariableRefExpr{VariableName: "nope"},
		}},
	}, bindings); err == nil {
		t.Fatal("expected error for unresolved UpsertExpr payload field")
	}

	if _, err := exec.resolveExpression(unsupportedBoundaryExpr{}, bindings); err == nil || !strings.Contains(err.Error(), "unsupported expression type") {
		t.Fatalf("expected unsupported expression type error, got %v", err)
	}

	if got := resolveKindIDPrefix(""); got != "OBJ" {
		t.Fatalf("resolveKindIDPrefix(\"\") = %q, want OBJ", got)
	}
	if got := resolveKindIDPrefix("customwidget"); got != "CUS" {
		t.Fatalf("resolveKindIDPrefix(customwidget) = %q, want CUS", got)
	}
	if got := resolveKindIDPrefix("ab"); got != "AB" {
		t.Fatalf("resolveKindIDPrefix(ab) = %q, want AB", got)
	}

	badMut := &Mutation{
		Action:     ActionCreateNode,
		TargetKind: "goal",
		Fields:     map[string]any{"bad": func() {}},
	}
	if idKey := BuildIDKey("task-boundary", badMut); !strings.HasPrefix(idKey, "ik::task-boundary::") {
		t.Fatalf("BuildIDKey returned unexpected prefix: %q", idKey)
	}
	if hashHint := badMut.ResultHashHint(); len(hashHint) != 64 {
		t.Fatalf("ResultHashHint length = %d, want 64 hex chars", len(hashHint))
	}
}

func TestZQLParser_BoundaryAndSyntaxErrors(t *testing.T) {
	emptyLexer := NewZQLLexer("")
	if ch := emptyLexer.current(); ch != 0 {
		t.Fatalf("empty lexer current() = %d, want 0", ch)
	}
	asTok, err := NewZQLLexer("AS").NextToken()
	if err != nil || asTok.Type != ZQLTokenAs {
		t.Fatalf("NextToken(\"AS\") = (%+v, %v), want ZQLTokenAs", asTok, err)
	}

	emptyParser := &ZQLParser{}
	if tok := emptyParser.current(); tok.Type != ZQLTokenEOF {
		t.Fatalf("empty parser current() = %+v, want ZQLTokenEOF", tok)
	}

	notListParser, err := NewZQLParser("123")
	if err != nil {
		t.Fatalf("NewZQLParser(123): %v", err)
	}
	if _, err := notListParser.parseListLiteral(); err == nil || !strings.Contains(err.Error(), ErrCodeZQLSyntaxError) {
		t.Fatalf("parseListLiteral on non-list = %v, want syntax error", err)
	}

	validEmptyProg, err := ParseZQL(`LET $emptyObj = {}; LET $emptyList = [];`)
	if err != nil {
		t.Fatalf("ParseZQL empty object/list unexpected error: %v", err)
	}
	if len(validEmptyProg.Statements) != 2 {
		t.Fatalf("expected 2 statements for empty literals, got %d", len(validEmptyProg.Statements))
	}

	invalidCases := []struct {
		name string
		src  string
	}{
		{name: "trailing_backslash_unclosed_string", src: `LET $s = "unterminated\`},
		{name: "missing_level_after_isolation", src: `BEGIN TRANSACTION ISOLATION SERIALIZABLE;`},
		{name: "missing_semicolon_after_commit", src: `COMMIT TRANSACTION`},
		{name: "missing_equal_in_let", src: `LET $x "no_eq";`},
		{name: "malformed_upsert_in_let", src: `LET $x = UPSERT goal { 123: "bad" };`},
		{name: "missing_semicolon_after_let", src: `LET $x = "hello"`},
		{name: "missing_delete_id_expr", src: `DELETE goal ;`},
		{name: "upsert_missing_object_brace", src: `UPSERT goal "not_an_object";`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseZQL(tc.src); err == nil {
				t.Fatalf("ParseZQL(%q) expected error, got nil", tc.src)
			}
		})
	}
}

func TestPreflightValidator_LifecycleAndSpecFallbacks(t *testing.T) {
	ctx := context.Background()

	v := NewDefaultPreflightValidator().WithLifecycleLoader(nil).WithSpecLoader(nil)
	mut := &Mutation{
		Action:     ActionCreateNode,
		TargetKind: "unknown_custom_kind",
		TargetID:   "UNK-COV-001",
		Fields: map[string]any{
			"id":          "UNK-COV-001",
			"kind":        "unknown_custom_kind",
			"status":      "draft",
			"custom_note": "unrestricted field value",
		},
	}
	rec, err := v.Validate(ctx, mut)
	if err != nil {
		t.Fatalf("Validate unexpected error: %v", err)
	}
	if !rec.Valid {
		t.Fatalf("expected valid receipt with id/kind/draft/unrestricted fields, got violations: %+v", rec.Violations)
	}

	emptyKindRec, err := v.Validate(ctx, &Mutation{
		Action:     ActionCreateNode,
		TargetKind: "",
		Fields:     map[string]any{"title": "Missing target kind"},
	})
	if err != nil {
		t.Fatalf("Validate(empty target_kind) unexpected error: %v", err)
	}
	if emptyKindRec.Valid {
		t.Fatal("expected invalid receipt for empty target_kind")
	}

	sameStatusVal := NewDefaultPreflightValidator().WithStatusResolver(func(_ context.Context, _ string) (string, bool) {
		return "originated", true
	})
	sameRec, err := sameStatusVal.Validate(ctx, &Mutation{
		Action:     ActionUpdateNode,
		TargetKind: "goal",
		TargetID:   "GOAL-SAME-1",
		Fields:     map[string]any{"status": "originated"},
	})
	if err != nil {
		t.Fatalf("Validate(same status) unexpected error: %v", err)
	}
	if !sameRec.Valid {
		t.Fatalf("expected valid receipt for same-status update, got violations: %+v", sameRec.Violations)
	}

	specLoader := objects.NewSpecLoader(t.TempDir())
	specVal := NewDefaultPreflightValidator().WithSpecLoader(specLoader)
	if loaded := specVal.loadSpecForKind("definitely_missing_spec_kind"); loaded != nil {
		t.Fatalf("expected nil spec for missing kind, got %+v", loaded)
	}
}

func TestPreflightValidator_PatternRangeAndRefBoundaries(t *testing.T) {
	ctx := context.Background()
	pattern := regexp.MustCompile(`^[A-Z]+-\d+$`)
	patternRestr := &objects.FieldValueRestriction{
		Pattern:       `^[A-Z]+-\d+$`,
		PatternRegexp: pattern,
	}

	rec := &PreflightDiagnosticReceipt{}
	validateRestrictedPattern("code", "invalid", &objects.FieldValueRestriction{}, rec)
	validateRestrictedPattern("codes", []any{"AB-1", "CD-2"}, patternRestr, rec)
	if len(rec.Violations) != 0 {
		t.Fatalf("expected 0 violations for nil regexp and valid []any, got %+v", rec.Violations)
	}
	validateRestrictedPattern("codes", []any{"AB-1", "bad-val"}, patternRestr, rec)
	if len(rec.Violations) != 1 || rec.Violations[0].FailingConstraint != "pattern_mismatch" {
		t.Fatalf("expected 1 pattern_mismatch violation for []any, got %+v", rec.Violations)
	}

	recStr := &PreflightDiagnosticReceipt{}
	validateRestrictedPattern("codes", []string{"XY-9"}, patternRestr, recStr)
	validateRestrictedPattern("codes", []string{"XY-9", "nope"}, patternRestr, recStr)
	if len(recStr.Violations) != 1 || recStr.Violations[0].Actual != "nope" {
		t.Fatalf("expected 1 pattern_mismatch violation for []string, got %+v", recStr.Violations)
	}

	rangeRestr := &objects.FieldValueRestriction{HasMin: true, Min: 10, HasMax: true, Max: 100}
	recRange := &PreflightDiagnosticReceipt{}
	validateRestrictedRange("score", 50, &objects.FieldValueRestriction{}, recRange)
	validateRestrictedRange("score", "not-a-number", rangeRestr, recRange)
	validateRestrictedRange("score", 50, rangeRestr, recRange)
	validateRestrictedRange("score", 5, rangeRestr, recRange)
	validateRestrictedRange("score", 150, rangeRestr, recRange)
	if len(recRange.Violations) != 2 || recRange.Violations[0].FailingConstraint != "range_violation" || recRange.Violations[1].FailingConstraint != "range_violation" {
		t.Fatalf("expected 2 range_violation entries, got %+v", recRange.Violations)
	}

	v := NewDefaultPreflightValidator()
	refRec, err := v.Validate(ctx, &Mutation{
		Action:     ActionUpdateNode,
		TargetKind: "backlog_item",
		TargetID:   "BLI-COV-001",
		Fields: map[string]any{
			"goal_refs":    nil,
			"optional_ref": nil,
			"bad_ref":      12345,
		},
	})
	if err != nil || refRec.Valid {
		t.Fatalf("expected invalid receipt for bad refs, err=%v rec=%+v", err, refRec)
	}
	var sawArrayNil, sawScalarType bool
	for _, viol := range refRec.Violations {
		if viol.FieldPath == "fields.goal_refs" && viol.FailingConstraint == "type_mismatch" {
			sawArrayNil = true
		}
		if viol.FieldPath == "fields.bad_ref" && viol.FailingConstraint == "reference_type_mismatch" {
			sawScalarType = true
		}
		if viol.FieldPath == "fields.optional_ref" {
			t.Fatalf("expected nil scalar ref to be allowed, got violation %+v", viol)
		}
	}
	if !sawArrayNil || !sawScalarType {
		t.Fatalf("expected array nil and scalar type violations, got %+v", refRec.Violations)
	}

	var nilValidator *DefaultPreflightValidator
	if _, err := nilValidator.ValidateBatch(ctx, []Mutation{{Action: ActionCreateNode, TargetKind: "goal"}}); err == nil {
		t.Fatal("expected error from nil validator ValidateBatch")
	}
}

func TestTransaction_PreCheckAndRollbackUnwindErrors(t *testing.T) {
	ctx := context.Background()

	txInitial := NewTransaction("tx-precheck-err", IsolationAllOrNothing)
	if err := txInitial.PreCheck(ctx, nil); !errors.Is(err, ErrInvalidStateTransition) {
		t.Fatalf("PreCheck on StateInitial = %v, want ErrInvalidStateTransition", err)
	}

	tx := NewTransaction("tx-unwind-errs", IsolationAllOrNothing)
	if err := tx.Begin(); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	tx.RegisterRollback(func(context.Context) error {
		return errors.New("pre-registered rollback failure")
	})
	if err := tx.Stage(Mutation{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-U-1"}); err != nil {
		t.Fatalf("Stage 0: %v", err)
	}
	if err := tx.Stage(Mutation{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-U-2"}); err != nil {
		t.Fatalf("Stage 1: %v", err)
	}
	if err := tx.PreCheck(ctx, nil); err != nil {
		t.Fatalf("PreCheck: %v", err)
	}

	var nilCtx context.Context
	err := tx.Commit(nilCtx, func(_ context.Context, idx int, _ *Mutation) (func(context.Context) error, error) {
		if idx == 0 {
			return func(context.Context) error {
				return errors.New("applied undo failure")
			}, nil
		}
		return nil, errors.New("applier boom on item 1")
	})
	if !errors.Is(err, ErrRollbackTriggered) || !strings.Contains(err.Error(), "rollback errors") {
		t.Fatalf("expected ErrRollbackTriggered with rollback errors, got %v", err)
	}
	if tx.State() != StateRollback {
		t.Fatalf("expected StateRollback after unwind, got %s", tx.State())
	}
}

func TestTransactionEngine_ZeroSeedPreCheckAndUpdateRollback(t *testing.T) {
	ctx := context.Background()

	if got := deepCopyMap(nil); got != nil {
		t.Fatalf("deepCopyMap(nil) = %v, want nil", got)
	}

	zeroEngine := &TransactionEngine{}
	zeroEngine.Seed("GOAL-ZERO-1", map[string]any{"title": "Seeded on nil store"})
	got, ok := zeroEngine.Get(ctx, "GOAL-ZERO-1")
	if !ok || got["title"] != "Seeded on nil store" {
		t.Fatalf("Get after Seed on zero engine = (%v, %v), want seeded map", got, ok)
	}

	var nilCtx context.Context
	unstartedTx := NewTransaction("tx-unstarted-exec", IsolationAllOrNothing)
	if err := zeroEngine.ExecuteTransactionWithValidator(nilCtx, unstartedTx, nil); !errors.Is(err, ErrInvalidStateTransition) {
		t.Fatalf("ExecuteTransactionWithValidator(unstarted tx) = %v, want ErrInvalidStateTransition", err)
	}

	valErrTx := NewTransaction("tx-val-err", IsolationAllOrNothing)
	if err := valErrTx.Begin(); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	valErrTx.RegisterRollback(func(context.Context) error {
		return errors.New("rollback hook error during precheck failure")
	})
	if err := valErrTx.Stage(Mutation{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-VAL-1"}); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	var nilVal *DefaultPreflightValidator
	if err := zeroEngine.ExecuteTransactionWithValidator(ctx, valErrTx, nilVal); err == nil || !strings.Contains(err.Error(), "nil DefaultPreflightValidator") {
		t.Fatalf("expected nil validator error from runTransactionPreCheck, got %v", err)
	}

	engine := NewTransactionEngine()
	engine.Seed("GOAL-UPD-RB-1", map[string]any{
		"id":    "GOAL-UPD-RB-1",
		"kind":  "goal",
		"title": "Original Title",
	})
	tx := NewTransaction("tx-edge-update-rb", IsolationAllOrNothing)
	if err := tx.Begin(); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	for _, m := range []Mutation{
		{Action: ActionAddEdge, TargetKind: "goal", TargetID: "GOAL-UPD-RB-1"},
		{Action: ActionUpdateNode, TargetKind: "goal", TargetID: "GOAL-UPD-RB-1", Fields: map[string]any{"title": "Mutated Title"}},
		{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-FAIL-RB-2", Fields: map[string]any{"fail_trigger": true}},
	} {
		if err := tx.Stage(m); err != nil {
			t.Fatalf("Stage %s: %v", m.Action, err)
		}
	}
	if err := engine.ExecuteTransaction(ctx, tx); !errors.Is(err, ErrRollbackTriggered) {
		t.Fatalf("ExecuteTransaction expected ErrRollbackTriggered, got %v", err)
	}
	restored, ok := engine.Get(ctx, "GOAL-UPD-RB-1")
	if !ok || restored["title"] != "Original Title" {
		t.Fatalf("expected GOAL-UPD-RB-1 restored to Original Title, got (%v, %v)", restored, ok)
	}
}
