package validation

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Correspondence test: lifecycle vocabulary versus the status values code and fixtures actually
// write. A lifecycle defines which statuses a kind can hold; thousands of composite literals in
// this tree pair a kind with a status, and nothing checked that the pair is legal. The result was
// a steady supply of fixtures asserting statuses that do not exist - criteria in "not_started",
// requirement in "exploring" and "validated" - each of which fails at the storage boundary with a
// lifecycle error that reads like a bug in the code under test rather than a wrong fixture.
//
// This scans for literals that name both a kind and a status, resolves each through the same
// constant tables the code uses, and validates the pair with the loader production rejects with.
//
// Coverage boundary, stated so the counts below are not read as more than they are: a literal has to
// carry its own kind to be checkable here. Status-only update maps — the shape
// `Update(ctx, sec, id, map[string]any{FieldKeyStatus: x})`, where the kind comes from the id at
// runtime — are invisible to this scan, and two such sites in pkg/scheduler/convergence_engine.go
// were caught by the raw-status-literal lint instead, not by this test. Checking those needs the id
// traced to a kind, which is dataflow this does not attempt.

// constStrings maps identifier name to string value for constants whose name starts with prefix.
//
// known lets a value that is itself a constant reference resolve, which is required rather than
// optional here: objects.KindMilestone is `= kindnames.Milestone`, not a string literal, so a
// resolver that only accepted literals silently dropped every site written with the kind
// constants — that is, all the correctly-written ones — and reported a clean scan over the
// remainder.
func constStrings(t *testing.T, dir, prefix string, known map[string]string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) || !strings.HasPrefix(name.Name, prefix) {
						continue
					}
					if v, ok := resolveStringExpr(vs.Values[i], known); ok {
						out[name.Name] = v
					}
				}
			}
		}
	}
	return out
}

// statusLiteralSite is one literal that names both a kind and a status.
type statusLiteralSite struct {
	file   string
	line   int
	kind   string
	status string
}

// resolveStringExpr returns the string an expression denotes, using the constant tables for
// identifiers. ok=false means the value is dynamic (a variable, a call, a field) and therefore
// not checkable here.
func resolveStringExpr(e ast.Expr, consts map[string]string) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[v.Name]
		return s, ok
	case *ast.SelectorExpr:
		s, ok := consts[v.Sel.Name]
		return s, ok
	default:
		return "", false
	}
}

// isKeyFor reports whether a map key expression names the given field, accepting the FieldKey
// constant (qualified or not) and the raw wire string.
func isKeyFor(e ast.Expr, fieldConst, wire string) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return false
		}
		s, err := strconv.Unquote(v.Value)
		return err == nil && s == wire
	case *ast.Ident:
		return v.Name == fieldConst
	case *ast.SelectorExpr:
		return v.Sel.Name == fieldConst
	}
	return false
}

// collectStatusLiteralSites walks Go sources under root for composite literals that set both a
// kind and a status.
func collectStatusLiteralSites(t *testing.T, root string, consts map[string]string) []statusLiteralSite {
	t.Helper()
	var sites []statusLiteralSite
	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fileutil.DirEntry, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "docs", ".zqk", "integration", "experiments":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			logging.LogSwallowedError(perr)
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			var kind, status string
			var haveKind, haveStatus bool
			var pos token.Pos
			for _, elt := range cl.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				switch {
				case isKeyFor(kv.Key, "FieldKeyKind", objects.FieldKeyKind):
					if v, ok := resolveStringExpr(kv.Value, consts); ok {
						kind, haveKind = v, true
					}
				case isKeyFor(kv.Key, "FieldKeyStatus", objects.FieldKeyStatus):
					if v, ok := resolveStringExpr(kv.Value, consts); ok {
						status, haveStatus, pos = v, true, kv.Pos()
					}
				}
			}
			if haveKind && haveStatus {
				sites = append(sites, statusLiteralSite{
					file:   rel,
					line:   fset.Position(pos).Line,
					kind:   kind,
					status: status,
				})
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return sites
}

