package testdiscovery

import (
	"context"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ImpactOptions configures diff-scoped impacted test package resolution.
type ImpactOptions struct {
	ProjectRoot  string
	ChangedFiles []string
	// FailOpen expands to all discovered test packages when impact cannot be
	// proven safely (config changes, unparseable seeds). Defaults to true.
	FailOpen *bool
}

// ImpactResult is the reverse-dependency closure of test packages affected by a diff.
type ImpactResult struct {
	ImpactedPackages []string
	SeedPackages     []string
	ExpandedFailOpen bool
	FailOpenReason   string
}

// PackageDAG is a directed import graph over local project packages.
type PackageDAG struct {
	forward      map[string]map[string]struct{}
	reverse      map[string]map[string]struct{}
	testPackages map[string]struct{}
	modulePath   string
}

var (
	pyImportRegex   = regexp.MustCompile(`(?m)^\s*(?:from\s+([\w.]+)\s+import|import\s+([\w.]+))`)
	tsImportRegex   = regexp.MustCompile(`(?m)(?:import\s+(?:type\s+)?(?:\{[^}]*\}|[\w*$]+(?:\s*,\s*\{[^}]*\})?)\s+from\s+|export\s+.*?from\s+|require\s*\(\s*)['"]([^'"]+)['"]`)
	rustUseRegex    = regexp.MustCompile(`(?m)^\s*use\s+crate::([a-zA-Z0-9_]+)`)
	rustModRegex    = regexp.MustCompile(`(?m)^\s*(?:pub\s+)?mod\s+([a-zA-Z0-9_]+)\s*;`)
	goModPathRegex  = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	failOpenConfigs = map[string]struct{}{
		"go.mod":            {},
		"go.sum":            {},
		"Cargo.toml":        {},
		"Cargo.lock":        {},
		"package.json":      {},
		"package-lock.json": {},
		"pnpm-lock.yaml":    {},
		"yarn.lock":         {},
		"pyproject.toml":    {},
		"Pipfile":           {},
		"Pipfile.lock":      {},
		"requirements.txt":  {},
		"poetry.lock":       {},
	}
)

func failOpenEnabled(opts ImpactOptions) bool {
	if opts.FailOpen == nil {
		return true
	}
	return *opts.FailOpen
}

// BuildPackageDAG walks the project and builds a local import DAG with test-package annotations.
func BuildPackageDAG(ctx context.Context, projectRoot string) (*PackageDAG, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := resolveImpactRoot(projectRoot)
	if err != nil {
		return nil, err
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		canonicalRoot = root
	}

	dag := &PackageDAG{
		forward:      make(map[string]map[string]struct{}),
		reverse:      make(map[string]map[string]struct{}),
		testPackages: make(map[string]struct{}),
		modulePath:   readGoModulePath(root),
	}

	ignoreDirs := map[string]bool{
		".git":               true,
		"node_modules":       true,
		"vendor":             true,
		paths.ProjectDataDir: true,
		"dist":               true,
		"build":              true,
		"target":             true,
	}

	err = filepath.Walk(root, func(path string, info fileutil.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		canonicalPath, evalErr := filepath.EvalSymlinks(path)
		if evalErr != nil || !isPathWithinRoot(canonicalPath, canonicalRoot) {
			if info != nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := info.Name()
		if info.IsDir() {
			if ignoreDirs[name] || (strings.HasPrefix(name, ".") && name != ".") {
				return filepath.SkipDir
			}
			return nil
		}

		relPath, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		relPath = filepath.ToSlash(relPath)
		pkgID := packageIDForFile(relPath)
		if pkgID == "" {
			return nil
		}

		if isTestSourcePath(relPath) {
			dag.testPackages[pkgID] = struct{}{}
		}

		content, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return nil
		}

		imports, parseOK := extractLocalImports(relPath, content, dag.modulePath, root)
		if !parseOK {
			// Skip edges from unreadable dependents; seed fail-open is handled separately.
			return nil
		}
		for _, imp := range imports {
			dag.addEdge(pkgID, imp)
		}
		return nil
	})
	if err != nil {
		return nil, errfmt.Newf("failed walking project for package DAG").Wrap(err)
	}
	return dag, nil
}

func (g *PackageDAG) addEdge(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	if g.forward[from] == nil {
		g.forward[from] = make(map[string]struct{})
	}
	if g.reverse[to] == nil {
		g.reverse[to] = make(map[string]struct{})
	}
	g.forward[from][to] = struct{}{}
	g.reverse[to][from] = struct{}{}
}

// TransitiveImporters returns the seed packages plus all local reverse-importers (cycle-safe).
func (g *PackageDAG) TransitiveImporters(seeds []string) []string {
	seen := make(map[string]struct{})
	queue := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		seed = filepath.ToSlash(strings.TrimSpace(seed))
		if seed == "" || seed == "." {
			continue
		}
		if _, ok := seen[seed]; ok {
			continue
		}
		seen[seed] = struct{}{}
		queue = append(queue, seed)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for importer := range g.reverse[cur] {
			if _, ok := seen[importer]; ok {
				continue
			}
			seen[importer] = struct{}{}
			queue = append(queue, importer)
		}
	}
	out := make([]string, 0, len(seen))
	for pkg := range seen {
		out = append(out, pkg)
	}
	slices.Sort(out)
	return out
}

