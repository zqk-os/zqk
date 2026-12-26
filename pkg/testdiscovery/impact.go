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
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DefaultFailOpenPackage is the fail-closed-safe suite pattern used when impact
// cannot be proven (missing git history, empty resolver output, etc.).
const DefaultFailOpenPackage = "./..."

// ImpactOptions configures diff-scoped impacted test package resolution.
type ImpactOptions struct {
	ProjectRoot  string
	ChangedFiles []string
	// FailOpen expands to all discovered test packages when impact cannot be
	// proven safely (config changes, unparseable seeds). Defaults to true.
	FailOpen *bool
}

// ImpactRequest is the composition boundary used by CLI / testrunner callers.
type ImpactRequest struct {
	ProjectRoot  string
	DiffRef      string
	ChangedFiles []string
	FailOpen     *bool
}

// ImpactResult is the reverse-dependency closure of test packages affected by a diff.
type ImpactResult struct {
	Packages     []string `json:"packages"`
	SeedPackages []string `json:"seed_packages,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	FailOpen     bool     `json:"fail_open"`
	Reason       string   `json:"reason,omitempty"`

	// ImpactedPackages mirrors Packages for older call sites / tests.
	ImpactedPackages []string `json:"impacted_packages,omitempty"`
	// ExpandedFailOpen mirrors FailOpen.
	ExpandedFailOpen bool `json:"expanded_fail_open,omitempty"`
	// FailOpenReason mirrors Reason.
	FailOpenReason string `json:"fail_open_reason,omitempty"`
}

// ImpactResolver maps a diff (or explicit changed-file set) to impacted test packages.
type ImpactResolver interface {
	Resolve(ctx context.Context, req ImpactRequest) (ImpactResult, error)
}

// DAGImpactResolver builds a local Go/polyglot import DAG and selects transitive
// reverse-importers that contain tests.
type DAGImpactResolver struct{}

// DefaultImpactResolver is the production package-DAG impact mapper.
var DefaultImpactResolver ImpactResolver = DAGImpactResolver{}

// FailOpenImpactResolver is a baseline mapper: direct file→package mapping with
// ./... fail-open when the changed-file set cannot be established.
type FailOpenImpactResolver struct{}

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

func ensureImpactContext(ctx context.Context, projectRoot string) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := resolveImpactRoot(projectRoot)
	if err != nil {
		return ctx, "", err
	}
	return ctx, root, nil
}

// resolveRequestChangedFiles returns explicit ChangedFiles or resolves DiffRef via git.
// When the changed-file set cannot be established, ok=false and fail carries the fail-open result.
func resolveRequestChangedFiles(ctx context.Context, root string, req ImpactRequest) (changed []string, fail ImpactResult, ok bool) {
	changed = append([]string{}, req.ChangedFiles...)
	if len(changed) > 0 {
		return changed, ImpactResult{}, true
	}
	if strings.TrimSpace(req.DiffRef) == "" {
		return nil, failOpenResult(nil, "missing diff ref and changed files"), false
	}
	files, diffErr := ChangedFilesFromDiff(ctx, root, req.DiffRef)
	if diffErr != nil {
		return nil, failOpenResult(nil, "git diff failed: "+diffErr.Error()), false
	}
	if len(files) == 0 {
		return nil, failOpenResult(nil, "empty or unavailable changed-file set; failing open"), false
	}
	return files, ImpactResult{}, true
}

func applyFailOpenAllTests(result *ImpactResult, dag *PackageDAG, changed []string, reason string) {
	pkgs := dag.TestPackages()
	result.FailOpen = true
	result.ExpandedFailOpen = true
	result.Reason = reason
	result.FailOpenReason = reason
	result.SeedPackages = seedPackagesFromFiles(changed)
	result.Packages = append([]string{}, pkgs...)
	result.ImpactedPackages = append([]string{}, pkgs...)
}

// BuildPackageDAG walks the project and builds a local import DAG with test-package annotations.
func BuildPackageDAG(ctx context.Context, projectRoot string) (*PackageDAG, error) {
	ctx, root, err := ensureImpactContext(ctx, projectRoot)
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
			logging.LogSwallowedError(walkErr)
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
			logging.LogSwallowedError(relErr)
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
			logging.LogSwallowedError(readErr)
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

type impactMapFn func(ctx context.Context, root string, changed []string, req ImpactRequest) (ImpactResult, error)

func resolveWithImpactMapper(ctx context.Context, req ImpactRequest, mapFn impactMapFn) (ImpactResult, error) {
	ctx, root, err := ensureImpactContext(ctx, req.ProjectRoot)
	if err != nil {
		return ImpactResult{}, err
	}
	changed, fail, ok := resolveRequestChangedFiles(ctx, root, req)
	if !ok {
		return fail, nil
	}
	return mapFn(ctx, root, changed, req)
}

func mapDAGImpact(ctx context.Context, root string, changed []string, req ImpactRequest) (ImpactResult, error) {
	res, err := ResolveImpactedTestPackages(ctx, ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: changed,
		FailOpen:     req.FailOpen,
	})
	if err != nil {
		return ImpactResult{}, err
	}
	if res == nil {
		return ImpactResult{}, nil
	}
	res.Packages = toGoTestPatterns(res.Packages)
	res.ImpactedPackages = append([]string{}, res.Packages...)
	res.ChangedFiles = normalizeChangedFiles(root, changed)
	return *res, nil
}

func mapDirectImpact(_ context.Context, root string, changed []string, _ ImpactRequest) (ImpactResult, error) {
	changed = normalizeChangedFiles(root, changed)
	seeds := seedPackagesFromFiles(changed)
	pkgs := toGoTestPatterns(seeds)
	return ImpactResult{
		Packages:         pkgs,
		ImpactedPackages: append([]string{}, pkgs...),
		SeedPackages:     append([]string{}, seeds...),
		ChangedFiles:     changed,
		FailOpen:         false,
	}, nil
}

// Resolve implements ImpactResolver using the local package DAG.
func (DAGImpactResolver) Resolve(ctx context.Context, req ImpactRequest) (ImpactResult, error) {
	return resolveWithImpactMapper(ctx, req, mapDAGImpact)
}

// Resolve implements ImpactResolver with direct file→package mapping (no DAG).
func (FailOpenImpactResolver) Resolve(ctx context.Context, req ImpactRequest) (ImpactResult, error) {
	return resolveWithImpactMapper(ctx, req, mapDirectImpact)
}

func failOpenResult(changed []string, reason string) ImpactResult {
	pkgs := []string{DefaultFailOpenPackage}
	return ImpactResult{
		Packages:         pkgs,
		ImpactedPackages: append([]string{}, pkgs...),
		ChangedFiles:     append([]string{}, changed...),
		FailOpen:         true,
		ExpandedFailOpen: true,
		Reason:           reason,
		FailOpenReason:   reason,
	}
}

// ChangedFilesFromDiff lists paths changed between diffRef and the working tree / HEAD.
func ChangedFilesFromDiff(ctx context.Context, projectRoot, diffRef string) ([]string, error) {
	ctx, root, err := ensureImpactContext(ctx, projectRoot)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(diffRef)
	if ref == "" {
		return nil, errfmt.Newf("diff ref is required")
	}
	cmd := execwrap.CommandContext(ctx, "git", "-C", root, "diff", "--name-only", "--diff-filter=ACMR", ref)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, errfmt.Newf("git diff --name-only %s failed: %s", ref, strings.TrimSpace(string(out))).Wrap(err)
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	return normalizeChangedFiles(root, files), nil
}

func toGoTestPatterns(pkgs []string) []string {
	out := make([]string, 0, len(pkgs))
	seen := make(map[string]struct{}, len(pkgs))
	for _, pkg := range pkgs {
		pkg = strings.TrimSpace(pkg)
		if pkg == "" {
			continue
		}
		pattern := pkg
		if pkg != "..." && !strings.HasPrefix(pkg, "./") {
			pattern = "./" + pkg
		} else if pkg == "..." {
			pattern = DefaultFailOpenPackage
		}
		if _, ok := seen[pattern]; ok {
			continue
		}
		seen[pattern] = struct{}{}
		out = append(out, pattern)
	}
	slices.Sort(out)
	return out
}

// ResolveImpactedTestPackages maps changed files through the local import DAG to
// transitive impacted packages that contain tests. Fail-open expands to all test
// packages for cross-cutting config changes or unparseable seed sources.
func ResolveImpactedTestPackages(ctx context.Context, opts ImpactOptions) (*ImpactResult, error) {
	ctx, root, err := ensureImpactContext(ctx, opts.ProjectRoot)
	if err != nil {
		return nil, err
	}

	result := &ImpactResult{}
	changed := normalizeChangedFiles(root, opts.ChangedFiles)
	result.ChangedFiles = append([]string{}, changed...)
	if len(changed) == 0 {
		return result, nil
	}

	dag, err := BuildPackageDAG(ctx, root)
	if err != nil {
		return nil, err
	}

	if reason, hit := failOpenConfigReason(changed); hit && failOpenEnabled(opts) {
		applyFailOpenAllTests(result, dag, changed, reason)
		return result, nil
	}

	if reason, hit := unparseableSeedReason(root, changed); hit && failOpenEnabled(opts) {
		applyFailOpenAllTests(result, dag, changed, reason)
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
	result.Packages = impacted
	result.ImpactedPackages = append([]string{}, impacted...)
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
