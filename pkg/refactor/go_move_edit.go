package refactor

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	newlineSuffix = "\n"
)

// PlanMove plans moving a top-level Go declaration from req.FromFile to req.ToFile within the same package.
func (p *GoProvider) PlanMove(ctx context.Context, req MoveRequest) (*Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, &RefactorError{
			Kind:    KindTimeoutError,
			Code:    CodeUnclassified,
			Message: "move planning cancelled",
			Cause:   err,
		}
	}
	if strutil.IsBlank(req.Symbol) || strutil.IsBlank(req.FromFile) || strutil.IsBlank(req.ToFile) {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeMoveFilesRequired,
			Message: "move operation requires symbol, from_file, and to_file",
			Remediation: []string{
				"Provide symbol, from_file, and to_file parameters.",
			},
		}
	}

	root := defaultRoot(req.Root)
	srcPath, srcRel, err := resolveContainedPath(root, req.FromFile)
	if err != nil {
		return nil, err
	}
	dstPath, dstRel, err := resolveContainedPath(root, req.ToFile)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	srcAST, dstAST, err := parseAndValidateMoveTargets(fset, srcPath, srcRel, dstPath, dstRel, req.Symbol)
	if err != nil {
		return nil, err
	}

	moved, filtered := extractDeclaration(srcAST.Decls, req.Symbol)
	if moved == nil {
		return nil, &RefactorError{
			Kind:    KindAmbiguousMatch,
			Code:    CodeMoveSymbolNotFound,
			Message: "symbol not found in source file",
			Symbol:  req.Symbol,
			File:    srcRel,
			Remediation: []string{
				"Verify symbol and from_file pairing.",
				fmt.Sprintf("Use %s to locate the declaration file.", paths.CLIInvocation("grep --ast")),
			},
		}
	}

	srcAST.Decls = filtered
	dstAST.Decls = append(dstAST.Decls, moved)

	srcOut, err := renderGoFile(fset, srcAST)
	if err != nil {
		return nil, err
	}
	dstOut, err := renderGoFile(fset, dstAST)
	if err != nil {
		return nil, err
	}

	changes := []Change{
		{File: srcRel, Kind: OperationMove, Description: fmt.Sprintf("remove %s from %s", req.Symbol, srcRel)},
		{File: dstRel, Kind: OperationMove, Description: fmt.Sprintf("append %s to %s", req.Symbol, dstRel)},
	}
	return &Plan{
		Language:  LanguageGo,
		Operation: OperationMove,
		Root:      root,
		DryRun:    true,
		Applied:   false,
		Changes:   changes,
		Buffers: map[string][]byte{
			srcPath: srcOut,
			dstPath: dstOut,
		},
	}, nil
}

func parseAndValidateMoveTargets(
	fset *token.FileSet,
	srcPath, srcRel, dstPath, dstRel, symbol string,
) (*ast.File, *ast.File, error) {
	srcAST, err := parser.ParseFile(fset, srcPath, nil, parser.ParseComments)
	if err != nil {
		return nil, nil, &RefactorError{
			Kind:    KindParseError,
			Code:    CodeGoParseFailed,
			Message: "failed to parse source file for move",
			File:    srcRel,
			Cause:   err,
		}
	}
	dstAST, err := parser.ParseFile(fset, dstPath, nil, parser.ParseComments)
	if err != nil {
		return nil, nil, &RefactorError{
			Kind:    KindParseError,
			Code:    CodeGoParseFailed,
			Message: "failed to parse destination file for move",
			File:    dstRel,
			Cause:   err,
		}
	}
	if srcAST.Name.Name != dstAST.Name.Name {
		return nil, nil, &RefactorError{
			Kind:    KindUnsafeMove,
			Code:    CodeMovePackageMismatch,
			Message: "moving declarations across package boundaries is not supported",
			Remediation: []string{
				"Move symbol between files within the same Go package.",
			},
		}
	}
	for _, d := range dstAST.Decls {
		if declHasName(d, symbol) {
			return nil, nil, &RefactorError{
				Kind:    KindConflictError,
				Code:    CodeMoveDestConflict,
				Message: "destination file already contains declaration with same symbol",
				Symbol:  symbol,
				File:    dstRel,
				Remediation: []string{
					"Choose a different destination file or rename the conflicting symbol first.",
				},
			}
		}
	}
	return srcAST, dstAST, nil
}