// TestPackages returns sorted package IDs that contain test sources.
func (g *PackageDAG) TestPackages() []string {
	out := make([]string, 0, len(g.testPackages))
	for pkg := range g.testPackages {
		out = append(out, pkg)
	}
	slices.Sort(out)
	return out
}

// ResolveImpactedTestPackages maps changed files through the local import DAG to
// transitive impacted packages that contain tests. Fail-open expands to all test
// packages for cross-cutting config changes or unparseable seed sources.
func ResolveImpactedTestPackages(ctx context.Context, opts ImpactOptions) (*ImpactResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := resolveImpactRoot(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}

	result := &ImpactResult{}
	changed := normalizeChangedFiles(root, opts.ChangedFiles)
	if len(changed) == 0 {
		result.ImpactedPackages = nil
		result.SeedPackages = nil
		return result, nil
	}

	dag, err := BuildPackageDAG(ctx, root)
	if err != nil {
		return nil, err
	}

	if reason, hit := failOpenConfigReason(changed); hit && failOpenEnabled(opts) {
		result.ExpandedFailOpen = true
		result.FailOpenReason = reason
		result.SeedPackages = seedPackagesFromFiles(changed)
		result.ImpactedPackages = dag.TestPackages()
		return result, nil
	}

	if reason, hit := unparseableSeedReason(root, changed); hit && failOpenEnabled(opts) {
		result.ExpandedFailOpen = true
		result.FailOpenReason = reason
		result.SeedPackages = seedPackagesFromFiles(changed)
		result.ImpactedPackages = dag.TestPackages()
		return result, nil
	}

	seeds := seedPackagesFromFiles(changed)
	result.SeedPackages = append([]string{}, seeds...)
	slices.Sort(result.SeedPackages)

	closure := dag.TransitiveImporters(seeds)
	impacted := make([]string, 0, len(closure))
	for _, pkg := range closure {
		if _, ok := dag.testPackages[pkg]; ok {
			impacted = append(impacted, pkg)
		}
	}
	slices.Sort(impacted)
	result.ImpactedPackages = impacted
	return result, nil
}

func resolveImpactRoot(projectRoot string) (string, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		wd, err := fileutil.Getwd()
		if err != nil {
			return "", errfmt.Newf("failed to determine project root").Wrap(err)
		}
		root = wd
	}
	return filepath.Clean(root), nil
}

func normalizeChangedFiles(root string, files []string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(files))
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		rel := f
		if filepath.IsAbs(f) {
			r, err := filepath.Rel(root, f)
			if err != nil {
				continue
			}
			rel = r
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		if _, ok := seen[rel]; ok {
			continue
		}
		seen[rel] = struct{}{}
		out = append(out, rel)
	}
	slices.Sort(out)
	return out
}

