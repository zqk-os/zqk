package mcp

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/refactor"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// Native AST refactor and impact MCP tool suffixes (brand-prefixed via GetToolName).
const (
	refactorToolRename = "refactor_rename"
	refactorToolMove   = "refactor_move"
	refactorToolImpact = "impact"

	refactorArgSymbol     = "symbol"
	refactorArgNewName    = "new_name"
	refactorArgDeclFile   = "decl_file"
	refactorArgSymbolKind = "symbol_kind"
	refactorArgFromFile   = "from_file"
	refactorArgToFile     = "to_file"
	refactorArgDeclPath   = "decl_path"
	refactorArgDir        = "dir"
	refactorArgLang       = "lang"
	refactorArgApply      = "apply"

	refactorDirCurrent = "."

	refactorDescRename = "Type-aware AST symbol rename across the project. Dry-run by default: returns the planned changes with diff previews; set apply=true to write them."
	refactorDescMove   = "Move a top-level declaration between files of the same package via the AST engine. Dry-run by default; set apply=true to write the change."
	refactorDescImpact = "Read-only symbol blast radius: declarations, references and call sites resolved through the AST engine."

	refactorErrSymbolRequired  = "Missing required parameter: symbol"
	refactorErrNewNameRequired = "Missing required parameter: new_name"
	refactorErrFilesRequired   = "Missing required parameters: from_file and to_file"
)

// RegisterRefactorTools registers the native, in-process AST refactor and impact tools
// (refactor_rename, refactor_move, impact). Mutating tools default to dry-run; writes
// require an explicit apply=true, and every path is confined to the project root.
func RegisterRefactorTools(server *Server) {
	NewToolBuilder(GetToolName(refactorToolRename), refactorDescRename).
		AddStringProperty(refactorArgSymbol, "Existing symbol name to rename").
		MarkRequired(refactorArgSymbol).
		AddStringProperty(refactorArgNewName, "New identifier for the symbol").
		MarkRequired(refactorArgNewName).
		AddStringProperty(refactorArgDeclFile, "Optional declaration file (relative to dir) used to disambiguate").
		AddStringProperty(refactorArgSymbolKind, "Optional symbol kind used to disambiguate (function, method, type, var, const, field)").
		AddStringPropertyWithDefault(refactorArgDir, "Directory within the project root to operate in", refactorDirCurrent).
		AddStringProperty(refactorArgLang, "Optional language provider (default: inferred, e.g. go)").
		AddBooleanPropertyWithDefault(refactorArgApply, "Write changes to disk (default false = dry-run)", false).
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleRefactorRename(ctx, server, args)
		})

	NewToolBuilder(GetToolName(refactorToolMove), refactorDescMove).
		AddStringProperty(refactorArgSymbol, "Top-level declaration to move").
		MarkRequired(refactorArgSymbol).
		AddStringProperty(refactorArgFromFile, "Source file (relative to dir)").
		MarkRequired(refactorArgFromFile).
		AddStringProperty(refactorArgToFile, "Destination file (relative to dir)").
		MarkRequired(refactorArgToFile).
		AddStringPropertyWithDefault(refactorArgDir, "Directory within the project root to operate in", refactorDirCurrent).
		AddStringProperty(refactorArgLang, "Optional language provider (default: inferred, e.g. go)").
		AddBooleanPropertyWithDefault(refactorArgApply, "Write changes to disk (default false = dry-run)", false).
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleRefactorMove(ctx, server, args)
		})

	NewToolBuilder(GetToolName(refactorToolImpact), refactorDescImpact).
		AddStringProperty(refactorArgSymbol, "Symbol to analyze").
		MarkRequired(refactorArgSymbol).
		AddStringProperty(refactorArgDeclPath, "Optional declaration file or directory (relative to dir) used to disambiguate").
		AddStringPropertyWithDefault(refactorArgDir, "Directory within the project root to operate in", refactorDirCurrent).
		AddStringProperty(refactorArgLang, "Optional language provider (default: inferred, e.g. go)").
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleImpact(ctx, server, args)
		})
}

