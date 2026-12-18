package testdiscovery_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeImpactFixture(t *testing.T, root, rel string, content string) {
	t.Helper()
	abs := filepath.Join(root, rel)
	if err := fileutil.MkdirAll(filepath.Dir(abs), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := fileutil.WriteFile(abs, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func mustContainAll(t *testing.T, got []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Fatalf("expected package %q in impacted set %v", w, got)
		}
	}
}

func mustNotContain(t *testing.T, got []string, forbid ...string) {
	t.Helper()
	for _, f := range forbid {
		if slices.Contains(got, f) {
			t.Fatalf("did not expect package %q in impacted set %v", f, got)
		}
	}
}

// CRIT-1797480399972808000-0a1282e9 / REQ-1797480397491426000-efcef25f:
// Changed leaf package with tests is selected; unrelated packages are not.
func TestResolveImpactedTestPackages_DirectSeedWithTests(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/leaf/leaf.go", "package leaf\n\nfunc Value() int { return 1 }\n")
	writeImpactFixture(t, root, "pkg/leaf/leaf_test.go", "package leaf\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/other/other.go", "package other\n\nfunc Other() {}\n")
	writeImpactFixture(t, root, "pkg/other/other_test.go", "package other\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"pkg/leaf/leaf.go"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	mustContainAll(t, res.ImpactedPackages, "pkg/leaf")
	mustNotContain(t, res.ImpactedPackages, "pkg/other")
	if res.ExpandedFailOpen {
		t.Fatalf("expected no fail-open expansion, reason=%q", res.FailOpenReason)
	}
}

// Transitive reverse-import closure: change core → mid + edge (both have tests).
func writeGoTransitiveImpactFixture(t *testing.T, root string, withUnrelated bool) {
	t.Helper()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/core/core.go", "package core\n\nfunc Core() int { return 2 }\n")
	writeImpactFixture(t, root, "pkg/mid/mid.go", "package mid\n\nimport \"example.com/app/pkg/core\"\n\nfunc Mid() int { return core.Core() }\n")
	writeImpactFixture(t, root, "pkg/mid/mid_test.go", "package mid\n\nimport \"testing\"\n\nfunc TestMid(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/edge/edge.go", "package edge\n\nimport \"example.com/app/pkg/mid\"\n\nfunc Edge() int { return mid.Mid() }\n")
	writeImpactFixture(t, root, "pkg/edge/edge_test.go", "package edge\n\nimport \"testing\"\n\nfunc TestEdge(t *testing.T) {}\n")
	if withUnrelated {
		writeImpactFixture(t, root, "pkg/unrelated/u.go", "package unrelated\n\nfunc U() {}\n")
		writeImpactFixture(t, root, "pkg/unrelated/u_test.go", "package unrelated\n\nimport \"testing\"\n\nfunc TestU(t *testing.T) {}\n")
	}
}

func TestResolveImpactedTestPackages_GoTransitiveImporters(t *testing.T) {
	root := t.TempDir()
	writeGoTransitiveImpactFixture(t, root, true)

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"pkg/core/core.go"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	mustContainAll(t, res.ImpactedPackages, "pkg/mid", "pkg/edge")
	mustNotContain(t, res.ImpactedPackages, "pkg/unrelated")
	mustContainAll(t, res.SeedPackages, "pkg/core")
}

// Python relative/package imports participate in the same reverse DAG.
func TestResolveImpactedTestPackages_PythonPolyglotImports(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "py/lib/util.py", "def util():\n    return 1\n")
	writeImpactFixture(t, root, "py/svc/service.py", "from py.lib import util\n\ndef run():\n    return util.util()\n")
	writeImpactFixture(t, root, "py/svc/test_service.py", "from py.svc import service\n\ndef test_run():\n    assert service.run() == 1\n")
	writeImpactFixture(t, root, "py/other/test_other.py", "def test_other():\n    assert True\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"py/lib/util.py"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	mustContainAll(t, res.ImpactedPackages, "py/svc")
	mustNotContain(t, res.ImpactedPackages, "py/other")
}

// TypeScript relative imports map changed modules to transitive test packages.
func TestResolveImpactedTestPackages_TypeScriptRelativeImports(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "web/lib/math.ts", "export const add = (a: number, b: number) => a + b;\n")
	writeImpactFixture(t, root, "web/app/calc.ts", "import { add } from '../lib/math';\nexport const double = (n: number) => add(n, n);\n")
	writeImpactFixture(t, root, "web/app/calc.test.ts", "import { double } from './calc';\ntest('double', () => { expect(double(2)).toBe(4); });\n")
	writeImpactFixture(t, root, "web/idle/idle.test.ts", "test('idle', () => { expect(true).toBe(true); });\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"web/lib/math.ts"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	mustContainAll(t, res.ImpactedPackages, "web/app")
	mustNotContain(t, res.ImpactedPackages, "web/idle")
}

// CRIT-1797480407050822000-8b87cef9: go.mod / config changes fail open to all test packages.
func TestResolveImpactedTestPackages_ConfigChangeFailOpen(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/a/a.go", "package a\n\nfunc A() {}\n")
	writeImpactFixture(t, root, "pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/b/b.go", "package b\n\nfunc B() {}\n")
	writeImpactFixture(t, root, "pkg/b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"go.mod"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	if !res.ExpandedFailOpen {
		t.Fatal("expected fail-open expansion for go.mod change")
	}
	if strings.TrimSpace(res.FailOpenReason) == "" {
		t.Fatal("expected fail-open reason")
	}
	mustContainAll(t, res.ImpactedPackages, "pkg/a", "pkg/b")
}

// Unparseable changed source fails open rather than silently skipping checks.
func TestResolveImpactedTestPackages_UnparseableChangedFileFailOpen(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/a/a.go", "package a\n\nfunc A() {}\n this is not valid go {{{")
	writeImpactFixture(t, root, "pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: []string{"pkg/a/a.go"},
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	if !res.ExpandedFailOpen {
		t.Fatal("expected fail-open when changed Go file is unparseable")
	}
	mustContainAll(t, res.ImpactedPackages, "pkg/a", "pkg/b")
}

func TestResolveImpactedTestPackages_EmptyChangedFiles(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")

	res, err := testdiscovery.ResolveImpactedTestPackages(context.Background(), testdiscovery.ImpactOptions{
		ProjectRoot:  root,
		ChangedFiles: nil,
	})
	if err != nil {
		t.Fatalf("ResolveImpactedTestPackages: %v", err)
	}
	if len(res.ImpactedPackages) != 0 {
		t.Fatalf("expected empty impacted set, got %v", res.ImpactedPackages)
	}
}

func TestPackageDAG_CycleSafeReverseTraversal(t *testing.T) {
	root := t.TempDir()
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	// Mutual imports via separate files still form a cycle at package level if both import each other.
	writeImpactFixture(t, root, "pkg/ping/ping.go", "package ping\n\nimport \"example.com/app/pkg/pong\"\n\nfunc Ping() { _ = pong.Pong }\nvar X = 1\n")
	writeImpactFixture(t, root, "pkg/pong/pong.go", "package pong\n\nimport \"example.com/app/pkg/ping\"\n\nfunc Pong() { _ = ping.X }\n")
	writeImpactFixture(t, root, "pkg/ping/ping_test.go", "package ping\n\nimport \"testing\"\n\nfunc TestPing(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/pong/pong_test.go", "package pong\n\nimport \"testing\"\n\nfunc TestPong(t *testing.T) {}\n")

	dag, err := testdiscovery.BuildPackageDAG(context.Background(), root)
	if err != nil {
		t.Fatalf("BuildPackageDAG: %v", err)
	}
	importers := dag.TransitiveImporters([]string{"pkg/ping"})
	mustContainAll(t, importers, "pkg/pong", "pkg/ping")
}

func TestDAGImpactResolver_TransitiveGoPatterns(t *testing.T) {
	root := t.TempDir()
	writeGoTransitiveImpactFixture(t, root, false)

	got, err := testdiscovery.DefaultImpactResolver.Resolve(context.Background(), testdiscovery.ImpactRequest{
		ProjectRoot:  root,
		ChangedFiles: []string{"pkg/core/core.go"},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	mustContainAll(t, got.Packages, "./pkg/mid", "./pkg/edge")
	mustNotContain(t, got.Packages, "./pkg/core")
	if got.FailOpen {
		t.Fatalf("unexpected fail-open: %#v", got)
	}
}

func TestFailOpenImpactResolver_EmptyDiffFailOpen(t *testing.T) {
	root := t.TempDir()
	got, err := testdiscovery.FailOpenImpactResolver{}.Resolve(context.Background(), testdiscovery.ImpactRequest{
		ProjectRoot:  root,
		DiffRef:      "HEAD~1",
		ChangedFiles: nil,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.FailOpen || len(got.Packages) != 1 || got.Packages[0] != testdiscovery.DefaultFailOpenPackage {
		t.Fatalf("expected fail-open ./..., got %#v", got)
	}
}

func TestFailOpenImpactResolver_DirectPackageMapping(t *testing.T) {
	root := t.TempDir()
	got, err := testdiscovery.FailOpenImpactResolver{}.Resolve(context.Background(), testdiscovery.ImpactRequest{
		ProjectRoot: root,
		DiffRef:     "HEAD~1",
		ChangedFiles: []string{
			"pkg/foo/foo.go",
			"pkg/bar/bar.go",
			"README.md",
		},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.FailOpen {
		t.Fatalf("unexpected fail-open: %#v", got)
	}
	if len(got.Packages) != 2 || got.Packages[0] != "./pkg/bar" || got.Packages[1] != "./pkg/foo" {
		t.Fatalf("packages=%#v", got.Packages)
	}
}
