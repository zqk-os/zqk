package mutation

// StatementType identifies discrete AST statement node types.
type StatementType string

const (
	StmtBeginTransaction    StatementType = "BeginTransaction"
	StmtCommitTransaction   StatementType = "CommitTransaction"
	StmtRollbackTransaction StatementType = "RollbackTransaction"
	StmtLet                 StatementType = "Let"
	StmtUpsert              StatementType = "Upsert"
	StmtDelete              StatementType = "Delete"
	StmtAppend              StatementType = "Append"
	StmtRemove              StatementType = "Remove"
	StmtMatchSet            StatementType = "MatchSet"
	StmtPromote             StatementType = "Promote"
)

// ZQLExpression marks any expression in a ZQL AST.
type ZQLExpression interface {
	isZQLExpr()
}

// LiteralExpr represents a literal scalar value (string, number, bool, null).
type LiteralExpr struct {
	Value any `json:"value"`
}

func (LiteralExpr) isZQLExpr() {}

// VariableRefExpr represents a variable reference like $plan.id.
type VariableRefExpr struct {
	VariableName string   `json:"variable_name"`  // without leading $
	Path         []string `json:"path,omitempty"` // nested field path e.g. ["id"]
}

func (VariableRefExpr) isZQLExpr() {}

// ObjectLiteralExpr represents { field1: expr, field2: expr }.
type ObjectLiteralExpr struct {
	Fields map[string]ZQLExpression `json:"fields"`
}

func (ObjectLiteralExpr) isZQLExpr() {}

// ListLiteralExpr represents [ expr1, expr2, ... ].
type ListLiteralExpr struct {
	Items []ZQLExpression `json:"items"`
}

func (ListLiteralExpr) isZQLExpr() {}

// UpsertExpr represents an UPSERT mutation expression.
type UpsertExpr struct {
	Kind      string            `json:"kind"`
	ID        ZQLExpression     `json:"id,omitempty"`
	BindAs    string            `json:"bind_as,omitempty"`
	Payload   ObjectLiteralExpr `json:"payload"`
	Returning []string          `json:"returning,omitempty"`
}

func (UpsertExpr) isZQLExpr() {}

// RefPatchExpr represents an APPEND or REMOVE mutation on ref array fields.
type RefPatchExpr struct {
	Kind    string            `json:"kind,omitempty"`
	ID      ZQLExpression     `json:"id,omitempty"`
	Payload ObjectLiteralExpr `json:"payload"`
}

func (RefPatchExpr) isZQLExpr() {}

// MatchSetExpr represents a MATCH ... [WHERE ...] SET ... bulk mutation statement.
type MatchSetExpr struct {
	MatchWhere string            `json:"match_where"`
	TargetVar  string            `json:"target_var,omitempty"`
	Payload    ObjectLiteralExpr `json:"payload"`
}

func (MatchSetExpr) isZQLExpr() {}

// PromoteExpr represents a PROMOTE <id> TO <status> lifecycle promotion statement.
type PromoteExpr struct {
	Kind         string        `json:"kind,omitempty"`
	ID           ZQLExpression `json:"id"`
	TargetStatus ZQLExpression `json:"target_status"`
}

func (PromoteExpr) isZQLExpr() {}

// Statement represents an individual executable ZQL statement conforming to Draft 2020-12 AST.
type Statement struct {
	NodeType       StatementType `json:"node_type"`
	Line           int           `json:"line"`
	Column         int           `json:"column"`
	IsolationLevel IsolationMode `json:"isolation_level,omitempty"`
	VariableName   string        `json:"variable_name,omitempty"` // For LET
	Expression     ZQLExpression `json:"expression,omitempty"`    // For LET
	Upsert         *UpsertExpr   `json:"upsert,omitempty"`        // For UPSERT
	DeleteKind     string        `json:"kind,omitempty"`          // For DELETE
	DeleteID       ZQLExpression `json:"id,omitempty"`            // For DELETE
	CascadeMode    string        `json:"cascade_mode,omitempty"`  // CASCADE or RESTRICT
	RefPatch       *RefPatchExpr `json:"ref_patch,omitempty"`     // For APPEND / REMOVE
	MatchSet       *MatchSetExpr `json:"match_set,omitempty"`     // For MATCH ... SET
	Promote        *PromoteExpr  `json:"promote,omitempty"`       // For PROMOTE
}

// ZQLProgram represents the top-level parsed AST.
type ZQLProgram struct {
	Version    string      `json:"version"`
	Type       string      `json:"type"` // "Program"
	Statements []Statement `json:"statements"`
}

// ApplyDryRunIsolation sets IsolationDryRun on all StmtBeginTransaction statements in the program.
func (p *ZQLProgram) ApplyDryRunIsolation() {
	if p == nil {
		return
	}
	for i := range p.Statements {
		if p.Statements[i].NodeType == StmtBeginTransaction {
			p.Statements[i].IsolationLevel = IsolationDryRun
		}
	}
}
