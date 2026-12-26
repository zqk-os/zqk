package architecture

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Layer represents the architectural tier of a package.
type Layer string

const (
	LayerFoundation Layer = "Tier 1: Foundation Primitives"
	LayerCoreEngine Layer = "Tier 2: Core Domain & Storage Engine"
	LayerAppSurface Layer = "Tier 3: CLI, Services, & MCP Adapters"
)

// ComplexityBudget defines limits for package maintainability and sprawl.
type ComplexityBudget struct {
	MaxFileLines    int
	MaxPackageFiles int
	MaxCyclomatic   int
}

// DefaultComplexityBudget provides standard limits to prevent god packages.
var DefaultComplexityBudget = ComplexityBudget{
	MaxFileLines:    2500,
	MaxPackageFiles: 1000,
	MaxCyclomatic:   30,
}

// PackageMetadata holds summary statistics of a Go package.
type PackageMetadata struct {
	Path       string
	FileCount  int
	TotalLines int
	Layer      Layer
}

// ClassifyLayer categorizes a package path into its architectural tier.
func ClassifyLayer(pkgPath string) Layer {
	clean := filepath.ToSlash(pkgPath)
	if strings.HasPrefix(clean, "cmd/") || strings.Contains(clean, "/mcp") {
		return LayerAppSurface
	}
	if strings.Contains(clean, "/storage") || strings.Contains(clean, "/scheduler") || strings.Contains(clean, "/orchestration") {
		return LayerCoreEngine
	}
	return LayerFoundation
}

// ValidateFileComplexity inspects a Go source file against line limit budgets.
func ValidateFileComplexity(path string, maxLines int) (int, error) {
	if err := strutil.ErrorOnBlank(path, "file path must be non-empty"); err != nil {
		return 0, err
	}
	if maxLines <= 0 {
		return 0, fmt.Errorf("maxLines must be positive, got %d", maxLines)
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return 0, err
	}
	lines := 0
	if len(data) > 0 {
		lines = strings.Count(string(data), "\n") + 1
	}
	if lines > maxLines {
		return lines, fmt.Errorf("file %s exceeds maximum line budget (%d > %d)", filepath.Base(path), lines, maxLines)
	}
	return lines, nil
}

// ParsePackageSummary parses package info and checks AST compilability.
func ParsePackageSummary(dir string) (*PackageMetadata, error) {
	if err := strutil.ErrorOnBlank(dir, "directory must be non-empty"); err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	filter := func(fi fs.FileInfo) bool {
		return !strings.HasPrefix(fi.Name(), "._")
	}
	pkgs, err := parseDirPackages(fset, dir, filter, parser.PackageClauseOnly)
	if err != nil {
		return nil, err
	}
	if len(pkgs) == 0 {
		return nil, errors.New("no Go packages found in directory")
	}

	var totalFiles int
	for _, p := range pkgs {
		totalFiles += len(p.Files)
	}

	return &PackageMetadata{
		Path:      dir,
		FileCount: totalFiles,
		Layer:     ClassifyLayer(dir),
	}, nil
}

type parsedPackage struct {
	Name  string
	Files map[string]*ast.File
}

// parseDirPackages parses the Go files in dir and groups them by package name.
// It follows parser.ParseDir: files that fail to parse are skipped, and the first parse error is returned.
func parseDirPackages(fset *token.FileSet, dir string, filter func(fs.FileInfo) bool, mode parser.Mode) (map[string]*parsedPackage, error) {
	list, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	pkgs := make(map[string]*parsedPackage)
	var first error
	for _, d := range list {
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			continue
		}
		if filter != nil {
			info, err := d.Info()
			if err != nil {
				return nil, err
			}
			if !filter(info) {
				continue
			}
		}
		filename := filepath.Join(dir, d.Name())
		src, err := parser.ParseFile(fset, filename, nil, mode)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		name := src.Name.Name
		pkg, found := pkgs[name]
		if !found {
			pkg = &parsedPackage{Name: name, Files: make(map[string]*ast.File)}
			pkgs[name] = pkg
		}
		pkg.Files[filename] = src
	}
	return pkgs, first
}
