package refactor

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"golang.org/x/tools/go/packages"
)

const (
	defaultDeclCandidateCap = 4
)

// GoProvider implements LanguageProvider for Go codebases using golang.org/x/tools/go/packages
// and go/types with zero CGO or external binary dependencies.
type GoProvider struct{}

// NewGoProvider constructs a GoProvider instance.
func NewGoProvider() *GoProvider {
	return &GoProvider{}
}

// Language returns the canonical language identifier ("go").
func (p *GoProvider) Language() string {
	return LanguageGo
}

// Extensions returns the file extensions supported by the Go provider.
func (p *GoProvider) Extensions() []string {
	return []string{ExtGo}
}

// PlanRename computes a deterministic, type-aware symbol rename across all packages in req.Root.
func (p *GoProvider) PlanRename(ctx context.Context, req RenameRequest) (*Plan, error) {
	if strutil.IsBlank(req.Symbol) || strutil.IsBlank(req.NewName) {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeRenameSymbolRequired,
			Message: "rename requires both source symbol and new_name",
			Remediation: []string{
				"Provide both symbol and new_name parameters.",
			},
		}
	}

	return withLoadedTypedPackages(ctx, req.Root, func(root string, fset *token.FileSet, pkgs []*packages.Package) (*Plan, error) {
		if hasPackageErrors(pkgs) {
			return nil, &RefactorError{
				Kind:    KindTypeError,
				Code:    CodeRenameTypecheckFailed,
				Message: "repository must type-check before type-aware rename can run",
				Remediation: []string{
					"Fix Go parse or type errors before running rename.",
				},
			}
		}

		target, err := selectRenameObject(fset, root, pkgs, req.Symbol, req.DeclFile, req.SymbolKind)
		if err != nil {
			return nil, err
		}

		fileChanged, changedFiles := rewriteTargetIdent(fset, pkgs, target, req.NewName)
		if len(changedFiles) == 0 {
			return nil, &RefactorError{
				Kind:    KindInternalInvariant,
				Code:    CodeRenameNoChanges,
				Message: "target symbol resolved but no writable occurrences found",
				Symbol:  req.Symbol,
				Remediation: []string{
					"Retry with a narrower declaration file via --decl-file.",
				},
			}
		}

		changes, buffers, err := renderRenamedFiles(fset, root, pkgs, fileChanged, changedFiles, req.Symbol, req.NewName)
		if err != nil {
			return nil, err
		}

		return &Plan{
			Language:  LanguageGo,
			Operation: OperationRename,
			Root:      root,
			DryRun:    true,
			Applied:   false,
			Changes:   changes,
			Buffers:   buffers,
		}, nil
	})
}

func rewriteTargetIdent(fset *token.FileSet, pkgs []*packages.Package, target types.Object, newName string) (map[string]bool, []string) {
	fileChanged := make(map[string]bool)
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if obj := pkg.TypesInfo.Defs[id]; obj != nil && sameTypeObject(obj, target) {
					id.Name = newName
					fileChanged[fset.Position(id.Pos()).Filename] = true
					return true
				}
				if obj := pkg.TypesInfo.Uses[id]; obj != nil && sameTypeObject(obj, target) {
					id.Name = newName
					fileChanged[fset.Position(id.Pos()).Filename] = true
				}
				return true
			})
		}
	}

	changedFiles := make([]string, 0, len(fileChanged))
	for f := range fileChanged {
		changedFiles = append(changedFiles, f)
	}
	slices.Sort(changedFiles)
	return fileChanged, changedFiles
}

func renderRenamedFiles(
	fset *token.FileSet,
	root string,
	pkgs []*packages.Package,
	fileChanged map[string]bool,
	changedFiles []string,
	oldName, newName string,
) ([]Change, map[string][]byte, error) {
	renderedByFile := make(map[string][]byte, len(changedFiles))
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			file := fset.Position(f.Pos()).Filename
			if !fileChanged[file] {
				continue
			}
			if _, done := renderedByFile[file]; done {
				continue
			}
			updated, renderErr := renderGoFile(fset, f)
			if renderErr != nil {
				return nil, nil, renderErr
			}
			renderedByFile[file] = updated
		}
	}

	changes := make([]Change, 0, len(changedFiles))
	buffers := make(map[string][]byte, len(changedFiles))
	for _, file := range changedFiles {
		updated, ok := renderedByFile[file]
		if !ok {
			continue
		}
		rel := relToRoot(root, file)
		changes = append(changes, Change{
			File:        filepath.ToSlash(rel),
			Kind:        OperationRename,
			Description: fmt.Sprintf("rename symbol %s -> %s", oldName, newName),
		})
		buffers[file] = updated
	}
	return changes, buffers, nil
}

