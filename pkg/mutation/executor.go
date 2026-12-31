package mutation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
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

// ZQLExecutor compiles and executes a parsed ZQLProgram against a TransactionEngine or store.
type ZQLExecutor struct {
	engine         *TransactionEngine
	validator      PreflightValidator
	objectResolver ExistingObjectResolver
	createGate     CreateGate
	dryRunGate     DryRunGate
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
	mut := Mutation{
		Action:      ActionRemoveEdge,
		TargetKind:  stmt.DeleteKind,
		TargetID:    fmt.Sprintf("%v", idVal),
		SafetyClass: SafetyDestructive,
	}
	return tx.Stage(mut)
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
		TargetKind:  u.Kind,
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
			res["kind"] = x.Kind
		}
		return res, nil
	}

	return nil, fmt.Errorf("unsupported expression type %T", expr)
}

func resolveKindIDPrefix(kind string) string {
	normalized := strings.ToLower(strings.TrimSpace(kind))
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
