package mutation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/traversal"
	"github.com/zqk-os/zqk/pkg/validation"
)

// ZQLExecutionReceipt aggregates transaction disposition and individual mutation outcomes.
type ZQLExecutionReceipt struct {
	TransactionID  string              `json:"transaction_id"`
	IsolationLevel IsolationMode       `json:"isolation_level"`
	Committed      bool                `json:"committed"`
	Receipts       []DiagnosticReceipt `json:"receipts"`
	Bindings       map[string]any      `json:"bindings"`
	Error          string              `json:"error,omitempty"`
	// StagedDrafts lists objects persisted on the draft plane instead of CAS.
	StagedDrafts []StagedDraft `json:"staged_drafts,omitempty"`
}

// StagedDraft is an object a committed transaction left on the draft plane, with the
// command that moves it across the CAS membrane.
type StagedDraft struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Status         string `json:"status,omitempty"`
	PromoteCommand string `json:"promote_command"`
}

// UnknownFieldError rejects a create whose fields are not defined on the kind's resolved spec.
type UnknownFieldError struct {
	Kind   string
	Fields []string
}

func (e *UnknownFieldError) Error() string {
	msgs := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		msgs = append(msgs, fmt.Sprintf("field %q is not defined on resolved spec for kind %s", f, e.Kind))
	}
	return "unknown_field: " + strings.Join(msgs, "; ")
}

// ExistingObjectResolver resolves existing object data from underlying storage or cache.
type ExistingObjectResolver func(ctx context.Context, id string) (map[string]any, bool, error)

// CreateGate validates a staged create_node payload during preflight. A non-nil error
// rejects the whole transaction before anything is written, in commit and dry-run modes.
type CreateGate func(ctx context.Context, kind string, fields map[string]any) error

// DryRunGate validates a staged mutation during dry-run preflight (e.g., commit-time
// storage schema, lifecycle preconditions, and reference checks) before dry_run_validated
// is reported.
type DryRunGate func(ctx context.Context, mut *Mutation) error

// MatchTarget identifies a single object matched by a MATCH ... WHERE ... clause.
type MatchTarget struct {
	ID   string
	Kind string
}

// MatchResolver evaluates a ZPARQL MATCH ... [WHERE ...] clause and returns matched targets.
type MatchResolver func(ctx context.Context, matchWhere, targetVar string) ([]MatchTarget, error)

// PromoteHop describes one planned lifecycle hop from From to To.
type PromoteHop struct {
	From        string
	To          string
	ClearFields []string
}

// PromotePlanner plans multi-hop lifecycle transitions and checks per-hop preconditions.
type PromotePlanner func(ctx context.Context, kind, id, currentStatus, targetStatus string, currentObj map[string]any) ([]PromoteHop, error)

// ZQLExecutor compiles and executes a parsed ZQLProgram against a TransactionEngine or store.
type ZQLExecutor struct {
	engine         *TransactionEngine
	validator      PreflightValidator
	objectResolver ExistingObjectResolver
	createGate     CreateGate
	dryRunGate     DryRunGate
	matchResolver  MatchResolver
	promotePlanner PromotePlanner
}

// NewZQLExecutor creates a new ZQL executor.
func NewZQLExecutor(engine *TransactionEngine) *ZQLExecutor {
	if engine == nil {
		engine = NewTransactionEngine()
	}
	v := NewDefaultPreflightValidator()
	v.WithStatusResolver(func(ctx context.Context, id string) (string, bool) {
		if existing, ok := engine.Get(ctx, id); ok {
			if s, has := existing["status"].(string); has {
				return s, true
			}
		}
		return "", false
	})
	return &ZQLExecutor{
		engine:    engine,
		validator: v,
	}
}

// WithObjectResolver attaches an external storage reader for preflight status and existence checks.
func (e *ZQLExecutor) WithObjectResolver(resolver ExistingObjectResolver) *ZQLExecutor {
	if e == nil {
		return nil
	}
	e.objectResolver = resolver
	if defVal, ok := e.validator.(*DefaultPreflightValidator); ok {
		defVal.WithStatusResolver(func(ctx context.Context, id string) (string, bool) {
			if existing, ok := e.engine.Get(ctx, id); ok {
				if s, has := existing["status"].(string); has {
					return s, true
				}
			}
			if resolver != nil {
				obj, ok, err := resolver(ctx, id)
				if err != nil {
					logging.LogSwallowedError(err)
				} else if ok && obj != nil {
					if s, has := obj["status"].(string); has {
						return s, true
					}
				}
			}
			return "", false
		})
	}
	return e
}

