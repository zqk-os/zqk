package packagereadme

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeSamplePkg(t *testing.T, root, target, name, doc string) {
	t.Helper()
	dir := filepath.Join(root, target, name)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	src := "// Package " + name + " " + doc + "\npackage " + name + "\n"
	if err := fileutil.WriteFile(filepath.Join(dir, name+".go"), []byte(src), paths.FilePerm644); err != nil {
		t.Fatalf("write go: %v", err)
	}
}

func TestGenerateAndDetectDrift(t *testing.T) {
	root := t.TempDir()
	writeSamplePkg(t, root, "pkg", "alpha", "provides deterministic alpha helpers for catalog tests.")
	writeSamplePkg(t, root, "pkg", "beta", "provides deterministic beta helpers for catalog tests.")

	content, err := GenerateIndex(root, TargetPkg)
	if err != nil {
		t.Fatalf("GenerateIndex: %v", err)
	}
	if !strings.Contains(content, "| [alpha](./alpha/)") {
		t.Fatalf("expected alpha row in generated content")
	}
	if !strings.Contains(content, "AUTO-GENERATED") {
		t.Fatalf("expected AUTO-GENERATED marker")
	}

	readme := filepath.Join(root, "pkg", "README.md")
	if err := fileutil.WriteFile(readme, []byte("# stale\n"), paths.FilePerm644); err != nil {
		t.Fatalf("seed stale readme: %v", err)
	}

	findings, err := DetectDrift(root, []string{TargetPkg})
	if err != nil {
		t.Fatalf("DetectDrift: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 drift finding, got %#v", findings)
	}
	if findings[0].Target != TargetPkg || findings[0].Path != "pkg/README.md" {
		t.Fatalf("unexpected finding: %#v", findings[0])
	}

	res, err := Sync(root, SyncOptions{Targets: []string{TargetPkg}})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if res.DryRun || len(res.Updated) != 1 {
		t.Fatalf("unexpected sync result: %#v", res)
	}

	findings, err = DetectDrift(root, []string{TargetPkg})
	if err != nil {
		t.Fatalf("DetectDrift after sync: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no drift after sync, got %#v", findings)
	}
}

func TestSyncDryRunNeverMutates(t *testing.T) {
	root := t.TempDir()
	writeSamplePkg(t, root, "pkg", "gamma", "provides deterministic gamma helpers for catalog tests.")
	stale := "# stale catalog\n"
	readme := filepath.Join(root, "pkg", "README.md")
	if err := fileutil.WriteFile(readme, []byte(stale), paths.FilePerm644); err != nil {
		t.Fatalf("write stale: %v", err)
	}

	res, err := Sync(root, SyncOptions{Targets: []string{TargetPkg}, DryRun: true})
	if err != nil {
		t.Fatalf("Sync dry-run: %v", err)
	}
	if !res.DryRun || len(res.WouldUpdate) != 1 {
		t.Fatalf("expected dry-run would-update, got %#v", res)
	}

	got, err := fileutil.ReadFile(readme)
	if err != nil {
		t.Fatalf("read after dry-run: %v", err)
	}
	if string(got) != stale {
		t.Fatalf("dry-run mutated README.md")
	}
}

func TestSyncRefusesSymlinkedREADME(t *testing.T) {
	root := t.TempDir()
	writeSamplePkg(t, root, "pkg", "delta", "provides deterministic delta helpers for catalog tests.")
	outside := filepath.Join(root, "outside.md")
	if err := fileutil.WriteFile(outside, []byte("outside\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	readme := filepath.Join(root, "pkg", "README.md")
	if err := os.Symlink(outside, readme); err != nil {
		t.Fatalf("symlink readme: %v", err)
	}

	_, err := Sync(root, SyncOptions{Targets: []string{TargetPkg}})
	if err == nil {
		t.Fatal("expected symlink refusal")
	}
	if !strings.Contains(err.Error(), "symlinked README") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSyncRefusesCredentialClobber(t *testing.T) {
	root := t.TempDir()
	writeSamplePkg(t, root, "internal", "codegen", "provides deterministic codegen helpers for catalog tests.")
	credPath := paths.CredentialsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(credPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cred dir: %v", err)
	}
	if err := fileutil.WriteFile(credPath, []byte("secret\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write creds: %v", err)
	}

	// Force a write-target validation failure by including credentials in the planned set via SyncOptions.ExtraWriteGuards.
	_, err := Sync(root, SyncOptions{
		Targets:          []string{TargetInternal},
		ExtraWriteGuards: []string{credPath},
	})
	if err == nil {
		t.Fatal("expected credential refusal")
	}
	if !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIgnoresAppleDoubleAndSymlinkedGoFiles(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "sample")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "a.go"), []byte("// Package sample provides deterministic test behavior.\npackage sample\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write a.go: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "._a.go"), []byte("junk"), paths.FilePerm644); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}
	outside := filepath.Join(root, "outside.go")
	if err := fileutil.WriteFile(outside, []byte("// Package sample leaked symlink doc.\npackage sample\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(pkgDir, "0_link.go")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	info, err := inspectPackage(filepath.Join(root, "pkg"), "sample", "github.com/zqk-os/zqk/pkg")
	if err != nil {
		t.Fatalf("inspectPackage: %v", err)
	}
	if info.ImplCount != 1 || info.TestCount != 0 {
		t.Fatalf("counts = %d+%d, want 1+0", info.ImplCount, info.TestCount)
	}
	if !strings.Contains(info.Description, "Deterministic test behavior") {
		t.Fatalf("description = %q", info.Description)
	}
}

func TestAtomicWriteMode0600(t *testing.T) {
	root := t.TempDir()
	writeSamplePkg(t, root, "pkg", "epsilon", "implements epsilon helpers for catalog mode tests.")
	if _, err := Sync(root, SyncOptions{Targets: []string{TargetPkg}}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "pkg", "README.md"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 0600", got)
	}
}
