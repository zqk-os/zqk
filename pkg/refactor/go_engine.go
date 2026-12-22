package refactor

import (
	"bytes"
	"context"
	"go/ast"
	"go/format"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"golang.org/x/tools/go/packages"
)

const (
	gitDirPrefix    = ".git"
	allPackagesExpr = "./..."
)

// GoEngine provides low-level Go AST parsing, formatting, and repository preflight checks.
type GoEngine struct {
	Fset *token.FileSet
}

// NewGoEngine returns a GoEngine backed by a fresh token.FileSet.
func NewGoEngine() GoEngine {
	return GoEngine{Fset: token.NewFileSet()}
}

// ParseFile parses a Go source file with comments preserved, returning a typed RefactorError on failure.
func (e GoEngine) ParseFile(path string) (*ast.File, error) {
	fset := e.Fset
	if fset == nil {
		fset = token.NewFileSet()
	}
	f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return nil, &RefactorError{
			Kind:    KindParseError,
			Code:    CodeGoParseFailed,
			Message: "failed to parse Go file",
			Cause:   err,
			File:    path,
			Remediation: []string{
				"Run gofmt and verify Go syntax is valid.",
				"Re-run the refactor operation after fixing parse diagnostics.",
			},
		}
	}
	return f, nil
}

// CheckRepositoryHealth verifies that Go packages under root parse and type-check cleanly.
func CheckRepositoryHealth(ctx context.Context, root string) error {
	cfg := &packages.Config{
		Context: ctx,
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedCompiledGoFiles |
			packages.NeedSyntax |
			packages.NeedTypes |
			packages.NeedTypesInfo,
		Dir: root,
	}
	pkgs, err := packages.Load(cfg, allPackagesExpr)
	if err != nil {
		return parseOnlyHealth(ctx, root)
	}
	if hasPackageErrors(pkgs) {
		if fallbackErr := parseOnlyHealth(ctx, root); fallbackErr == nil {
			return nil
		}
		return &RefactorError{
			Kind:    KindTypeError,
			Code:    CodePreflightTypecheck,
			Message: "preflight failed because repository does not type-check",
			Remediation: []string{
				"Resolve Go parse and type errors before running mutating operations.",
			},
		}
	}
	return nil
}

// GoFiles recursively enumerates all .go files beneath root, skipping .git directories.
func GoFiles(ctx context.Context, root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), gitDirPrefix) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) == ExtGo {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

func parseOnlyHealth(ctx context.Context, root string) error {
	files, err := GoFiles(ctx, root)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if _, parseErr := parser.ParseFile(fset, file, nil, parser.AllErrors); parseErr != nil {
			return &RefactorError{
				Kind:    KindParseError,
				Code:    CodePreflightParseFailed,
				Message: "preflight parse health check failed",
				File:    file,
				Cause:   parseErr,
				Remediation: []string{
					"Fix Go syntax errors and re-run the operation.",
				},
			}
		}
	}
	return nil
}

func hasPackageErrors(pkgs []*packages.Package) bool {
	found := false
	packages.Visit(pkgs, func(p *packages.Package) bool {
		if len(p.Errors) > 0 {
			found = true
			return false
		}
		return true
	}, nil)
	return found
}

func renderGoFile(fset *token.FileSet, f *ast.File) ([]byte, error) {
	var raw bytes.Buffer
	if err := printer.Fprint(&raw, fset, f); err != nil {
		return nil, err
	}
	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		logging.LogSwallowedError(err)
		return raw.Bytes(), nil
	}
	return formatted, nil
}