// WithCreateGate attaches a create_node payload gate evaluated during preflight.
func (e *ZQLExecutor) WithCreateGate(gate CreateGate) *ZQLExecutor {
	if e == nil {
		return nil
	}
	e.createGate = gate
	return e
}

// WithDryRunGate attaches a mutation gate evaluated during dry-run preflight.
func (e *ZQLExecutor) WithDryRunGate(gate DryRunGate) *ZQLExecutor {
	if e == nil {
		return nil
	}
	e.dryRunGate = gate
	return e
}

// WithMatchResolver attaches a custom ZPARQL MATCH resolver (e.g. backed by persisted storage).
func (e *ZQLExecutor) WithMatchResolver(resolver MatchResolver) *ZQLExecutor {
	if e == nil {
		return nil
	}
	e.matchResolver = resolver
	return e
}

// WithPromotePlanner attaches a custom lifecycle hop planner (e.g. backed by object promote).
func (e *ZQLExecutor) WithPromotePlanner(planner PromotePlanner) *ZQLExecutor {
	if e == nil {
		return nil
	}
	e.promotePlanner = planner
	return e
}

func (e *ZQLExecutor) preflightValidator(mode IsolationMode) PreflightValidator {
	var dryGate DryRunGate
	if NormalizeIsolationMode(mode) == IsolationDryRun {
		dryGate = e.dryRunGate
	}
	if e.validator == nil || (e.createGate == nil && dryGate == nil) {
		return e.validator
	}
	return gatedPreflightValidator{inner: e.validator, createGate: e.createGate, dryRunGate: dryGate}
}

type gatedPreflightValidator struct {
	inner      PreflightValidator
	createGate CreateGate
	dryRunGate DryRunGate
}

func (v gatedPreflightValidator) Validate(ctx context.Context, mut *Mutation) (*PreflightDiagnosticReceipt, error) {
	rec, err := v.inner.Validate(ctx, mut)
	if err != nil || rec == nil || !rec.Valid || mut == nil {
		return rec, err
	}
	if v.createGate != nil && mut.Action == ActionCreateNode {
		if gateErr := v.createGate(ctx, mut.TargetKind, mut.Fields); gateErr != nil {
			return nil, fmt.Errorf("%s %s: %w", mut.TargetKind, mut.TargetID, gateErr)
		}
	}
	if v.dryRunGate != nil {
		if gateErr := v.dryRunGate(ctx, mut); gateErr != nil {
			return nil, fmt.Errorf("%s %s: %w", mut.TargetKind, mut.TargetID, gateErr)
		}
	}
	return rec, nil
}

func (v gatedPreflightValidator) ValidateBatch(ctx context.Context, muts []Mutation) (*PreflightBatchReceipt, error) {
	return v.inner.ValidateBatch(ctx, muts)
}

// Engine returns the underlying transaction engine.
func (e *ZQLExecutor) Engine() *TransactionEngine {
	if e == nil {
		return nil
	}
	return e.engine
}