func seedPackagesFromFiles(files []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, f := range files {
		pkg := packageIDForFile(f)
		if pkg == "" {
			continue
		}
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	slices.Sort(out)
	return out
}

func packageIDForFile(relPath string) string {
	relPath = filepath.ToSlash(relPath)
	dir := filepath.ToSlash(filepath.Dir(relPath))
	if dir == "." || dir == "" {
		return ""
	}
	return dir
}

func failOpenConfigReason(files []string) (string, bool) {
	for _, f := range files {
		base := filepath.Base(f)
		if _, ok := failOpenConfigs[base]; ok {
			return "cross-cutting config change: " + base, true
		}
	}
	return "", false
}

func unparseableSeedReason(root string, files []string) (string, bool) {
	for _, rel := range files {
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		content, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "unreadable changed file: " + rel, true
		}
		fset := token.NewFileSet()
		// Full parse (not ImportsOnly) so body-level syntax errors fail open.
		if _, err := parser.ParseFile(fset, filepath.Base(rel), content, 0); err != nil {
			return "unparseable changed Go file: " + rel, true
		}
	}
	return "", false
}

func readGoModulePath(root string) string {
	content, err := fileutil.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	m := goModPathRegex.FindSubmatch(content)
	if len(m) < 2 {
		return ""
	}
	return string(m[1])
}

func isTestSourcePath(relPath string) bool {
	base := filepath.Base(relPath)
	switch {
	case strings.HasSuffix(relPath, "_test.go"):
		return true
	case strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"):
		return true
	case strings.HasSuffix(base, "_test.py"):
		return true
	case strings.HasSuffix(relPath, ".test.ts"), strings.HasSuffix(relPath, ".spec.ts"),
		strings.HasSuffix(relPath, ".test.tsx"), strings.HasSuffix(relPath, ".spec.tsx"),
		strings.HasSuffix(relPath, ".test.js"), strings.HasSuffix(relPath, ".spec.js"):
		return true
	case strings.HasSuffix(relPath, ".rs"):
		// Rust tests may live in the same package directory as sources; treat any .rs dir
		// that later proves to contain #[test] as a test package via discoverer walk.
		// For DAG annotation we conservatively mark *_test.rs and tests/ paths.
		return strings.Contains(relPath, "/tests/") || strings.HasSuffix(base, "_test.rs")
	default:
		return false
	}
}

func extractLocalImports(relPath string, content []byte, modulePath, root string) ([]string, bool) {
	switch {
	case strings.HasSuffix(relPath, ".go"):
		return extractGoLocalImports(relPath, content, modulePath)
	case strings.HasSuffix(relPath, ".py"):
		return extractPythonLocalImports(relPath, content, root), true
	case strings.HasSuffix(relPath, ".ts"), strings.HasSuffix(relPath, ".tsx"),
		strings.HasSuffix(relPath, ".js"), strings.HasSuffix(relPath, ".jsx"):
		return extractTSLocalImports(relPath, content, root), true
	case strings.HasSuffix(relPath, ".rs"):
		return extractRustLocalImports(relPath, content, root), true
	default:
		return nil, true
	}
}

func extractGoLocalImports(relPath string, content []byte, modulePath string) ([]string, bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Base(relPath), content, parser.ImportsOnly)
	if err != nil {
		return nil, false
	}
	if modulePath == "" {
		return nil, true
	}
	prefix := modulePath + "/"
	var out []string
	seen := make(map[string]struct{})
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path != modulePath && !strings.HasPrefix(path, prefix) {
			continue
		}
		pkg := strings.TrimPrefix(path, modulePath+"/")
		if path == modulePath {
			continue
		}
		pkg = filepath.ToSlash(pkg)
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	return out, true
}