// HandleRefactorRename plans (and only with apply=true, applies) a type-aware rename.
func HandleRefactorRename(ctx context.Context, server *Server, args map[string]any) (any, error) {
	symbol := refactorStringArg(args, refactorArgSymbol)
	if err := strutil.ErrorOnBlank(symbol, refactorErrSymbolRequired); err != nil {
		return nil, refactorElicit(err.Error(), refactorArgSymbol, "Existing symbol name", "ComputeValue")
	}
	newName := refactorStringArg(args, refactorArgNewName)
	if err := strutil.ErrorOnBlank(newName, refactorErrNewNameRequired); err != nil {
		return nil, refactorElicit(err.Error(), refactorArgNewName, "New identifier", "Doubled")
	}
	root, err := resolveRefactorRoot(server, args)
	if err != nil {
		return nil, err
	}
	return refactor.DefaultRegistry().ExecuteRename(EnsureContext(ctx), refactor.RenameRequest{
		Root:       root,
		Symbol:     symbol,
		NewName:    newName,
		DeclFile:   refactorStringArg(args, refactorArgDeclFile),
		SymbolKind: refactorStringArg(args, refactorArgSymbolKind),
		Language:   refactorStringArg(args, refactorArgLang),
		Apply:      refactorApplyArg(args),
	})
}

// HandleRefactorMove plans (and only with apply=true, applies) a declaration move.
func HandleRefactorMove(ctx context.Context, server *Server, args map[string]any) (any, error) {
	symbol := refactorStringArg(args, refactorArgSymbol)
	if err := strutil.ErrorOnBlank(symbol, refactorErrSymbolRequired); err != nil {
		return nil, refactorElicit(err.Error(), refactorArgSymbol, "Declaration to move", "Helper")
	}
	fromFile := refactorStringArg(args, refactorArgFromFile)
	toFile := refactorStringArg(args, refactorArgToFile)
	if strutil.IsBlank(fromFile) || strutil.IsBlank(toFile) {
		return nil, refactorElicit(refactorErrFilesRequired, refactorArgFromFile, "Source file", "pkg/calc/calc.go")
	}
	root, err := resolveRefactorRoot(server, args)
	if err != nil {
		return nil, err
	}
	return refactor.DefaultRegistry().ExecuteMove(EnsureContext(ctx), refactor.MoveRequest{
		Root:     root,
		Symbol:   symbol,
		FromFile: fromFile,
		ToFile:   toFile,
		Language: refactorStringArg(args, refactorArgLang),
		Apply:    refactorApplyArg(args),
	})
}

// HandleImpact computes a read-only symbol blast radius.
func HandleImpact(ctx context.Context, server *Server, args map[string]any) (any, error) {
	symbol := refactorStringArg(args, refactorArgSymbol)
	if err := strutil.ErrorOnBlank(symbol, refactorErrSymbolRequired); err != nil {
		return nil, refactorElicit(err.Error(), refactorArgSymbol, "Symbol to analyze", "Registry")
	}
	root, err := resolveRefactorRoot(server, args)
	if err != nil {
		return nil, err
	}
	return refactor.DefaultRegistry().AnalyzeImpact(EnsureContext(ctx), refactor.ImpactRequest{
		Root:     root,
		Symbol:   symbol,
		DeclPath: refactorStringArg(args, refactorArgDeclPath),
		Language: refactorStringArg(args, refactorArgLang),
	})
}

// resolveRefactorRoot resolves the optional dir argument to an absolute path confined
// to the server's project root (rejecting traversal and symlink escapes).
func resolveRefactorRoot(server *Server, args map[string]any) (string, error) {
	projectRoot, err := filepath.Abs(resolveCoreToolProjectRoot(server))
	if err != nil {
		return "", err
	}
	dir := refactorStringArg(args, refactorArgDir)
	if strutil.IsBlank(dir) {
		return projectRoot, nil
	}
	rel, err := sanitizeCoreGrepPath(projectRoot, dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(projectRoot, rel), nil
}

func refactorStringArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

// refactorApplyArg is fail-safe: only an explicit boolean true enables writes.
func refactorApplyArg(args map[string]any) bool {
	v, ok := args[refactorArgApply].(bool)
	return ok && v
}

func refactorElicit(message, param, description, example string) error {
	return NewElicitationError(message, []ElicitationParam{
		ElicitParamWithExample(param, description, "string", true, example),
	})
}
