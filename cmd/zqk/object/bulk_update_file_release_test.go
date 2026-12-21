package object

import (
	stdctx "context"
	"path/filepath"
	"strings"
	"testing"

	clitool "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func executeBulkUpdateFile(t *testing.T, projectRoot string, provider storage.ObjectStorageProvider, args ...string) error {
	t.Helper()
	rootCmd := clitool.NewCommandBuilder("zqk").Build()
	rootCmd.AddCommand(NewObjectCmd())
	testCtx := setTestCLIContext(t, rootCmd, projectRoot, provider)
	rootCmd.SetArgs(append([]string{"object", "bulk", "update"}, args...))
	return rootCmd.ExecuteContext(testCtx)
}

func TestBulkUpdateFromFile_AppliesPerObjectUpdates(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FILE-001", "First"), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FILE-002", "Second"), objectStatusPlanned)

	updateFile := filepath.Join(projectRoot, "bulk-update.yaml")
	content := "- id: BLI-FILE-001\n  updates:\n    title: First from file\n" +
		"- id: BLI-FILE-002\n  updates:\n    title: Second from file\n"
	if err := fileutil.WriteStandardFile(updateFile, []byte(content)); err != nil {
		t.Fatal(err)
	}

	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--file", updateFile); err != nil {
		t.Fatalf("bulk update from file failed: %v", err)
	}

	for id, want := range map[string]string{"BLI-FILE-001": "First from file", "BLI-FILE-002": "Second from file"} {
		obj, err := provider.Read(stdctx.Background(), secCtx, id)
		if err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if obj[objects.FieldKeyTitle] != want {
			t.Errorf("%s title = %v, want %q", id, obj[objects.FieldKeyTitle], want)
		}
	}
}

func TestBulkUpdateFromFile_DryRunLeavesObjectsUnchanged(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FILE-DRY", "Original"), objectStatusPlanned)

	updateFile := filepath.Join(projectRoot, "bulk-dry.yaml")
	if err := fileutil.WriteStandardFile(updateFile, []byte("- id: BLI-FILE-DRY\n  updates:\n    title: Changed\n")); err != nil {
		t.Fatal(err)
	}
	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--file", updateFile, "--dry-run"); err != nil {
		t.Fatalf("dry-run bulk update failed: %v", err)
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-FILE-DRY")
	if err != nil {
		t.Fatal(err)
	}
	if obj[objects.FieldKeyTitle] != "Original" {
		t.Errorf("dry run changed title to %v", obj[objects.FieldKeyTitle])
	}
}

func TestBulkUpdateFromFile_ReportsInvalidEntries(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-FILE-OK", "Keep"), objectStatusPlanned)

	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"missing file", "", "failed to read file"},
		{"invalid yaml", "- id: [unterminated\n", "failed to parse YAML"},
		{"missing id", "- updates:\n    title: x\n", "bulk update failed with 1 errors"},
		{"missing updates", "- id: BLI-FILE-OK\n", "bulk update failed with 1 errors"},
		{"unknown object", "- id: BLI-FILE-MISSING\n  updates:\n    title: x\n", "bulk update failed with 1 errors"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(projectRoot, strings.ReplaceAll(tc.name, " ", "-")+".yaml")
			if tc.name != "missing file" {
				if err := fileutil.WriteStandardFile(path, []byte(tc.content)); err != nil {
					t.Fatal(err)
				}
			}
			err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--file", path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}

	emptyFile := filepath.Join(projectRoot, "empty.yaml")
	if err := fileutil.WriteStandardFile(emptyFile, []byte("[]\n")); err != nil {
		t.Fatal(err)
	}
	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--file", emptyFile); err != nil {
		t.Fatalf("empty entry list should succeed: %v", err)
	}

	if err := executeBulkUpdateFile(t, projectRoot, provider, pplanKindBacklogItem, "--file", emptyFile, "--set", "title=x"); err == nil || !strings.Contains(err.Error(), "--file cannot be combined with --filter or --set") {
		t.Fatalf("--file combined with --set error = %v", err)
	}
	if err := executeBulkUpdateFile(t, projectRoot, provider, "--file", emptyFile); err == nil || !strings.Contains(err.Error(), "kind is required when using --file") {
		t.Fatalf("missing kind error = %v", err)
	}

	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-FILE-OK")
	if err != nil {
		t.Fatal(err)
	}
	if obj[objects.FieldKeyTitle] != "Keep" {
		t.Errorf("invalid entries changed title to %v", obj[objects.FieldKeyTitle])
	}
}
