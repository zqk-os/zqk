package policy

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// StorageBoundariesGate validates import boundaries within pkg/storage.
type StorageBoundariesGate struct{}

func (g *StorageBoundariesGate) Name() string {
	return "storage-boundaries"
}

func (g *StorageBoundariesGate) Description() string {
	return "Validates storage package layer isolation and prevents circular or upward storage imports"
}

func (g *StorageBoundariesGate) Run(ctx context.Context, opts RunOptions) (*Result, error) {
	root, err := ResolveProjectRoot(opts)
	if err != nil {
		return nil, err
	}

	storageDir := filepath.Join(root, "pkg", "storage")
	if _, err := fileutil.Stat(storageDir); fileutil.IsNotExist(err) {
		return &Result{
			GateName: g.Name(),
			Passed:   true,
			Message:  "pkg/storage does not exist, skipping check",
		}, nil
	}

	var violations []string
	fset := token.NewFileSet()

	err = filepath.WalkDir(storageDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			logging.LogSwallowedError(relErr)
			return nil
		}

		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 4 {
			return nil
		}

		imports, parseErr := parseFileImports(fset, path)
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
			return nil
		}

		violations = append(violations, checkStorageImportBoundaries(rel, parts[2], imports)...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk pkg/storage: %w", err)
	}

	if len(violations) > 0 {
		return &Result{
			GateName:   g.Name(),
			Passed:     false,
			Message:    fmt.Sprintf("Detected %d storage boundary violation(s)", len(violations)),
			Violations: violations,
		}, nil
	}

	return &Result{
		GateName: g.Name(),
		Passed:   true,
		Message:  "All storage package boundary rules respected",
	}, nil
}

func parseFileImports(fset *token.FileSet, filePath string) ([]string, error) {
	node, err := parser.ParseFile(fset, filePath, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var imports []string
	for _, imp := range node.Imports {
		if imp.Path != nil {
			imports = append(imports, strings.Trim(imp.Path.Value, `"`))
		}
	}
	return imports, nil
}

func checkStorageImportBoundaries(rel, subpkg string, imports []string) []string {
	var violations []string
	for _, imp := range imports {
		// Rule 1: Subpackages in pkg/storage/* must never import root pkg/storage (except cas, crud, migration allowlisted during refactor)
		if imp == "github.com/zqk-os/zqk/pkg/storage" && subpkg != "cas" && subpkg != "crud" && subpkg != "migration" {
			violations = append(violations, fmt.Sprintf("%s imports root pkg/storage (subpackages must use interfaces or lower layers)", rel))
		}

		switch subpkg {
		case "wal":
			// Rule 3: pkg/storage/wal must not import higher-level engines (file, graph, cache)
			if strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/file") ||
				strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/graph") ||
				strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/cache") {
				violations = append(violations, fmt.Sprintf("%s (wal) imports sibling/higher engine %s", rel, imp))
			}
		case "file":
			// Rule 4: Engine isolation: file, graph, cache must not import each other
			if strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/graph") ||
				strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/cache") {
				violations = append(violations, fmt.Sprintf("%s (file) imports sibling engine %s", rel, imp))
			}
		case "graph":
			if strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/file") ||
				strings.HasPrefix(imp, "github.com/zqk-os/zqk/pkg/storage/cache") {
				violations = append(violations, fmt.Sprintf("%s (graph) imports sibling engine %s", rel, imp))
			}
		}
	}
	return violations
}
