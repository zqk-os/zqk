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

func TestGetAndUpdateReleaseCoverage_ReadAndModifyStoredObjects(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-GETU-001", "Get and update item"), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-GETU-002", "Second get item"), objectStatusPlanned)

	for _, format := range []string{"yaml", "json", "table"} {
		out, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-001", "--format", format)
		if err != nil {
			t.Errorf("get %s: %v\n%s", format, err, out)
			continue
		}
		if !strings.Contains(out, "Get and update item") {
			t.Errorf("get %s output:\n%s", format, out)
		}
	}
	out, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-001,BLI-GETU-002")
	if err != nil {
		t.Errorf("get multiple ids: %v\n%s", err, out)
	} else if !strings.Contains(out, "BLI-GETU-001") || !strings.Contains(out, "BLI-GETU-002") {
		t.Errorf("get multiple ids output:\n%s", out)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "get", "backlog_item", "BLI-GETU-001"); err != nil {
		t.Errorf("get with positional kind: %v\n%s", err, out)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "get"); err == nil {
		t.Error("get without an ID should fail")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-001", "--kind", "not_a_kind"); err == nil {
		t.Error("get with an unknown kind should fail")
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-001", "--kind", "backlog_item", "--write-resolved-sidecar"); err != nil {
		t.Logf("get with sidecar: %v\n%s", err, out)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-001", "--write-resolved-sidecar", "--resolved-sidecar-only"); err != nil {
		t.Logf("get sidecar only: %v\n%s", err, out)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "get", "BLI-GETU-404"); err == nil {
		t.Error("getting a missing object should fail")
	}

	out, err = executeObjectCommand(t, projectRoot, provider, "update", "BLI-GETU-001", "--field", "title=Updated title")
	if err != nil {
		t.Errorf("update title: %v\n%s", err, out)
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-GETU-001")
	if err != nil {
		t.Fatalf("read updated object: %v", err)
	}
	if obj[objects.FieldKeyTitle] != "Updated title" {
		t.Errorf("updated title = %v", obj[objects.FieldKeyTitle])
	}

	updateFile := filepath.Join(projectRoot, "update.yaml")
	if err := fileutil.WriteStandardFile(updateFile, []byte("title: Title from file\n")); err != nil {
		t.Fatal(err)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "update", "BLI-GETU-002", "--file", updateFile); err != nil {
		t.Logf("update from file: %v\n%s", err, out)
	} else if obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-GETU-002"); err == nil && obj[objects.FieldKeyTitle] != "Title from file" {
		t.Errorf("title from file = %v", obj[objects.FieldKeyTitle])
	}

	if out, err := executeObjectCommand(t, projectRoot, provider, "update", "BLI-GETU-001,BLI-GETU-002", "--field", "title=Bulk updated title"); err != nil {
		t.Errorf("update multiple ids: %v\n%s", err, out)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "update", "backlog_item", "BLI-GETU-001", "--data", `{"title":"Title from data"}`); err != nil {
		t.Logf("update from data: %v\n%s", err, out)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "update", "BLI-GETU-404", "--field", "title=Missing"); err == nil {
		t.Error("updating a missing object should fail")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "update", "BLI-GETU-001", "--field", "not-a-pair"); err == nil {
		t.Error("malformed --field should fail")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "update", "--field", "title=No ID"); err == nil {
		t.Error("update without an ID should fail")
	}
}
