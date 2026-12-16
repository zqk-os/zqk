package refactor

import (
	"errors"
	"fmt"
)

// Language constants identify canonical language providers registered in the refactor registry.
const (
	LanguageGo         = "go"
	LanguageTypeScript = "typescript"
	LanguagePython     = "python"
	LanguageRust       = "rust"
)

// File extension constants for built-in language providers.
const (
	ExtGo = ".go"
)

// OperationKind identifies the refactor or impact operation being planned or executed.
type OperationKind string

const (
	OperationRename OperationKind = "rename"
	OperationMove   OperationKind = "move"
	OperationEdit   OperationKind = "edit"
	OperationImpact OperationKind = "impact"
)

// EditAction identifies the mutation strategy for a structured edit instruction.
type EditAction string

const (
	EditActionReplace EditAction = "replace"
	EditActionAppend  EditAction = "append"
)

// DiagnosticSeverity represents the severity level of a refactor diagnostic.
type DiagnosticSeverity string

const (
	SeverityError   DiagnosticSeverity = "error"
	SeverityWarning DiagnosticSeverity = "warning"
	SeverityInfo    DiagnosticSeverity = "info"
)

// ErrorKind categorizes typed refactor and impact engine errors.
type ErrorKind string

const (
	KindPolicyViolation     ErrorKind = "PolicyViolation"
	KindParseError          ErrorKind = "ParseError"
	KindTypeError           ErrorKind = "TypeError"
	KindConflictError       ErrorKind = "ConflictError"
	KindAmbiguousMatch      ErrorKind = "AmbiguousMatch"
	KindUnsafeMove          ErrorKind = "UnsafeMove"
	KindIOError             ErrorKind = "IOError"
	KindTimeoutError        ErrorKind = "TimeoutError"
	KindInternalInvariant   ErrorKind = "InternalInvariant"
	KindUnsupportedLanguage ErrorKind = "UnsupportedLanguage"
)

// Diagnostic codes emitted by the refactor and impact engine.
const (
	CodeUnclassified          = "UNCLASSIFIED"
	CodeUnsupportedLanguage   = "UNSUPPORTED_LANGUAGE"
	CodePathOutsideRoot       = "PATH_OUTSIDE_ROOT"
	CodeGoParseFailed         = "GO_PARSE_FAILED"
	CodePreflightTypecheck    = "PREFLIGHT_TYPECHECK_FAILED"
	CodePreflightParseFailed  = "PREFLIGHT_PARSE_FAILED"
	CodeRenameSymbolRequired  = "RENAME_SYMBOL_REQUIRED"
	CodeRenameTypecheckFailed = "RENAME_TYPECHECK_FAILED"
	CodeRenameNoMatch         = "RENAME_NO_MATCH"
	CodeRenameAmbiguous       = "RENAME_AMBIGUOUS"
	CodeRenameNoChanges       = "RENAME_NO_CHANGES"
	CodeMoveFilesRequired     = "MOVE_FILES_REQUIRED"
	CodeMovePackageMismatch   = "MOVE_PACKAGE_MISMATCH"
	CodeMoveDestConflict      = "MOVE_DEST_CONFLICT"
	CodeMoveSymbolNotFound    = "MOVE_SYMBOL_NOT_FOUND"
	CodeEditEmpty             = "EDIT_EMPTY"
	CodeEditTargetNotFound    = "EDIT_TARGET_NOT_FOUND"
	CodeEditActionUnsupported = "EDIT_ACTION_UNSUPPORTED"
	CodeImpactSymbolRequired  = "IMPACT_SYMBOL_REQUIRED"
	CodeImpactNoDecl          = "IMPACT_NO_DECL"
	CodeImpactAmbiguous       = "IMPACT_AMBIGUOUS"
)

// SymbolKind constants classify Go declarations during disambiguation.
const (
	SymbolKindFunction = "function"
	SymbolKindMethod   = "method"
	SymbolKindType     = "type"
	SymbolKindVar      = "var"
	SymbolKindConst    = "const"
	SymbolKindField    = "field"
	SymbolKindObject   = "object"
)