func loadTypedPackages(ctx context.Context, root string, fset *token.FileSet) ([]*packages.Package, error) {
	cfg := &packages.Config{
		Context: ctx,
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedCompiledGoFiles |
			packages.NeedSyntax |
			packages.NeedTypes |
			packages.NeedTypesInfo,
		Dir:  root,
		Fset: fset,
	}
	return packages.Load(cfg, allPackagesExpr)
}

func selectRenameObject(fset *token.FileSet, root string, pkgs []*packages.Package, oldName, declFile, symbolKind string) (types.Object, error) {
	candidates := make([]types.Object, 0, defaultDeclCandidateCap)
	seen := make(map[types.Object]bool)
	cleanedDecl := filepath.Clean(declFile)
	hasDeclFilter := strutil.IsNonBlank(declFile) && cleanedDecl != dotPrefix
	kindFilter := normalizeLanguage(symbolKind)

	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				for _, id := range declarationIdents(n) {
					if id == nil || id.Name != oldName {
						continue
					}
					obj := pkg.TypesInfo.Defs[id]
					if obj == nil || seen[obj] {
						continue
					}
					if kindFilter != "" && symbolKindForObject(obj) != kindFilter {
						continue
					}
					if hasDeclFilter {
						rel := filepath.Clean(relToRoot(root, fset.Position(obj.Pos()).Filename))
						if filepath.ToSlash(rel) != filepath.ToSlash(cleanedDecl) {
							continue
						}
					}
					seen[obj] = true
					candidates = append(candidates, obj)
				}
				return true
			})
		}
	}

	if len(candidates) == 0 {
		return nil, &RefactorError{
			Kind:    KindAmbiguousMatch,
			Code:    CodeRenameNoMatch,
			Message: "no matching declaration found for rename operation",
			Symbol:  oldName,
			Remediation: []string{
				"Provide decl_file and/or symbol_kind to disambiguate.",
				fmt.Sprintf("Use %s to locate declaration file and symbol kind first.", paths.CLIInvocation("grep --ast")),
			},
		}
	}
	if len(candidates) > 1 {
		return nil, &RefactorError{
			Kind:     KindAmbiguousMatch,
			Code:     CodeRenameAmbiguous,
			Message:  "multiple declarations matched rename target",
			Symbol:   oldName,
			Evidence: fmt.Sprintf("matched declarations: %d", len(candidates)),
			Remediation: []string{
				"Set decl_file to the declaration file path.",
				"Set symbol_kind (function|method|type|var|const|field).",
			},
		}
	}
	return candidates[0], nil
}

func declarationIdents(n ast.Node) []*ast.Ident {
	switch v := n.(type) {
	case *ast.FuncDecl:
		return []*ast.Ident{v.Name}
	case *ast.TypeSpec:
		return []*ast.Ident{v.Name}
	case *ast.ValueSpec:
		return v.Names
	case *ast.Field:
		return v.Names
	}
	return nil
}

func symbolKindForObject(obj types.Object) string {
	switch v := obj.(type) {
	case *types.Func:
		if sig, ok := v.Type().(*types.Signature); ok {
			if sig.Recv() != nil {
				return SymbolKindMethod
			}
			return SymbolKindFunction
		}
	case *types.TypeName:
		return SymbolKindType
	case *types.Var:
		if v.IsField() {
			return SymbolKindField
		}
		return SymbolKindVar
	case *types.Const:
		return SymbolKindConst
	}
	return SymbolKindObject
}

func sameTypeObject(a, b types.Object) bool {
	return a == b
}

func relToRoot(root, file string) string {
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return file
	}
	return rel
}

func defaultRoot(root string) string {
	if strutil.IsBlank(root) {
		return dotPrefix
	}
	return root
}

func withLoadedTypedPackages[T any](ctx context.Context, requestedRoot string, fn func(root string, fset *token.FileSet, pkgs []*packages.Package) (T, error)) (T, error) {
	root := defaultRoot(requestedRoot)
	fset := token.NewFileSet()
	pkgs, err := loadTypedPackages(ctx, root, fset)
	if err != nil {
		var zero T
		return zero, err
	}
	return fn(root, fset, pkgs)
}
