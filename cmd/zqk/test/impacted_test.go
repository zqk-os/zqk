package test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeImpactedCLIFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, rel)
	if err := fileutil.MkdirAll(filepath.Dir(abs), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := fileutil.WriteFile(abs, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func initImpactedGitFixture(t *testing.T, root string) string {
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
	writeImpactedCLIFixture(t, root, "go.mod", "module example.com/app\n\ngo 1.22\n")
	writeImpactedCLIFixture(t, root, "pkg/core/core.go", "package core\n\nfunc Core() int { return 1 }\n")
	writeImpactedCLIFixture(t, root, "pkg/mid/mid.go", "package mid\n\nimport \"example.com/app/pkg/core\"\n\nfunc Mid() int { return core.Core() }\n")
	writeImpactedCLIFixture(t, root, "pkg/mid/mid_test.go", "package mid\n\nimport \"testing\"\n\nfunc TestMid(t *testing.T) {}\n")
	writeImpactedCLIFixture(t, root, "pkg/edge/edge.go", "package edge\n\nimport \"example.com/app/pkg/mid\"\n\nfunc Edge() int { return mid.Mid() }\n")
	writeImpactedCLIFixture(t, root, "pkg/edge/edge_test.go", "package edge\n\nimport \"testing\"\n\nfunc TestEdge(t *testing.T) {}\n")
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

func TestImpactedCmd_RequiresDiff(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)

	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	cmd := NewImpactedCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--dry-run"})
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(ctx)

	err = cmd.ExecuteContext(ctx)
	if err == nil {
		t.Fatal("expected error when --diff is missing")
	}
	if !strings.Contains(err.Error(), "diff") {
		t.Fatalf("expected diff error, got %v", err)
	}
}

func TestImpactedCmd_DryRunListsTransitiveImporters(t *testing.T) {
	tmpDir := t.TempDir()
	base := initImpactedGitFixture(t, tmpDir)
	writeImpactedCLIFixture(t, tmpDir, "pkg/core/core.go", "package core\n\nfunc Core() int { return 9 }\n")

	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	cmd := NewImpactedCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--diff", base, "--dry-run", "-v"})
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(ctx)

	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("ExecuteContext: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	got := stdout.String()
	if !strings.Contains(got, "pkg/mid") || !strings.Contains(got, "pkg/edge") {
		t.Fatalf("expected transitive packages in output, got:\n%s", got)
	}
	if !strings.Contains(got, "dry-run") {
		t.Fatalf("expected dry-run mode marker, got:\n%s", got)
	}
}

func TestImpactedCmd_ForceBypassesReceiptCache(t *testing.T) {
	tmpDir := t.TempDir()
	base := initImpactedGitFixture(t, tmpDir)
	writeImpactedCLIFixture(t, tmpDir, "pkg/core/core.go", "package core\n\nfunc Core() int { return 3 }\n")

	plan, err := testdiscovery.PlanImpactedRun(context.Background(), testdiscovery.ImpactedRunOptions{
		ProjectRoot: tmpDir,
		DiffRef:     base,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("PlanImpactedRun: %v", err)
	}
	cachePath := testdiscovery.DefaultPassReceiptCachePath(tmpDir)
	cache := testdiscovery.LoadPassReceiptCache(cachePath)
	for _, pkg := range plan.ToRun {
		hash, herr := testdiscovery.HashPackageContents(tmpDir, pkg)
		if herr != nil {
			t.Fatalf("hash %s: %v", pkg, herr)
		}
		if err := cache.RecordPass(pkg, hash, time.Unix(10, 0).UTC()); err != nil {
			t.Fatalf("RecordPass: %v", err)
		}
	}
	if err := cache.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	cachedCmd := NewImpactedCmd()
	var cachedOut bytes.Buffer
	cachedCmd.SetOut(&cachedOut)
	cachedCmd.SetArgs([]string{"--diff", base, "--dry-run"})
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &cachedOut)
	cachedCmd.SetContext(ctx)
	if err := cachedCmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("cached dry-run: %v", err)
	}
	if !strings.Contains(cachedOut.String(), "skipped (receipt cache)") {
		t.Fatalf("expected receipt skips, got:\n%s", cachedOut.String())
	}

	forceCmd := NewImpactedCmd()
	var forceOut bytes.Buffer
	forceCmd.SetOut(&forceOut)
	forceCmd.SetArgs([]string{"--diff", base, "--dry-run", "--force"})
	forceCmd.SetContext(ctx)
	if err := forceCmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("force dry-run: %v", err)
	}
	got := forceOut.String()
	if !strings.Contains(got, "pkg/mid") || !strings.Contains(got, "pkg/edge") {
		t.Fatalf("force should list packages to run, got:\n%s", got)
	}
	if strings.Contains(got, "Skipped (cached pass receipt)") {
		t.Fatalf("force must not skip via receipts, got:\n%s", got)
	}
}