// Execute evaluates a ZQLProgram atomically.
func (e *ZQLExecutor) Execute(ctx context.Context, program *ZQLProgram) (*ZQLExecutionReceipt, error) {
	if e == nil {
		return nil, fmt.Errorf("nil ZQLExecutor")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if program == nil {
		return nil, fmt.Errorf("nil ZQLProgram")
	}

	txID := fmt.Sprintf("tx-%d-%s", time.Now().UnixNano(), randomHex(4))
	isolationMode := resolveProgramIsolation(program)
	tx := NewTransaction(txID, isolationMode)
	bindings := make(map[string]any)

	receipt := &ZQLExecutionReceipt{
		TransactionID:  txID,
		IsolationLevel: isolationMode,
		Bindings:       bindings,
	}

	if err := tx.Begin(); err != nil {
		receipt.Error = err.Error()
		return receipt, err
	}

	rolledBack, err := e.executeStatements(ctx, tx, program, bindings, receipt)
	if err != nil {
		return failExecution(ctx, tx, receipt, err)
	}
	if rolledBack {
		return receipt, nil
	}
	if len(tx.StagedMutations()) == 0 {
		receipt.Receipts = tx.Receipts()
		receipt.Committed = true
		return receipt, nil
	}

	// Execute transaction through TransactionEngine with preflight validator
	if err := e.engine.ExecuteTransactionWithValidator(ctx, tx, e.preflightValidator(isolationMode)); err != nil {
		receipt.Error = err.Error()
		receipt.Receipts = tx.Receipts()
		receipt.Committed = false
		return receipt, err
	}

	receipt.Receipts = tx.Receipts()
	receipt.Committed = (tx.State() == StateCommit)
	return receipt, nil
}

func resolveProgramIsolation(program *ZQLProgram) IsolationMode {
	for _, s := range program.Statements {
		if s.NodeType == StmtBeginTransaction && s.IsolationLevel != "" {
			return s.IsolationLevel
		}
	}
	return IsolationStagedSnapshot
}

func rollbackTxWithLog(ctx context.Context, tx *Transaction) {
	if err := tx.Rollback(ctx); err != nil {
		logging.LogSwallowedError(err)
	}
}

func failExecution(ctx context.Context, tx *Transaction, receipt *ZQLExecutionReceipt, err error) (*ZQLExecutionReceipt, error) {
	rollbackTxWithLog(ctx, tx)
	receipt.Error = err.Error()
	receipt.Receipts = tx.Receipts()
	receipt.Committed = false
	return receipt, err
}

func (e *ZQLExecutor) executeStatements(
	ctx context.Context,
	tx *Transaction,
	program *ZQLProgram,
	bindings map[string]any,
	receipt *ZQLExecutionReceipt,
) (bool, error) {
	// Track explicit transaction boundaries so truncated/uncommitted BEGIN blocks
	// and nested BEGIN statements fail closed (#1971).
	hasBegin := false
	hasCommit := false

	for _, stmt := range program.Statements {
		if err := ctx.Err(); err != nil {
			return false, err
		}

		switch stmt.NodeType {
		case StmtBeginTransaction:
			if hasBegin {
				return false, fmt.Errorf("nested BEGIN transaction is not allowed")
			}
			hasBegin = true

		case StmtCommitTransaction:
			if hasCommit {
				return false, fmt.Errorf("duplicate COMMIT statement in transaction")
			}
			hasCommit = true

		case StmtRollbackTransaction:
			rollbackTxWithLog(ctx, tx)
			receipt.Receipts = tx.Receipts()
			receipt.Committed = false
			return true, nil

		case StmtLet:
			if err := e.execLetStatement(stmt, tx, bindings); err != nil {
				return false, err
			}

		case StmtUpsert:
			if err := e.execUpsertStatement(stmt, tx, bindings); err != nil {
				return false, err
			}

		case StmtDelete:
			if err := e.execDeleteStatement(stmt, tx, bindings); err != nil {
				return false, err
			}

		case StmtAppend:
			if err := e.execRefPatchStatement(ctx, stmt, tx, bindings, true); err != nil {
				return false, err
			}

		case StmtRemove:
			if err := e.execRefPatchStatement(ctx, stmt, tx, bindings, false); err != nil {
				return false, err
			}

		case StmtMatchSet:
			if err := e.execMatchSetStatement(ctx, stmt, tx, bindings); err != nil {
				return false, err
			}

		case StmtPromote:
			if err := e.execPromoteStatement(ctx, stmt, tx, bindings); err != nil {
				return false, err
			}
		}
	}

	if hasBegin && !hasCommit {
		return false, fmt.Errorf("unterminated transaction: BEGIN without matching COMMIT")
	}
	return false, nil
}

func (e *ZQLExecutor) stageOptionalUpsert(u *UpsertExpr, tx *Transaction, bindings map[string]any) (*Mutation, error) {
	if u == nil {
		return nil, nil
	}
	mut, err := e.buildMutation(u, bindings)
	if err != nil {
		return nil, err
	}
	if err := tx.Stage(mut); err != nil {
		return nil, err
	}
	return &mut, nil
}

func (e *ZQLExecutor) execLetStatement(stmt Statement, tx *Transaction, bindings map[string]any) error {
	val, err := e.resolveExpression(stmt.Expression, bindings)
	if err != nil {
		return err
	}
	bindings[stmt.VariableName] = val

	mut, err := e.stageOptionalUpsert(stmt.Upsert, tx, bindings)
	if err != nil {
		return err
	}
	if mut != nil {
		if objMap, ok := val.(map[string]any); ok {
			objMap["id"] = mut.TargetID
			objMap["kind"] = mut.TargetKind
			bindings[stmt.VariableName] = objMap
		}
	}
	return nil
}

func (e *ZQLExecutor) execUpsertStatement(stmt Statement, tx *Transaction, bindings map[string]any) error {
	if mut, err := e.stageOptionalUpsert(stmt.Upsert, tx, bindings); err != nil {
		return err
	} else if mut != nil && stmt.Upsert.BindAs != "" {
		bindings[stmt.Upsert.BindAs] = map[string]any{
			"id":   mut.TargetID,
			"kind": mut.TargetKind,
		}
	}
	return nil
}

func (e *ZQLExecutor) execDeleteStatement(stmt Statement, tx *Transaction, bindings map[string]any) error {
	idVal, err := e.resolveExpression(stmt.DeleteID, bindings)
	if err != nil {
		return err
	}
	targetKind := normalizeMutationKind(stmt.DeleteKind)
	mut := Mutation{
		Action:      ActionRemoveEdge,
		TargetKind:  targetKind,
		TargetID:    fmt.Sprintf("%v", idVal),
		SafetyClass: SafetyDestructive,
	}
	return tx.Stage(mut)
}

func (e *ZQLExecutor) resolveExistingObject(ctx context.Context, tx *Transaction, id string) (map[string]any, bool) {
	var base map[string]any
	var found bool
	if obj, ok := e.engine.Get(ctx, id); ok {
		base = obj
		found = true
	} else if e.objectResolver != nil {
		if obj, ok, err := e.objectResolver(ctx, id); err == nil && ok && obj != nil {
			base = deepCopyMap(obj)
			e.engine.Seed(id, base)
			found = true
		}
	}
	if tx != nil {
		for _, staged := range tx.StagedMutations() {
			if staged.TargetID != id {
				continue
			}
			switch staged.Action {
			case ActionCreateNode:
				base = deepCopyMap(staged.Fields)
				if base == nil {
					base = map[string]any{}
				}
				base["id"] = id
				base["kind"] = staged.TargetKind
				found = true
			case ActionUpdateNode:
				if !found || base == nil {
					base = map[string]any{"id": id, "kind": staged.TargetKind}
					found = true
				}
				for k, v := range staged.Fields {
					base[k] = v
				}
				for _, cf := range staged.ClearFields {
					delete(base, cf)
				}
				for k, v := range staged.AppendFields {
					base[k] = MergeAppendRefs(base[k], v)
				}
				for k, v := range staged.RemoveFields {
					base[k] = MergeRemoveRefs(base[k], v)
				}
			case ActionRemoveEdge:
				found = false
				base = nil
			}
		}
	}
	return base, found
}

func (e *ZQLExecutor) execRefPatchStatement(ctx context.Context, stmt Statement, tx *Transaction, bindings map[string]any, isAppend bool) error {
	opName := "REMOVE"
	if isAppend {
		opName = "APPEND"
	}
	if stmt.RefPatch == nil {
		return fmt.Errorf("nil %s statement payload", opName)
	}
	var targetID string
	if stmt.RefPatch.ID != nil {
		idVal, err := e.resolveExpression(stmt.RefPatch.ID, bindings)
		if err != nil {
			return err
		}
		if idVal != nil {
			targetID = strings.TrimSpace(fmt.Sprintf("%v", idVal))
		}
	} else if idExpr, ok := stmt.RefPatch.Payload.Fields["id"]; ok {
		idVal, err := e.resolveExpression(idExpr, bindings)
		if err != nil {
			return err
		}
		if idVal != nil {
			targetID = strings.TrimSpace(fmt.Sprintf("%v", idVal))
		}
	}
	if targetID == "" {
		return fmt.Errorf("target_id is required for %s", opName)
	}

	existing, exists := e.resolveExistingObject(ctx, tx, targetID)
	if !exists {
		return fmt.Errorf("node %s not found for %s", targetID, opName)
	}

	kind := stmt.RefPatch.Kind
	if kind == "" {
		kind = objects.GetString(existing, objects.FieldKeyKind)
	}
	kind = normalizeMutationKind(kind)

	patchFields := make(map[string]any, len(stmt.RefPatch.Payload.Fields))
	for k, fExpr := range stmt.RefPatch.Payload.Fields {
		if k == "id" || k == "kind" {
			continue
		}
		val, err := e.resolveExpression(fExpr, bindings)
		if err != nil {
			return err
		}
		if s, ok := val.(string); ok {
			val = []any{s}
		}
		patchFields[k] = val
	}
	if len(patchFields) == 0 {
		return fmt.Errorf("no reference fields provided for %s on %s", opName, targetID)
	}

	mut := Mutation{
		Action:      ActionUpdateNode,
		TargetKind:  kind,
		TargetID:    targetID,
		SafetyClass: SafetyWrite,
	}
	if isAppend {
		mut.AppendFields = patchFields
	} else {
		mut.RemoveFields = patchFields
	}
	return tx.Stage(mut)
}

func (e *ZQLExecutor) execMatchSetStatement(ctx context.Context, stmt Statement, tx *Transaction, bindings map[string]any) error {
	if stmt.MatchSet == nil {
		return fmt.Errorf("nil MATCH ... SET statement")
	}
	setFields := make(map[string]any, len(stmt.MatchSet.Payload.Fields))
	for k, fExpr := range stmt.MatchSet.Payload.Fields {
		if k == "id" || k == "kind" {
			continue
		}
		val, err := e.resolveExpression(fExpr, bindings)
		if err != nil {
			return err
		}
		setFields[k] = val
	}
	if len(setFields) == 0 {
		return fmt.Errorf("empty SET payload in MATCH statement")
	}

	resolvedMatchWhere, err := e.substituteBindingsInMatchWhere(stmt.MatchSet.MatchWhere, bindings)
	if err != nil {
		return err
	}

	var targets []MatchTarget
	if e.matchResolver != nil {
		targets, err = e.matchResolver(ctx, resolvedMatchWhere, stmt.MatchSet.TargetVar)
	} else {
		targets, err = e.defaultMatchTargets(ctx, tx, resolvedMatchWhere, stmt.MatchSet.TargetVar)
	}
	if err != nil {
		return err
	}

	for _, t := range targets {
		if t.ID == "" {
			continue
		}
		// Ensure existing object is seeded in engine for update
		e.resolveExistingObject(ctx, nil, t.ID)
		if err := tx.Stage(Mutation{
			Action:      ActionUpdateNode,
			TargetKind:  t.Kind,
			TargetID:    t.ID,
			Fields:      maps.Clone(setFields),
			SafetyClass: SafetyWrite,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *ZQLExecutor) substituteBindingsInMatchWhere(matchWhere string, bindings map[string]any) (string, error) {
	if !strings.Contains(matchWhere, "$") {
		return matchWhere, nil
	}
	var sb strings.Builder
	runes := []rune(matchWhere)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if ch == '"' || ch == '\'' {
			quote := ch
			sb.WriteRune(quote)
			i++
			for i < len(runes) {
				sb.WriteRune(runes[i])
				if runes[i] == '\\' && i+1 < len(runes) {
					i++
					sb.WriteRune(runes[i])
				} else if runes[i] == quote {
					break
				}
				i++
			}
			continue
		}
		if ch == '$' && i+1 < len(runes) && (unicode.IsLetter(runes[i+1]) || runes[i+1] == '_') {
			i++
			var nameBuf strings.Builder
			for i < len(runes) && isZQLIdentRune(runes[i]) {
				nameBuf.WriteRune(runes[i])
				i++
			}
			var path []string
			for i < len(runes) && runes[i] == '.' {
				i++
				var segBuf strings.Builder
				for i < len(runes) && isZQLIdentRune(runes[i]) {
					segBuf.WriteRune(runes[i])
					i++
				}
				if segBuf.Len() > 0 {
					path = append(path, segBuf.String())
				}
			}
			i--
			val, err := e.resolveExpression(VariableRefExpr{VariableName: nameBuf.String(), Path: path}, bindings)
			if err != nil {
				return "", err
			}
			sb.WriteString(formatZPARQLLiteral(val))
			continue
		}
		sb.WriteRune(ch)
	}
	return sb.String(), nil
}

func formatZPARQLLiteral(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return fmt.Sprintf("%q", x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int, int64, float64:
		return fmt.Sprintf("%v", x)
	case []string:
		parts := make([]string, len(x))
		for i, s := range x {
			parts[i] = fmt.Sprintf("%q", s)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = formatZPARQLLiteral(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprintf("%q", fmt.Sprintf("%v", x))
	}
}

// PrepareMatchQuery parses a ZPARQL MATCH ... [WHERE ...] clause, resolves the target
// variable if omitted, and returns the compiled QueryAST plus referenced node kinds.
func PrepareMatchQuery(matchWhere, targetVar string) (*traversal.QueryAST, []string, error) {
	probeAST, err := traversal.ParseZPARQL(matchWhere + " RETURN 1;")
	if err != nil {
		return nil, nil, fmt.Errorf("%s: invalid MATCH predicate: %w", ErrCodeZQLSyntaxError, err)
	}
	if targetVar == "" {
		if len(probeAST.Patterns) == 0 || len(probeAST.Patterns[0].Nodes) == 0 || probeAST.Patterns[0].Nodes[0].Variable == "" {
			return nil, nil, fmt.Errorf("%s: MATCH clause must bind a node variable", ErrCodeZQLSyntaxError)
		}
		targetVar = probeAST.Patterns[0].Nodes[0].Variable
	}
	queryStr := fmt.Sprintf("%s RETURN %s.id AS id, %s.kind AS kind;", matchWhere, targetVar, targetVar)
	ast, err := traversal.ParseZPARQL(queryStr)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: invalid MATCH predicate: %w", ErrCodeZQLSyntaxError, err)
	}
	kindSet := make(map[string]bool)
	for _, p := range ast.Patterns {
		for _, n := range p.Nodes {
			if n.Kind != "" {
				kindSet[n.Kind] = true
			}
		}
	}
	kinds := make([]string, 0, len(kindSet))
	for k := range kindSet {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	return ast, kinds, nil
}

// ExecuteMatchQuery runs a compiled MATCH QueryAST against idx and returns deduplicated targets.
func ExecuteMatchQuery(ctx context.Context, idx *traversal.GraphIndex, ast *traversal.QueryAST) ([]MatchTarget, error) {
	res, err := traversal.NewQueryExecutor(idx).Execute(ctx, ast)
	if err != nil {
		return nil, fmt.Errorf("MATCH execution failed: %w", err)
	}
	seen := make(map[string]bool, len(res.Rows))
	targets := make([]MatchTarget, 0, len(res.Rows))
	for _, row := range res.Rows {
		id, _ := row["id"].(string)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		kind, _ := row["kind"].(string)
		targets = append(targets, MatchTarget{ID: id, Kind: kind})
	}
	return targets, nil
}

func (e *ZQLExecutor) defaultMatchTargets(ctx context.Context, tx *Transaction, matchWhere, targetVar string) ([]MatchTarget, error) {
	ast, _, err := PrepareMatchQuery(matchWhere, targetVar)
	if err != nil {
		return nil, err
	}

	idx := traversal.NewGraphIndex()
	snap := e.engine.Snapshot(ctx)
	byID := make(map[string]map[string]any, len(snap))
	for _, obj := range snap {
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			byID[id] = obj
		}
	}
	if tx != nil {
		for _, staged := range tx.StagedMutations() {
			if staged.TargetID == "" {
				continue
			}
			switch staged.Action {
			case ActionCreateNode:
				obj := deepCopyMap(staged.Fields)
				if obj == nil {
					obj = map[string]any{}
				}
				obj["id"] = staged.TargetID
				obj["kind"] = staged.TargetKind
				byID[staged.TargetID] = obj
			case ActionUpdateNode:
				if obj, ok := byID[staged.TargetID]; ok {
					for k, v := range staged.Fields {
						obj[k] = v
					}
					for _, cf := range staged.ClearFields {
						delete(obj, cf)
					}
					for k, v := range staged.AppendFields {
						obj[k] = MergeAppendRefs(obj[k], v)
					}
					for k, v := range staged.RemoveFields {
						obj[k] = MergeRemoveRefs(obj[k], v)
					}
				}
			case ActionRemoveEdge:
				delete(byID, staged.TargetID)
			}
		}
	}

	for _, id := range slices.Sorted(maps.Keys(byID)) {
		obj := byID[id]
		kind := objects.GetString(obj, objects.FieldKeyKind)
		traversal.AddQueryObject(idx, kind, obj)
		traversal.AddQueryObjectEdges(idx, id, obj)
	}

	targets, err := ExecuteMatchQuery(ctx, idx, ast)
	if err != nil {
		return nil, err
	}
	for i := range targets {
		if targets[i].Kind == "" {
			if obj, ok := byID[targets[i].ID]; ok {
				targets[i].Kind = objects.GetString(obj, objects.FieldKeyKind)
			}
		}
	}
	return targets, nil
}

func (e *ZQLExecutor) execPromoteStatement(ctx context.Context, stmt Statement, tx *Transaction, bindings map[string]any) error {
	if stmt.Promote == nil {
		return fmt.Errorf("nil PROMOTE statement")
	}
	idVal, err := e.resolveExpression(stmt.Promote.ID, bindings)
	if err != nil {
		return err
	}
	if idVal == nil {
		return fmt.Errorf("target_id is required for PROMOTE")
	}
	targetID := strings.TrimSpace(fmt.Sprintf("%v", idVal))
	if targetID == "" {
		return fmt.Errorf("target_id is required for PROMOTE")
	}

	statusVal, err := e.resolveExpression(stmt.Promote.TargetStatus, bindings)
	if err != nil {
		return err
	}
	if statusVal == nil {
		return fmt.Errorf("target status is required for PROMOTE")
	}
	targetStatus := strings.TrimSpace(fmt.Sprintf("%v", statusVal))
	if targetStatus == "" {
		return fmt.Errorf("target status is required for PROMOTE")
	}

	existing, exists := e.resolveExistingObject(ctx, tx, targetID)
	if !exists {
		return fmt.Errorf("node %s not found for PROMOTE", targetID)
	}

	kind := stmt.Promote.Kind
	if kind == "" {
		kind = objects.GetString(existing, objects.FieldKeyKind)
	}
	kind = normalizeMutationKind(kind)
	currentStatus := objects.GetString(existing, objects.FieldKeyStatus)
	if strings.EqualFold(currentStatus, targetStatus) {
		return nil
	}

	var hops []PromoteHop
	if e.promotePlanner != nil {
		hops, err = e.promotePlanner(ctx, kind, targetID, currentStatus, targetStatus, existing)
	} else {
		hops, err = DefaultPlanPromoteHops(kind, targetID, currentStatus, targetStatus)
	}
	if err != nil {
		return err
	}

	for _, hop := range hops {
		if err := tx.Stage(Mutation{
			Action:           ActionUpdateNode,
			TargetKind:       kind,
			TargetID:         targetID,
			Fields:           map[string]any{objects.FieldKeyStatus: hop.To},
			ClearFields:      hop.ClearFields,
			StatusTransition: fmt.Sprintf("%s -> %s", hop.From, hop.To),
			SafetyClass:      SafetyWrite,
		}); err != nil {
			return err
		}
	}
	return nil
}

// DefaultPlanPromoteHops plans shortest-path lifecycle hops using the global LifecycleLoader.
func DefaultPlanPromoteHops(kind, id, currentStatus, targetStatus string) ([]PromoteHop, error) {
	loader := objects.GetGlobalLifecycleLoader()
	if loader == nil {
		return nil, fmt.Errorf("lifecycle loader unavailable for %s (%s)", id, kind)
	}
	lc, err := loader.LoadLifecycle(kind)
	if err != nil || lc == nil {
		return nil, fmt.Errorf("lifecycle not found for kind %s (%s): %v", kind, id, err)
	}
	validTarget, err := loader.IsValidStatus(kind, targetStatus)
	if err != nil || !validTarget {
		return nil, fmt.Errorf("%s (%s): invalid target status %q", id, kind, targetStatus)
	}
	if strings.EqualFold(currentStatus, targetStatus) {
		return nil, nil
	}

	type queueItem struct {
		status string
		path   []PromoteHop
	}
	visited := map[string]bool{strings.ToLower(currentStatus): true}
	queue := []queueItem{{status: currentStatus}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		allowed, err := loader.GetAllowedTransitions(kind, cur.status)
		if err != nil {
			continue
		}
		for _, next := range allowed {
			key := strings.ToLower(next)
			if visited[key] {
				continue
			}
			visited[key] = true
			hop := PromoteHop{
				From:        cur.status,
				To:          next,
				ClearFields: objects.TransitionClearFields(lc, cur.status, next),
			}
			nextPath := append(append([]PromoteHop(nil), cur.path...), hop)
			if strings.EqualFold(next, targetStatus) {
				return nextPath, nil
			}
			queue = append(queue, queueItem{status: next, path: nextPath})
		}
	}

	return nil, fmt.Errorf("%s (%s): no valid lifecycle transition path from %q to %q", id, kind, currentStatus, targetStatus)
}

func (e *ZQLExecutor) resolveUpsertTargetID(u *UpsertExpr, bindings map[string]any) (string, error) {
	if u.ID != nil {
		idVal, err := e.resolveExpression(u.ID, bindings)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%v", idVal), nil
	}
	if idExpr, ok := u.Payload.Fields["id"]; ok {
		idVal, err := e.resolveExpression(idExpr, bindings)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%v", idVal), nil
	}
	return generateIDForKind(u.Kind), nil
}

func (e *ZQLExecutor) buildMutation(u *UpsertExpr, bindings map[string]any) (Mutation, error) {
	targetID, err := e.resolveUpsertTargetID(u, bindings)
	if err != nil {
		return Mutation{}, err
	}

	fields := make(map[string]any, len(u.Payload.Fields))
	for k, fExpr := range u.Payload.Fields {
		if k == "id" || k == "kind" {
			continue
		}
		val, err := e.resolveExpression(fExpr, bindings)
		if err != nil {
			return Mutation{}, err
		}
		fields[k] = val
	}

	action := ActionCreateNode
	// If node exists in objectResolver or engine, treat as update
	if e.objectResolver != nil {
		existing, exists, err := e.objectResolver(context.Background(), targetID)
		if err != nil {
			logging.LogSwallowedError(err)
		} else if exists && existing != nil {
			action = ActionUpdateNode
			e.engine.Seed(targetID, existing)
		}
	}
	if action != ActionUpdateNode {
		if _, exists := e.engine.Get(context.Background(), targetID); exists {
			action = ActionUpdateNode
		}
	}

	return Mutation{
		Action:      action,
		TargetKind:  normalizeMutationKind(u.Kind),
		TargetID:    targetID,
		Fields:      fields,
		SafetyClass: SafetyWrite,
	}, nil
}

func (e *ZQLExecutor) resolveExpression(expr ZQLExpression, bindings map[string]any) (any, error) {
	if expr == nil {
		return nil, nil
	}

	switch x := expr.(type) {
	case LiteralExpr:
		return x.Value, nil

	case VariableRefExpr:
		val, ok := bindings[x.VariableName]
		if !ok {
			return nil, fmt.Errorf("%s: variable $%s not found in execution bindings",
				ErrCodeZQLUnboundVariable, x.VariableName)
		}
		// Resolve path segments
		current := val
		for _, seg := range x.Path {
			m, ok := current.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s: cannot access path segment %q on non-object value %v",
					ErrCodeZQLUnresolvedPath, seg, current)
			}
			current, ok = m[seg]
			if !ok {
				return nil, fmt.Errorf("%s: field %q not found in object for variable $%s",
					ErrCodeZQLUnresolvedPath, seg, x.VariableName)
			}
		}
		return current, nil

	case ObjectLiteralExpr:
		res := make(map[string]any, len(x.Fields))
		for k, fExpr := range x.Fields {
			val, err := e.resolveExpression(fExpr, bindings)
			if err != nil {
				return nil, err
			}
			res[k] = val
		}
		return res, nil

	case ListLiteralExpr:
		res := make([]any, len(x.Items))
		for i, item := range x.Items {
			val, err := e.resolveExpression(item, bindings)
			if err != nil {
				return nil, err
			}
			res[i] = val
		}
		return res, nil

	case UpsertExpr:
		targetID := ""
		if x.ID != nil {
			idVal, err := e.resolveExpression(x.ID, bindings)
			if err != nil {
				return nil, err
			}
			targetID = fmt.Sprintf("%v", idVal)
		} else if idExpr, ok := x.Payload.Fields["id"]; ok {
			idVal, err := e.resolveExpression(idExpr, bindings)
			if err != nil {
				return nil, err
			}
			targetID = fmt.Sprintf("%v", idVal)
		}

		// Build payload object map
		res := make(map[string]any, len(x.Payload.Fields))
		for k, fExpr := range x.Payload.Fields {
			val, err := e.resolveExpression(fExpr, bindings)
			if err != nil {
				return nil, err
			}
			res[k] = val
		}
		if targetID != "" {
			res["id"] = targetID
		}
		if _, ok := res["kind"]; !ok {
			res["kind"] = normalizeMutationKind(x.Kind)
		}
		return res, nil
	}

	return nil, fmt.Errorf("unsupported expression type %T", expr)
}

func normalizeMutationKind(kind string) string {
	trimmed := strings.ToLower(strings.TrimSpace(kind))
	if trimmed == "" {
		return ""
	}
	if canonical := objects.GetCanonicalKind(trimmed); strings.TrimSpace(canonical) != "" {
		return strings.ToLower(strings.TrimSpace(canonical))
	}
	return trimmed
}

func resolveKindIDPrefix(kind string) string {
	normalized := normalizeMutationKind(kind)
	if normalized == "" {
		return "OBJ"
	}
	cfg := validation.GetGlobalIDPrefixesConfig()
	if cfg != nil && cfg.HasExplicitMapping(normalized) {
		if prefixes := cfg.GetPrefixesForKind(normalized); len(prefixes) > 0 {
			if p := strings.TrimRight(strings.TrimSpace(prefixes[0]), "-"); p != "" {
				return strings.ToUpper(p)
			}
		}
	}
	if loader := objects.GetGlobalSpecLoader(); loader != nil {
		if spec, err := loader.LoadSpecWithInheritance(normalized + ".yaml"); err == nil && spec != nil && len(spec.IDPrefixes) > 0 {
			if p := strings.TrimRight(strings.TrimSpace(spec.IDPrefixes[0]), "-"); p != "" {
				return strings.ToUpper(p)
			}
		}
	}
	if cfg != nil {
		if prefixes := cfg.GetPrefixesForKind(normalized); len(prefixes) > 0 {
			if p := strings.TrimRight(strings.TrimSpace(prefixes[0]), "-"); p != "" {
				return strings.ToUpper(p)
			}
		}
	}
	return strings.ToUpper(normalized[:min(len(normalized), 3)])
}

func generateIDForKind(kind string) string {
	return fmt.Sprintf("%s-%d-%s", resolveKindIDPrefix(kind), time.Now().UnixNano(), randomHex(4))
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		logging.LogSwallowedError(err)
	}
	return hex.EncodeToString(b)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
