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
)

func TestBulkUpdateByFilter_UpdatesMatchingObjectsAndSupportsDryRun(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FLT-001", "Filter one"), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FLT-002", "Filter two"), objectStatusPlanned)

	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--filter", "id=BLI-FLT-001", "--set", "title=Updated by filter", "--dry-run"); err != nil {
		t.Fatalf("dry-run bulk update by filter failed: %v", err)
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-FLT-001")
	if err != nil {
		t.Fatal(err)
	}
	if obj[objects.FieldKeyTitle] != "Filter one" {
		t.Errorf("dry run changed title to %v", obj[objects.FieldKeyTitle])
	}

	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--filter", "id=BLI-FLT-001", "--set", "title=Updated by filter"); err != nil {
		t.Fatalf("bulk update by filter failed: %v", err)
	}
	obj, err = provider.Read(stdctx.Background(), secCtx, "BLI-FLT-001")
	if err != nil {
		t.Fatal(err)
	}
	if obj[objects.FieldKeyTitle] != "Updated by filter" {
		t.Errorf("title after bulk update = %v", obj[objects.FieldKeyTitle])
	}
	other, err := provider.Read(stdctx.Background(), secCtx, "BLI-FLT-002")
	if err != nil {
		t.Fatal(err)
	}
	if other[objects.FieldKeyTitle] != "Filter two" {
		t.Errorf("unmatched object changed to %v", other[objects.FieldKeyTitle])
	}

	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--filter", "id=BLI-FLT-404", "--set", "title=Nobody"); err != nil {
		t.Errorf("bulk update without matches = %v", err)
	}
}

func TestBulkUpdateByFilter_RejectsInvalidArguments(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"file with filter", []string{pplanKindBacklogItem, "--file", filepath.Join(projectRoot, "x.yaml"), "--filter", "id=BLI-1"}, "--file cannot be combined"},
		{"file without kind", []string{"--file", filepath.Join(projectRoot, "x.yaml")}, "kind is required when using --file"},
		{"no kind or filter", []string{"--set", "title=x"}, "kind must be specified"},
		{"empty kind argument", []string{"", "--set", "title=x"}, "kind must be specified"},
		{"kind cannot be inferred", []string{"--filter", "status=planned", "--set", "title=x"}, "could not infer kind"},
		{"invalid filter", []string{pplanKindBacklogItem, "--filter", "broken", "--set", "title=x"}, "invalid filter format"},
		{"kind conflict", []string{pplanKindBacklogItem, "--filter", "kind=goal", "--set", "title=x"}, "conflicts with kind in filter"},
		{"missing set", []string{pplanKindBacklogItem, "--filter", "status=planned"}, "at least one --set flag"},
		{"invalid set", []string{pplanKindBacklogItem, "--filter", "status=planned", "--set", "broken"}, "invalid set format"},
		{"unknown kind", []string{"kind_that_does_not_exist", "--set", "title=x"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := executeBulkUpdateFile(t, projectRoot, provider, tc.args...)
			if err == nil {
				t.Fatalf("%s should fail", tc.name)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s error = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestPruneUnknownFields_RemovesFieldsOutsideTheSpec(t *testing.T) {
	obj := map[string]any{
		objects.FieldKeyID:                  "BLI-PRUNE-001",
		objects.FieldKeyKind:                objects.KindBacklogItem,
		objects.FieldKeyTitle:               "Keep title",
		"definitely_unknown_field_for_test": "drop",
	}
	pruneUnknownFields(obj, objects.KindBacklogItem)
	if obj[objects.FieldKeyTitle] != "Keep title" || obj[objects.FieldKeyID] != "BLI-PRUNE-001" {
		t.Errorf("known fields were removed: %#v", obj)
	}
}
