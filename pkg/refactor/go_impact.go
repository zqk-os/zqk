package refactor

import (
	"cmp"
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
	declLabelPrefix = "decl "
	refLabelPrefix  = "ref "
	callLabelPrefix = "call "
)

// AnalyzeImpact resolves a Go symbol's declaration and computes all type-checked references
// and call sites across packages under req.Root.
func (p *GoProvider) AnalyzeImpact(ctx context.Context, req ImpactRequest) (*ImpactResult, error) {
	if strutil.IsBlank(req.Symbol) {
		return nil, &RefactorError{
			Kind:    KindConflictError,
			Code:    CodeImpactSymbolRequired,
			Message: "impact analysis requires a non-blank symbol name",
			Remediation: []string{
				"Provide a symbol name to analyze.",
			},
		}
	}

	return withLoadedTypedPackages(ctx, req.Root, func(root string, fset *token.FileSet, pkgs []*packages.Package) (*ImpactResult, error) {

		targets := findImpactDeclarationObjects(fset, root, pkgs, req.Symbol, req.DeclPath)
		if len(targets) == 0 {
			return nil, &RefactorError{
				Kind:    KindAmbiguousMatch,
				Code:    CodeImpactNoDecl,
				Message: "could not find symbol declaration for impact analysis",
				Symbol:  req.Symbol,
				Remediation: []string{
					fmt.Sprintf("Use %s to find the declaration name and file path.", paths.CLIInvocation("grep --ast")),
				},
			}
		}
		if len(targets) > 1 {
			return nil, &RefactorError{
				Kind:     KindAmbiguousMatch,
				Code:     CodeImpactAmbiguous,
				Message:  "multiple declarations match impact symbol",
				Symbol:   req.Symbol,
				Evidence: fmt.Sprintf("matched declarations: %d", len(targets)),
				Remediation: []string{
					"Provide decl_path (--path) to disambiguate the declaration file.",
				},
			}
		}

		target := targets[0]
		decls := []Match{newImpactMatch(fset, root, target.Pos(), declLabelPrefix+req.Symbol)}
		var refs []Match
		var callSites []Match

		for _, pkg := range pkgs {
			for _, f := range pkg.Syntax {
				ast.Inspect(f, func(n ast.Node) bool {
					switch v := n.(type) {
					case *ast.Ident:
						if obj := pkg.TypesInfo.Uses[v]; obj != nil && sameTypeObject(obj, target) {
							refs = append(refs, newImpactMatch(fset, root, v.Pos(), refLabelPrefix+v.Name))
						}
					case *ast.CallExpr:
						if id := callTargetIdent(v.Fun); id != nil {
							if obj := pkg.TypesInfo.Uses[id]; obj != nil && sameTypeObject(obj, target) {
								callSites = append(callSites, newImpactMatch(fset, root, id.Pos(), callLabelPrefix+id.Name))
							}
						}
					}
					return true
				})
			}
		}

		sortMatches(refs)
		sortMatches(callSites)

		return &ImpactResult{
			Language:     LanguageGo,
			Symbol:       req.Symbol,
			Declarations: decls,
			References:   refs,
			CallSites:    callSites,
		}, nil
	})
}

func findImpactDeclarationObjects(fset *token.FileSet, root string, pkgs []*packages.Package, symbol, declPath string) []types.Object {
	var out []types.Object
	seen := make(map[types.Object]bool)
	cleanedDecl := filepath.Clean(declPath)
	hasDeclFilter := strutil.IsNonBlank(declPath) && cleanedDecl != dotPrefix

	for _, pkg := range pkgs {
		for id, obj := range pkg.TypesInfo.Defs {
			if obj == nil || id.Name != symbol || seen[obj] {
				continue
			}
			if hasDeclFilter {
				rel := filepath.Clean(relToRoot(root, fset.Position(obj.Pos()).Filename))
				if filepath.ToSlash(rel) != filepath.ToSlash(cleanedDecl) {
					continue
				}
			}
			seen[obj] = true
			out = append(out, obj)
		}
	}
	return out
}

func callTargetIdent(fun ast.Expr) *ast.Ident {
	switch expr := fun.(type) {
	case *ast.Ident:
		return expr
	case *ast.SelectorExpr:
		return expr.Sel
	}
	return nil
}

func newImpactMatch(fset *token.FileSet, root string, pos token.Pos, content string) Match {
	p := fset.Position(pos)
	rel := relToRoot(root, p.Filename)
	return Match{
		File:    filepath.ToSlash(rel),
		Line:    p.Line,
		Column:  p.Column,
		Content: content,
	}
}

func sortMatches(matches []Match) {
	slices.SortFunc(matches, func(a, b Match) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Column, b.Column); c != 0 {
			return c
		}
		return cmp.Compare(a.Content, b.Content)
	})
}
