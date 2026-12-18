package testdiscovery_test

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initGitRepoWithCommit(t *testing.T, root string) string {
	t.Helper()
	ctx := context.Background()
	run := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, ctx, "git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	writeImpactFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactFixture(t, root, "pkg/core/core.go", "package core\n\nfunc Core() int { return 1 }\n")
	writeImpactFixture(t, root, "pkg/mid/mid.go", "package mid\n\nimport \"example.com/app/pkg/core\"\n\nfunc Mid() int { return core.Core() }\n")
	writeImpactFixture(t, root, "pkg/mid/mid_test.go", "package mid\n\nimport \"testing\"\n\nfunc TestMid(t *testing.T) {}\n")
	writeImpactFixture(t, root, "pkg/edge/edge.go", "package edge\n\nimport \"example.com/app/pkg/mid\"\n\nfunc Edge() int { return mid.Mid() }\n")
	writeImpactFixture(t, root, "pkg/edge/edge_test.go", "package edge\n\nimport \"testing\"\n\nfunc TestEdge(t *testing.T) {}\n")
	run("add", ".")
	run("commit", "-m", "base")
	cmd := testkit.ManagedCommand(t, ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// CRIT-1797480403687459000-4342b686: dry-run lists transitive importers; force bypasses cache.
func TestPlanImpactedRun_DiffTransitiveAndReceiptForce(t *testing.T) {
	root := t.TempDir()
	base := initGitRepoWithCommit(t, root)

	writeImpactFixture(t, root, "pkg/core/core.go", "package core\n\nfunc Core() int { return 2 }\n")

	plan, err := testdiscovery.PlanImpactedRun(context.Background(), testdiscovery.ImpactedRunOptions{
		ProjectRoot: root,
		DiffRef:     base,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("PlanImpactedRun: %v", err)
	}
	mustContainAll(t, plan.ImpactedPackages, "pkg/mid", "pkg/edge")
	mustContainAll(t, plan.ToRun, "pkg/mid", "pkg/edge")
	if plan.ExpandedFailOpen {
		t.Fatalf("unexpected fail-open: %s", plan.FailOpenReason)
	}

	cachePath := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, "test_impact_receipts.json")
	cache := testdiscovery.LoadPassReceiptCache(cachePath)
	for _, pkg := range plan.ToRun {
		hash, herr := testdiscovery.HashPackageContents(root, pkg)
		if herr != nil {
			t.Fatalf("hash %s: %v", pkg, herr)
		}
		if err := cache.RecordPass(pkg, hash, time.Unix(2, 0).UTC()); err != nil {
			t.Fatalf("RecordPass %s: %v", pkg, err)
		}
	}
	if err := cache.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	cached, err := testdiscovery.PlanImpactedRun(context.Background(), testdiscovery.ImpactedRunOptions{
		ProjectRoot: root,
		DiffRef:     base,
		DryRun:      true,
		CachePath:   cachePath,
	})
	if err != nil {
		t.Fatalf("PlanImpactedRun cached: %v", err)
	}
	if len(cached.ToRun) != 0 {
		t.Fatalf("expected all packages skipped via receipt, got %#v", cached.ToRun)
	}
	mustContainAll(t, cached.SkippedCached, "pkg/mid", "pkg/edge")

	forced, err := testdiscovery.PlanImpactedRun(context.Background(), testdiscovery.ImpactedRunOptions{
		ProjectRoot: root,
		DiffRef:     base,
		DryRun:      true,
		Force:       true,
		CachePath:   cachePath,
	})
	if err != nil {
		t.Fatalf("PlanImpactedRun force: %v", err)
	}
	mustContainAll(t, forced.ToRun, "pkg/mid", "pkg/edge")
	if len(forced.SkippedCached) != 0 {
		t.Fatalf("force must not skip, got %#v", forced.SkippedCached)
	}
}

func TestListChangedFilesSinceDiff_RequiresRef(t *testing.T) {
	root := t.TempDir()
	_, err := testdiscovery.ListChangedFilesSinceDiff(root, "")
	if err == nil {
		t.Fatal("expected error for empty diff ref")
	}
	if !strings.Contains(err.Error(), "diff") {
		t.Fatalf("expected diff-related error, got %v", err)
	}
	_ = fileutil.MkdirAll(root, paths.DirPerm755)
}

func TestExecuteImpactedRun_RecordsReceiptsAndHonorsForce(t *testing.T) {
	root := t.TempDir()
	base := initGitRepoWithCommit(t, root)
	writeImpactFixture(t, root, "pkg/core/core.go", "package core\n\nfunc Core() int { return 3 }\n")

	cachePath := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, "test_impact_receipts.json")
	var ran []string
	runner := func(_ context.Context, _ string, packages []string, _ time.Duration, _ io.Writer) error {
		ran = append(ran, packages...)
		return nil
	}

	first, err := testdiscovery.ExecuteImpactedRun(context.Background(), testdiscovery.ImpactedExecuteOptions{
		ImpactedRunOptions: testdiscovery.ImpactedRunOptions{
			ProjectRoot: root,
			DiffRef:     base,
			CachePath:   cachePath,
		},
		Runner: runner,
	})
	if err != nil {
		t.Fatalf("ExecuteImpactedRun: %v", err)
	}
	if !first.ReceiptsSaved {
		t.Fatal("expected receipts saved after successful run")
	}
	mustContainAll(t, ran, "pkg/mid", "pkg/edge")

	ran = nil
	second, err := testdiscovery.ExecuteImpactedRun(context.Background(), testdiscovery.ImpactedExecuteOptions{
		ImpactedRunOptions: testdiscovery.ImpactedRunOptions{
			ProjectRoot: root,
			DiffRef:     base,
			CachePath:   cachePath,
		},
		Runner: runner,
	})
	if err != nil {
		t.Fatalf("ExecuteImpactedRun cached: %v", err)
	}
	if len(ran) != 0 {
		t.Fatalf("expected cache skip, ran %#v", ran)
	}
	if len(second.Plan.ToRun) != 0 {
		t.Fatalf("expected empty ToRun on cache hit, got %#v", second.Plan.ToRun)
	}

	third, err := testdiscovery.ExecuteImpactedRun(context.Background(), testdiscovery.ImpactedExecuteOptions{
		ImpactedRunOptions: testdiscovery.ImpactedRunOptions{
			ProjectRoot: root,
			DiffRef:     base,
			Force:       true,
			CachePath:   cachePath,
		},
		Runner: runner,
	})
	if err != nil {
		t.Fatalf("ExecuteImpactedRun force: %v", err)
	}
	mustContainAll(t, ran, "pkg/mid", "pkg/edge")
	if !third.ReceiptsSaved {
		t.Fatal("force re-run should rewrite receipts")
	}
}

func TestPackageIDToGoTestPattern(t *testing.T) {
	t.Parallel()
	if got := testdiscovery.PackageIDToGoTestPattern("pkg/foo"); got != "./pkg/foo" {
		t.Fatalf("got %q", got)
	}
	if got := testdiscovery.PackageIDToGoTestPattern("./pkg/foo"); got != "./pkg/foo" {
		t.Fatalf("got %q", got)
	}
}
