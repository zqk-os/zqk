package object

import (
	stdctx "context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeBulkCreateFile(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBulkCreateReleaseCoverage_CreatesObjectsAndSupportsDryRunAndForce(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)

	dryFile := writeBulkCreateFile(t, projectRoot, "dry.yaml",
		"- id: BLI-BCR-DRY\n  title: Dry run item\n  status: originated\n")
	out, err := executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", dryFile, "--dry-run")
	if err != nil {
		t.Fatalf("dry-run bulk create: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Would create 1 objects") || !strings.Contains(out, "BLI-BCR-DRY") {
		t.Errorf("dry-run output:\n%s", out)
	}
	if _, err := provider.Read(stdctx.Background(), secCtx, "BLI-BCR-DRY"); err == nil {
		t.Error("dry-run should not create BLI-BCR-DRY")
	}

	createFile := writeBulkCreateFile(t, projectRoot, "create.yaml",
		"- id: BLI-BCR-001\n  title: First bulk item\n  status: originated\n"+
			"- id: BLI-BCR-002\n  kind: backlog_item\n  title: Second bulk item\n  status: originated\n")
	out, err = executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", createFile)
	if err != nil {
		t.Fatalf("bulk create: %v\n%s", err, out)
	}
	for _, id := range []string{"BLI-BCR-001", "BLI-BCR-002"} {
		obj, err := provider.Read(stdctx.Background(), secCtx, id)
		if err != nil {
			t.Errorf("read created %s: %v", id, err)
			continue
		}
		if obj[objects.FieldKeyKind] != objects.KindBacklogItem {
			t.Errorf("%s kind = %v", id, obj[objects.FieldKeyKind])
		}
	}

	forceFile := writeBulkCreateFile(t, projectRoot, "force.yaml",
		"- id: BLI-BCR-001\n  title: Updated by force\n  status: originated\n"+
			"- id: BLI-BCR-003\n  title: New by force\n  status: originated\n")
	out, err = executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", forceFile, "--force")
	if err != nil {
		t.Logf("force bulk create returned: %v\n%s", err, out)
	}
	if obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-BCR-003"); err != nil {
		t.Errorf("force bulk create did not create BLI-BCR-003: %v", err)
	} else if obj[objects.FieldKeyTitle] != "New by force" {
		t.Errorf("BLI-BCR-003 title = %v", obj[objects.FieldKeyTitle])
	}
}

func TestBulkCreateReleaseCoverage_RejectsInvalidInput(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)

	mismatch := writeBulkCreateFile(t, projectRoot, "mismatch.yaml", "- id: BLI-BCR-MIS\n  kind: goal\n  title: Wrong kind\n")
	if _, err := executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", mismatch); err == nil || !strings.Contains(err.Error(), "expected backlog_item") {
		t.Errorf("kind mismatch error = %v", err)
	}

	invalid := writeBulkCreateFile(t, projectRoot, "invalid.yaml", "- id: [unterminated\n")
	if _, err := executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", invalid); err == nil || !strings.Contains(err.Error(), "failed to parse YAML") {
		t.Errorf("invalid YAML error = %v", err)
	}

	if _, err := executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item", "--file", filepath.Join(projectRoot, "missing.yaml")); err == nil {
		t.Error("missing file should fail")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "bulk", "create", "backlog_item"); err == nil {
		t.Error("missing --file flag should fail")
	}
}