func extractPythonLocalImports(relPath string, content []byte, root string) []string {
	matches := pyImportRegex.FindAllSubmatch(content, -1)
	var out []string
	seen := make(map[string]struct{})
	for _, m := range matches {
		mod := string(m[1])
		if mod == "" {
			mod = string(m[2])
		}
		mod = strings.TrimSpace(mod)
		if mod == "" || strings.HasPrefix(mod, ".") {
			// Relative imports: from .x / from ..y — resolve against file dir.
			continue
		}
		pkg := filepath.ToSlash(strings.ReplaceAll(mod, ".", "/"))
		if !localPathExists(root, pkg) && !localPathExists(root, pkg+".py") {
			continue
		}
		if strings.HasSuffix(pkg, ".py") {
			pkg = packageIDForFile(pkg)
		}
		if pkg == "" {
			continue
		}
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	// Relative imports: from .foo import / from ..bar import
	relImport := regexp.MustCompile(`(?m)^\s*from\s+(\.+)([\w.]*)\s+import`)
	fileDir := filepath.ToSlash(filepath.Dir(relPath))
	for _, m := range relImport.FindAllSubmatch(content, -1) {
		dots := len(m[1])
		rest := string(m[2])
		base := fileDir
		for i := 0; i < dots-1; i++ {
			base = filepath.ToSlash(filepath.Dir(base))
			if base == "." {
				base = ""
			}
		}
		pkg := base
		if rest != "" {
			restPath := filepath.ToSlash(strings.ReplaceAll(rest, ".", "/"))
			if pkg == "" {
				pkg = restPath
			} else {
				pkg = filepath.ToSlash(filepath.Join(pkg, restPath))
			}
		}
		if pkg == "" || pkg == "." {
			continue
		}
		if !localPathExists(root, pkg) && !localPathExists(root, pkg+".py") {
			continue
		}
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	return out
}

func extractTSLocalImports(relPath string, content []byte, root string) []string {
	fileDir := filepath.ToSlash(filepath.Dir(relPath))
	matches := tsImportRegex.FindAllSubmatch(content, -1)
	var out []string
	seen := make(map[string]struct{})
	for _, m := range matches {
		spec := string(m[1])
		if !strings.HasPrefix(spec, ".") {
			continue
		}
		joined := filepath.ToSlash(filepath.Clean(filepath.Join(fileDir, spec)))
		pkg := resolveTSImportPackage(root, joined)
		if pkg == "" {
			continue
		}
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	return out
}

func resolveTSImportPackage(root, joined string) string {
	candidates := []string{
		joined,
		joined + ".ts",
		joined + ".tsx",
		joined + ".js",
		joined + ".jsx",
		filepath.ToSlash(filepath.Join(joined, "index.ts")),
		filepath.ToSlash(filepath.Join(joined, "index.js")),
	}
	for _, c := range candidates {
		if localPathExists(root, c) {
			if strings.HasSuffix(c, ".ts") || strings.HasSuffix(c, ".tsx") ||
				strings.HasSuffix(c, ".js") || strings.HasSuffix(c, ".jsx") {
				return packageIDForFile(c)
			}
			return filepath.ToSlash(c)
		}
	}
	return ""
}

func extractRustLocalImports(relPath string, content []byte, root string) []string {
	crateRoot := rustCrateRoot(relPath)
	var out []string
	seen := make(map[string]struct{})
	add := func(mod string) {
		if mod == "" {
			return
		}
		pkg := filepath.ToSlash(filepath.Join(crateRoot, mod))
		if !localPathExists(root, pkg) && !localPathExists(root, pkg+".rs") {
			// mod foo may live under src/foo/mod.rs or src/foo.rs relative to crate.
			alt := filepath.ToSlash(filepath.Join(crateRoot, "src", mod))
			if localPathExists(root, alt) || localPathExists(root, alt+".rs") {
				pkg = alt
			} else {
				return
			}
		}
		if _, ok := seen[pkg]; ok {
			return
		}
		seen[pkg] = struct{}{}
		out = append(out, pkg)
	}
	for _, m := range rustUseRegex.FindAllSubmatch(content, -1) {
		add(string(m[1]))
	}
	for _, m := range rustModRegex.FindAllSubmatch(content, -1) {
		add(string(m[1]))
	}
	return out
}

func rustCrateRoot(relPath string) string {
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	for i, p := range parts {
		if p == "src" && i > 0 {
			return strings.Join(parts[:i], "/")
		}
	}
	return filepath.ToSlash(filepath.Dir(relPath))
}

func localPathExists(root, rel string) bool {
	if rel == "" || rel == "." {
		return false
	}
	_, err := fileutil.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}