// yamlTopLevelValues returns the value of the given top-level key from every YAML file in dir.
//
// Lifecycles name their kind with object_type and object specs with ontology, so one reader serves
// both planes.
func yamlTopLevelValues(t *testing.T, dir, key string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	prefix := key + ":"
	err := filepath.WalkDir(dir, func(path string, d fileutil.DirEntry, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
			return nil
		}
		raw, err := fileutil.ReadFile(path)
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		for line := range strings.SplitSeq(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				if k := strings.TrimSpace(rest); k != "" {
					out[k] = true
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	if len(out) == 0 {
		t.Fatalf("no %s values found under %s", key, dir)
	}
	return out
}

// canonicalKernelSpecDirs returns the git-tracked core ontology directories under root.
// Populated local workspaces materialize untracked pack copies flat under .zqk/specs/objects/
// and under pack domain subdirectories; scoping to kernel/ and platform/ keeps the scan
// deterministic across clean CI checkouts and populated workspaces.
func canonicalKernelSpecDirs(root string) []string {
	base := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	return []string{
		filepath.Join(base, "kernel"),
		filepath.Join(base, "platform"),
	}
}

// canonicalKernelLifecyclesDir returns the git-tracked core lifecycle directory under root.
// Loading directly from kernel/ prevents untracked flat or pack-domain lifecycle copies in
// .zqk/specs/lifecycles/ from shadowing canonical kernel lifecycles or widening checkableKinds.
func canonicalKernelLifecyclesDir(root string) string {
	return filepath.Join(root, paths.ProcessInternalLifecyclesDir, "kernel")
}

// checkableKinds returns the kinds whose statuses this scan may judge: every kind in the object
// spec registry, plus any kind a lifecycle declares directly.
//
// The membership test is the spec registry rather than "has its own lifecycle file", which is what
// this used and which was wrong in a way that hid real defects. 64 of the 127 kinds have no
// lifecycle file of their own; they resolve one through extends, exactly as production does when
// LoadLifecycle answers for them. Excluding them put half the ontology outside the scan, and the
// defects it was built to find were sitting in that half: watchdog_registration,
// scheduler_handler_binding, and remote_kernel all inherit base_object, whose ladder
// (proposed/approved/in_progress/implemented/archived/error) has no "active" — so every site
// writing them "active" was unreported here and failed at the storage boundary instead.
//
// The registry still excludes what the old filter was really defending against. LoadLifecycle
// falls back to a base lifecycle for any unknown name, so it happily judged ad-hoc test kinds and
// even the string "FieldKeyKind"; neither has a spec file, so neither is checkable now either.
func checkableKinds(t *testing.T, specsDirs []string, lifecyclesDir string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, dir := range specsDirs {
		for k := range yamlTopLevelValues(t, dir, "ontology") {
			out[k] = true
		}
	}
	for k := range yamlTopLevelValues(t, lifecyclesDir, "object_type") {
		out[k] = true
	}
	return out
}

func checkableKindsFromRoot(t *testing.T, root string) map[string]bool {
	t.Helper()
	return checkableKinds(t, canonicalKernelSpecDirs(root), canonicalKernelLifecyclesDir(root))
}

// TestCheckableKinds_includesKindsThatInheritTheirLifecycle refuses a narrowing of the scan's
// membership test back to "declares its own lifecycle file".
//
// That narrowing is not hypothetical: it was the original implementation, added to stop
// LoadLifecycle's unknown-kind fallback from judging ad-hoc names, and it silently put 64 of 127
// kinds out of scope. The scan reported a clean result over the remainder while a dead barrier and
// two production creates sat in the excluded half. A guard that only checks the total kind count
// would not catch it either, since the count stays plausible — so this asserts the specific
// property, that a kind resolving its lifecycle through extends is still checkable.
func TestCheckableKinds_includesKindsThatInheritTheirLifecycle(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	lifecyclesDir := canonicalKernelLifecyclesDir(root)
	checkable := checkableKindsFromRoot(t, root)
	ownLifecycle := yamlTopLevelValues(t, lifecyclesDir, "object_type")

	inherited := 0
	for kind := range checkable {
		if !ownLifecycle[kind] {
			inherited++
		}
	}
	if inherited == 0 {
		t.Error("no checkable kind inherits its lifecycle — membership has been narrowed back to " +
			"kinds with their own lifecycle file, which removes about half the ontology from the scan")
	}

	// Named kinds, so the property cannot be satisfied by an unrelated remainder. Each of these has
	// no lifecycle file and reached the storage boundary with an unknown-status error before the
	// scan could see it.
	for _, kind := range []string{"watchdog_registration", "scheduler_handler_binding", "remote_kernel"} {
		if ownLifecycle[kind] {
			continue // gained its own lifecycle; no longer an inheritance case
		}
		if !checkable[kind] {
			t.Errorf("%s inherits its lifecycle and is not checkable; the status literals written "+
				"for it would go unreported", kind)
		}
	}

	// The fallback the old filter defended against must still be excluded, or widening membership
	// just trades false negatives for false positives.
	for _, notAKind := range []string{"test_object", "FieldKeyKind"} {
		if checkable[notAKind] {
			t.Errorf("%q is checkable but is not a kind; LoadLifecycle's fallback would judge its "+
				"statuses against a vocabulary that was never its own", notAKind)
		}
	}
}

type statusLiteralEvalSummary struct {
	violations  []statusLiteralSite
	checked     int
	noLifecycle map[string]bool
}

func evaluateStatusLiteralSites(
	loader *objects.LifecycleLoader,
	declared map[string]bool,
	sites []statusLiteralSite,
) statusLiteralEvalSummary {
	summary := statusLiteralEvalSummary{noLifecycle: map[string]bool{}}
	for _, s := range sites {
		if !declared[s.kind] {
			summary.noLifecycle[s.kind] = true
			continue
		}
		valid, err := loader.IsValidStatus(s.kind, s.status)
		if err != nil {
			continue
		}
		summary.checked++
		if !valid {
			summary.violations = append(summary.violations, s)
		}
	}
	sort.Slice(summary.violations, func(i, j int) bool {
		if summary.violations[i].file != summary.violations[j].file {
			return summary.violations[i].file < summary.violations[j].file
		}
		return summary.violations[i].line < summary.violations[j].line
	})
	return summary
}

func assertStatusLiteralBaseline(t *testing.T, totalSites int, summary statusLiteralEvalSummary) {
	t.Helper()
	byPair := map[string]int{}
	for _, site := range summary.violations {
		byPair[site.kind+" status="+site.status]++
	}
	pairs := make([]string, 0, len(byPair))
	for p := range byPair {
		pairs = append(pairs, p)
	}
	sort.Strings(pairs)

	t.Logf("scanned %d kind+status literals; %d checkable; %d unresolvable kinds (non-object 'kind' keys); %d violations across %d distinct pairs",
		totalSites, summary.checked, len(summary.noLifecycle), len(summary.violations), len(byPair))
	for _, p := range pairs {
		t.Logf("  %s (%d sites)", p, byPair[p])
	}

	// Counts, not membership: baselining a pair by name alone would let a twelfth
	// criteria=not_started fixture join the eleven already there without failing anything.
	counts := map[string]int{}
	sitesByPair := map[string][]string{}
	for _, site := range summary.violations {
		key := site.kind + "=" + site.status
		counts[key]++
		sitesByPair[key] = append(sitesByPair[key], site.file+":"+strconv.Itoa(site.line))
	}
	for key, n := range counts {
		allowed, known := statusLiteralBaseline[key]
		if !known {
			t.Errorf("new illegal status literal %s at %s — that status is not in the kind's "+
				"lifecycle, so the object cannot hold it", key, strings.Join(sitesByPair[key], ", "))
			continue
		}
		if n > allowed {
			t.Errorf("%s grew from %d to %d sites (%s) — the baseline is a ceiling for existing "+
				"debt, not permission to add more", key, allowed, n, strings.Join(sitesByPair[key], ", "))
		}
	}
	for key, allowed := range statusLiteralBaseline {
		if n := counts[key]; n < allowed {
			t.Logf("%s is down to %d sites (baseline %d) — lower the baseline", key, n, allowed)
		}
	}
}

func TestStatusLiterals_matchTheLifecycleOfTheKindTheyAreWrittenWith(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	objectsDir := filepath.Join(root, "pkg", "objects")
	kindNamesDir := filepath.Join(root, "pkg", "kindnames")

	// kindnames first: it holds the string literals that pkg/objects' Kind* constants alias.
	consts := constStrings(t, kindNamesDir, "", nil)
	for _, prefix := range []string{"ObjectStatus", "Kind"} {
		for name, v := range constStrings(t, objectsDir, prefix, consts) {
			consts[name] = v
		}
	}
	// Guard the alias chain explicitly. Without this, a future refactor that moves kind constants
	// again would shrink the scan back to string-literal sites and still report success.
	for _, required := range []string{"KindMilestone", "KindBacklogItem", "KindCriteria", "ObjectStatusComplete"} {
		if consts[required] == "" {
			t.Fatalf("%s did not resolve to a value; the constant tables are incomplete and the "+
				"scan would silently skip every site written with it", required)
		}
	}

	loader := objects.NewLifecycleLoader(canonicalKernelLifecyclesDir(root))
	sites := collectStatusLiteralSites(t, root, consts)
	if len(sites) == 0 {
		t.Fatal("no kind+status literals found; this guard would be vacuous")
	}

	declared := checkableKindsFromRoot(t, root)
	summary := evaluateStatusLiteralSites(loader, declared, sites)
	assertStatusLiteralBaseline(t, len(sites), summary)
}

func writeTestSpecFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func seedPoisonedSpecWorkspace(t *testing.T, root string) {
	t.Helper()
	objBase := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	lcBase := filepath.Join(root, paths.ProcessInternalLifecyclesDir)

	// Canonical tracked kernel/ and platform/ ontology & lifecycle files.
	writeTestSpecFile(t, filepath.Join(objBase, "kernel", "base_object.yaml"), "ontology: base_object\n")
	writeTestSpecFile(t, filepath.Join(objBase, "kernel", "watchdog_registration.yaml"), "ontology: watchdog_registration\n")
	writeTestSpecFile(t, filepath.Join(objBase, "kernel", "audit_event.yaml"), "ontology: audit_event\n")
	writeTestSpecFile(t, filepath.Join(objBase, "platform", "base_metric.yaml"), "ontology: base_metric\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "kernel", "base_object_lifecycle.yaml"),
		"object_type: base_object\nstatuses:\n  - value: proposed\n  - value: implemented\n  - value: archived\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "kernel", "audit_event_lifecycle.yaml"),
		"object_type: audit_event\nstatuses:\n  - value: recorded\n  - value: archived\n")

	// Untracked/stale local workspace copies simulating a populated .zqk/specs tree:
	// flat overrides shadow kernel/ when loaded naively, and pack subdirs widen checkableKinds.
	writeTestSpecFile(t, filepath.Join(objBase, "backlog_item.yaml"), "ontology: backlog_item\n")
	writeTestSpecFile(t, filepath.Join(objBase, "work", "requirement.yaml"), "ontology: requirement\n")
	writeTestSpecFile(t, filepath.Join(objBase, "poison_kind.yaml"), "ontology: poison_kind\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "backlog_item_lifecycle.yaml"),
		"object_type: backlog_item\nstatuses:\n  - value: originated\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "work", "requirement_lifecycle.yaml"),
		"object_type: requirement\nstatuses:\n  - value: originated\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "base_object_lifecycle.yaml"),
		"object_type: base_object\nstatuses:\n  - value: stale_only\n")
	writeTestSpecFile(t, filepath.Join(lcBase, "audit_event_lifecycle.yaml"),
		"object_type: audit_event\nstatuses:\n  - value: poisoned_status\n")
}

// TestStatusLiteralCorrespondence_ignoresUntrackedWorkspaceSpecs verifies the negative boundary:
// a populated .zqk/specs tree with stale flat lifecycle overrides and untracked pack copies in a
// workspace cannot poison canonical lifecycle resolution or widen checkableKinds.
func TestStatusLiteralCorrespondence_ignoresUntrackedWorkspaceSpecs(t *testing.T) {
	t.Parallel()
	tmpRoot := t.TempDir()
	seedPoisonedSpecWorkspace(t, tmpRoot)

	// Confirm the fixture genuinely poisons a naive loader pointed at .zqk/specs/lifecycles.
	naiveLoader := objects.NewLifecycleLoader(filepath.Join(tmpRoot, paths.ProcessInternalLifecyclesDir))
	naiveValid, naiveErr := naiveLoader.IsValidStatus("base_object", "proposed")
	if naiveErr != nil {
		t.Fatalf("naive IsValidStatus(base_object, proposed): %v", naiveErr)
	}
	if naiveValid {
		t.Fatal("expected flat .zqk/specs/lifecycles/base_object_lifecycle.yaml to shadow kernel/ on naive loader")
	}

	declared := checkableKindsFromRoot(t, tmpRoot)
	for _, want := range []string{"base_object", "watchdog_registration", "audit_event", "base_metric"} {
		if !declared[want] {
			t.Errorf("canonical kind %q missing from checkableKinds", want)
		}
	}
	for _, poisoned := range []string{"backlog_item", "requirement", "poison_kind"} {
		if declared[poisoned] {
			t.Errorf("untracked workspace kind %q leaked into checkableKinds", poisoned)
		}
	}

	canonicalLoader := objects.NewLifecycleLoader(canonicalKernelLifecyclesDir(tmpRoot))
	sites := []statusLiteralSite{
		{file: "valid_inherited.go", line: 10, kind: "watchdog_registration", status: "proposed"},
		{file: "illegal_inherited.go", line: 20, kind: "watchdog_registration", status: "active"},
		{file: "valid_kernel.go", line: 30, kind: "audit_event", status: "recorded"},
		{file: "untracked_pack.go", line: 40, kind: "backlog_item", status: "draft"},
		{file: "untracked_poison.go", line: 50, kind: "poison_kind", status: "stale_only"},
	}

	summary := evaluateStatusLiteralSites(canonicalLoader, declared, sites)
	if summary.checked != 3 {
		t.Fatalf("expected 3 canonical sites checked, got %d", summary.checked)
	}
	if len(summary.violations) != 1 {
		t.Fatalf("expected exactly 1 real violation (watchdog_registration=active), got %d: %+v",
			len(summary.violations), summary.violations)
	}
	got := summary.violations[0]
	if got.kind != "watchdog_registration" || got.status != "active" {
		t.Errorf("expected violation watchdog_registration=active, got %s=%s", got.kind, got.status)
	}
}