// Diagnostic is a structured, machine-readable diagnostic emitted by refactor or impact operations.
type Diagnostic struct {
	Code        string             `json:"code" yaml:"code"`
	Kind        ErrorKind          `json:"kind" yaml:"kind"`
	Message     string             `json:"message" yaml:"message"`
	File        string             `json:"file,omitempty" yaml:"file,omitempty"`
	Line        int                `json:"line,omitempty" yaml:"line,omitempty"`
	Column      int                `json:"column,omitempty" yaml:"column,omitempty"`
	Symbol      string             `json:"symbol,omitempty" yaml:"symbol,omitempty"`
	Evidence    string             `json:"evidence,omitempty" yaml:"evidence,omitempty"`
	Severity    DiagnosticSeverity `json:"severity,omitempty" yaml:"severity,omitempty"`
	Remediation []string           `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// RefactorError is a typed error carrying structured diagnostic metadata and remediation hints.
type RefactorError struct {
	Kind        ErrorKind
	Code        string
	Message     string
	Remediation []string
	Cause       error
	File        string
	Line        int
	Column      int
	Symbol      string
	Evidence    string
}

// Error implements the error interface.
func (e *RefactorError) Error() string {
	if e.Cause == nil {
		return fmt.Sprintf("%s (%s): %s", e.Kind, e.Code, e.Message)
	}
	return fmt.Sprintf("%s (%s): %s: %v", e.Kind, e.Code, e.Message, e.Cause)
}

// Unwrap returns the underlying cause for errors.Is / errors.As traversal.
func (e *RefactorError) Unwrap() error {
	return e.Cause
}

// ToDiagnostic converts any error into a structured Diagnostic.
func ToDiagnostic(err error) Diagnostic {
	if err == nil {
		return Diagnostic{}
	}
	var re *RefactorError
	if errors.As(err, &re) {
		return Diagnostic{
			Code:        re.Code,
			Kind:        re.Kind,
			Message:     re.Message,
			File:        re.File,
			Line:        re.Line,
			Column:      re.Column,
			Symbol:      re.Symbol,
			Evidence:    re.Evidence,
			Severity:    SeverityError,
			Remediation: re.Remediation,
		}
	}
	return Diagnostic{
		Code:     CodeUnclassified,
		Kind:     KindInternalInvariant,
		Message:  err.Error(),
		Severity: SeverityError,
	}
}

// Change describes a single planned or applied file mutation.
type Change struct {
	File        string        `json:"file" yaml:"file"`
	Kind        OperationKind `json:"kind" yaml:"kind"`
	Description string        `json:"description" yaml:"description"`
	DiffPreview string        `json:"diff_preview,omitempty" yaml:"diff_preview,omitempty"`
}

// Match identifies a symbol declaration, reference, or call site in source code.
type Match struct {
	File    string `json:"file" yaml:"file"`
	Line    int    `json:"line" yaml:"line"`
	Column  int    `json:"column" yaml:"column"`
	Content string `json:"content" yaml:"content"`
}

// Plan represents the deterministic output of a refactor planning pass.
// By default DryRun is true and Applied is false; callers must explicitly invoke ApplyPlan.
type Plan struct {
	Language    string            `json:"language" yaml:"language"`
	Operation   OperationKind     `json:"operation" yaml:"operation"`
	Root        string            `json:"root" yaml:"root"`
	DryRun      bool              `json:"dry_run" yaml:"dry_run"`
	Applied     bool              `json:"applied" yaml:"applied"`
	Changes     []Change          `json:"changes" yaml:"changes"`
	Diagnostics []Diagnostic      `json:"diagnostics,omitempty" yaml:"diagnostics,omitempty"`
	Buffers     map[string][]byte `json:"-" yaml:"-"`
}

// RenameRequest configures a type-aware symbol rename operation.
type RenameRequest struct {
	Root       string `json:"root" yaml:"root"`
	Symbol     string `json:"symbol" yaml:"symbol"`
	NewName    string `json:"new_name" yaml:"new_name"`
	DeclFile   string `json:"decl_file,omitempty" yaml:"decl_file,omitempty"`
	SymbolKind string `json:"symbol_kind,omitempty" yaml:"symbol_kind,omitempty"`
	Language   string `json:"language,omitempty" yaml:"language,omitempty"`
	Apply      bool   `json:"apply,omitempty" yaml:"apply,omitempty"`
}

// MoveRequest configures a declaration move operation between files.
type MoveRequest struct {
	Root     string `json:"root" yaml:"root"`
	Symbol   string `json:"symbol" yaml:"symbol"`
	FromFile string `json:"from_file" yaml:"from_file"`
	ToFile   string `json:"to_file" yaml:"to_file"`
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
	Apply    bool   `json:"apply,omitempty" yaml:"apply,omitempty"`
}

// EditInstruction defines a single targeted edit to a source file.
type EditInstruction struct {
	File      string     `json:"file" yaml:"file"`
	Action    EditAction `json:"action" yaml:"action"`
	Target    string     `json:"target,omitempty" yaml:"target,omitempty"`
	Template  string     `json:"template,omitempty" yaml:"template,omitempty"`
	LineStart int        `json:"line_start,omitempty" yaml:"line_start,omitempty"`
	LineEnd   int        `json:"line_end,omitempty" yaml:"line_end,omitempty"`
}

// EditRequest configures one or more structured source edits.
type EditRequest struct {
	Root     string            `json:"root" yaml:"root"`
	Edits    []EditInstruction `json:"edits" yaml:"edits"`
	Language string            `json:"language,omitempty" yaml:"language,omitempty"`
	Apply    bool              `json:"apply,omitempty" yaml:"apply,omitempty"`
}

// ImpactRequest configures a symbol blast-radius analysis.
type ImpactRequest struct {
	Root     string `json:"root" yaml:"root"`
	Symbol   string `json:"symbol" yaml:"symbol"`
	DeclPath string `json:"decl_path,omitempty" yaml:"decl_path,omitempty"`
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
}

// ImpactResult reports declarations, references, and call sites for a symbol.
type ImpactResult struct {
	Language     string       `json:"language" yaml:"language"`
	Symbol       string       `json:"symbol" yaml:"symbol"`
	Declarations []Match      `json:"declarations" yaml:"declarations"`
	References   []Match      `json:"references" yaml:"references"`
	CallSites    []Match      `json:"call_sites,omitempty" yaml:"call_sites,omitempty"`
	Diagnostics  []Diagnostic `json:"diagnostics,omitempty" yaml:"diagnostics,omitempty"`
}