func extractDeclaration(decls []ast.Decl, symbol string) (ast.Decl, []ast.Decl) {
	var moved ast.Decl
	filtered := make([]ast.Decl, 0, len(decls))
	for _, d := range decls {
		if moved == nil && declHasName(d, symbol) {
			moved = d
			continue
		}
		filtered = append(filtered, d)
	}
	return moved, filtered
}

// PlanEdit plans structured replace/append edits across one or more contained files.
func (p *GoProvider) PlanEdit(ctx context.Context, req EditRequest) (*Plan, error) {
	return planStructuredEdits(LanguageGo, ctx, req)
}

func planStructuredEdits(language string, ctx context.Context, req EditRequest) (*Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, &RefactorError{
			Kind:    KindTimeoutError,
			Code:    CodeUnclassified,
			Message: "edit planning cancelled",
			Cause:   err,
		}
	}
	if len(req.Edits) == 0 {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeEditEmpty,
			Message: "edit operation requires at least one edit instruction",
			Remediation: []string{
				"Provide at least one edit instruction with file, action, and target/template.",
			},
		}
	}

	root := defaultRoot(req.Root)
	changes := make([]Change, 0, len(req.Edits))
	buffers := make(map[string][]byte, len(req.Edits))

	for _, edit := range req.Edits {
		absPath, relPath, err := resolveContainedPath(root, edit.File)
		if err != nil {
			return nil, err
		}

		var content string
		if existing, ok := buffers[absPath]; ok {
			content = string(existing)
		} else {
			raw, readErr := fileutil.ReadFile(absPath)
			if readErr != nil {
				return nil, &RefactorError{
					Kind:    KindIOError,
					Code:    CodeUnclassified,
					Message: "failed to read target file for edit",
					File:    relPath,
					Cause:   readErr,
				}
			}
			content = string(raw)
		}

		switch edit.Action {
		case EditActionReplace:
			if !strings.Contains(content, edit.Target) {
				return nil, &RefactorError{
					Kind:     KindAmbiguousMatch,
					Code:     CodeEditTargetNotFound,
					Message:  "replace target not found in file",
					File:     relPath,
					Evidence: edit.Target,
					Remediation: []string{
						"Verify target text exactly matches file contents.",
					},
				}
			}
			content = strings.Replace(content, edit.Target, edit.Template, 1)
		case EditActionAppend:
			if !strings.HasSuffix(content, newlineSuffix) {
				content += newlineSuffix
			}
			content += edit.Template + newlineSuffix
		default:
			return nil, &RefactorError{
				Kind:     KindConflictError,
				Code:     CodeEditActionUnsupported,
				Message:  "unsupported edit action",
				Evidence: string(edit.Action),
				Remediation: []string{
					"Use one of: replace, append.",
				},
			}
		}

		changes = append(changes, Change{
			File:        relPath,
			Kind:        OperationEdit,
			Description: fmt.Sprintf("apply edit action %s", edit.Action),
		})
		buffers[absPath] = []byte(content)
	}

	return &Plan{
		Language:  language,
		Operation: OperationEdit,
		Root:      root,
		DryRun:    true,
		Applied:   false,
		Changes:   changes,
		Buffers:   buffers,
	}, nil
}

func declHasName(d ast.Decl, symbol string) bool {
	switch v := d.(type) {
	case *ast.FuncDecl:
		return v.Name.Name == symbol
	case *ast.GenDecl:
		for _, s := range v.Specs {
			switch ts := s.(type) {
			case *ast.TypeSpec:
				if ts.Name.Name == symbol {
					return true
				}
			case *ast.ValueSpec:
				for _, n := range ts.Names {
					if n.Name == symbol {
						return true
					}
				}
			}
		}
	}
	return false
}
