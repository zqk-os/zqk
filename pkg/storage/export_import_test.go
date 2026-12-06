package storage_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestExportObjects_Empty(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	st := setupFileStorageForExportImport(t)

	filter := storage.ListFilter{Kind: "backlog_item", Limit: 10}
	data, err := storage.ExportObjects(ctx, st, secCtx, storageCtx, filter, storage.ExportFormatYAML)
	if err != nil {
		t.Fatalf("ExportObjects: %v", err)
	}
	if len(data) == 0 {
		t.Error("expected non-empty YAML (e.g. [] or ---)")
	}
	objects, err := storage.UnmarshalImportForTest(data, storage.ExportFormatYAML)
	if err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	if len(objects) != 0 {
		t.Errorf("expected 0 objects from empty export, got %d", len(objects))
	}
}

// TestExportImport_EmptyRoundTrip exports an empty list then imports it (create_only).
// Full round-trip with created objects requires a test env with object specs (e.g. backlog_item).
func TestExportImport_EmptyRoundTrip(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	st := setupFileStorageForExportImport(t)

	filter := storage.ListFilter{Kind: "backlog_item", Limit: 100}
	exported, err := storage.ExportObjects(ctx, st, secCtx, storageCtx, filter, storage.ExportFormatYAML)
	if err != nil {
		t.Fatalf("ExportObjects: %v", err)
	}

	result, err := storage.ImportObjects(ctx, st, secCtx, exported, storage.ExportFormatYAML, storage.ImportOptions{Mode: storage.ImportModeCreateOnly})
	if err != nil {
		t.Fatalf("ImportObjects: %v", err)
	}
	if result.Created != 0 || result.Failed != 0 {
		t.Errorf("ImportObjects: created=%d failed=%d (expected 0, 0)", result.Created, result.Failed)
	}
}

func TestImportObjects_ValidateOnly(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	st := setupFileStorageForExportImport(t)

	data := []byte("[]")
	result, err := storage.ImportObjects(ctx, st, secCtx, data, storage.ExportFormatYAML, storage.ImportOptions{ValidateOnly: true})
	if err != nil {
		t.Fatalf("ImportObjects: %v", err)
	}
	if result.Skipped != 0 {
		t.Errorf("ImportObjects validate_only: got Skipped=%d", result.Skipped)
	}
}

func TestImportObjects_RejectsPathSeparatorIDs(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	payload := []byte(`- id: GOAL-../../../../outside_id
  kind: goal
  title: Hostile ID
  description: Hostile description long enough for validation.
  status: proposed
`)
	for _, opts := range []storage.ImportOptions{
		{Mode: storage.ImportModeCreateOnly},
		{Mode: storage.ImportModeUpsert},
		{ValidateOnly: true},
	} {
		res, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatYAML, opts)
		if err == nil {
			t.Fatalf("expected error for hostile ID with opts=%+v, got nil", opts)
		}
		if res == nil || res.Failed != 1 || len(res.Errors) != 1 {
			t.Fatalf("expected 1 recorded failure for opts=%+v, got %+v", opts, res)
		}
		if !strings.Contains(res.Errors[0].Message, "path separators") {
			t.Errorf("expected path separator message, got %q", res.Errors[0].Message)
		}
	}
}

func TestImportObjects_StripsProvenanceOnUpsertAndCreateOnly(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	payload := []byte(`- id: GOAL-PROV-1639-001
  kind: goal
  title: Provenance round trip goal
  description: Valid description long enough for schema validation.
  status: proposed
  created_at: "2025-01-01T00:00:00Z"
  updated_at: "2025-01-02T00:00:00Z"
  created_by: ACC-SOURCE-PROJECT
  updated_by: ACC-SOURCE-PROJECT
`)

	res, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatYAML, storage.ImportOptions{
		Mode: storage.ImportModeCreateOnly,
	})
	if err != nil {
		t.Fatalf("create_only import with provenance failed: %v", err)
	}
	if res.Created != 1 || res.Skipped != 0 || res.Failed != 0 {
		t.Fatalf("unexpected create_only result: %+v", res)
	}

	// Second create_only skips existing cleanly.
	resSkip, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatYAML, storage.ImportOptions{
		Mode: storage.ImportModeCreateOnly,
	})
	if err != nil {
		t.Fatalf("second create_only failed: %v", err)
	}
	if resSkip.Created != 0 || resSkip.Skipped != 1 || resSkip.Failed != 0 || len(resSkip.SkippedItems) != 1 {
		t.Fatalf("unexpected skip result: %+v", resSkip)
	}

	// Upsert updates existing object without tripping provenance mutation guard.
	resUpsert, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatYAML, storage.ImportOptions{
		Mode: storage.ImportModeUpsert,
	})
	if err != nil {
		t.Fatalf("upsert import with provenance failed: %v", err)
	}
	if resUpsert.Updated != 1 || resUpsert.Failed != 0 {
		t.Fatalf("unexpected upsert result: %+v", resUpsert)
	}
}

func TestImportObjects_RejectsOversizedWALPayload_Issue1936(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	// 2 MiB raw description base64-encodes to ~2.7 MiB, exceeding wal.MaxWALLineSize (2 MiB).
	hugeDesc := strings.Repeat("x", 2*1024*1024)
	payload := []byte("- id: GOAL-OVERSIZED-1936-001\n" +
		"  kind: goal\n" +
		"  title: Oversized import goal\n" +
		"  description: " + hugeDesc + "\n" +
		"  status: proposed\n")

	for _, opts := range []storage.ImportOptions{
		{Mode: storage.ImportModeCreateOnly},
		{Mode: storage.ImportModeUpsert},
		{ValidateOnly: true},
	} {
		res, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatYAML, opts)
		if err == nil {
			t.Fatalf("expected WAL max line size error for opts=%+v, got nil", opts)
		}
		if res == nil || res.Failed != 1 || len(res.Errors) != 1 {
			t.Fatalf("expected 1 recorded failure for opts=%+v, got %+v", opts, res)
		}
		if !strings.Contains(res.Errors[0].Message, "exceeds max line size") {
			t.Errorf("expected max line size error for opts=%+v, got %q", opts, res.Errors[0].Message)
		}
		exists, existsErr := st.Exists(ctx, secCtx, "GOAL-OVERSIZED-1936-001")
		if existsErr != nil {
			t.Fatalf("Exists check failed: %v", existsErr)
		}
		if exists {
			t.Fatalf("oversized object must not be persisted to storage for opts=%+v", opts)
		}
	}
}

func TestFileObjectStorage_Create_RejectsOversizedWALPayload_Issue1936(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	obj := map[string]any{
		"id":          "GOAL-CREATE-OVERSIZED-1936-001",
		"kind":        "goal",
		"title":       "Oversized direct create goal",
		"description": strings.Repeat("y", 2*1024*1024),
		"status":      "proposed",
	}
	err := st.Create(ctx, secCtx, obj)
	if err == nil {
		t.Fatal("expected Create to reject oversized WAL payload, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds max line size") {
		t.Fatalf("expected max line size error, got %v", err)
	}
	exists, existsErr := st.Exists(ctx, secCtx, "GOAL-CREATE-OVERSIZED-1936-001")
	if existsErr != nil {
		t.Fatalf("Exists check failed: %v", existsErr)
	}
	if exists {
		t.Fatal("oversized object must not be persisted by Create")
	}
}

// setupFileStorageForExportImport creates storage rooted under a test-scenarios
// path in a temp dir so tests are isolated from actual project data (same
// pattern as cas_check_output_test and scenario_environment).
func setupFileStorageForExportImport(t *testing.T) *storage.FileObjectStorage {
	t.Helper()
	tmpDir := t.TempDir()
	scenarioRoot := filepath.Join(tmpDir, "test-scenarios", "export-import-test")
	storage.SetupTestRootLikeSetupTestEnvironmentForExportTest(t, scenarioRoot)
	testRoot, err := filepath.Abs(scenarioRoot)
	if err != nil {
		t.Fatalf("abs scenario root: %v", err)
	}
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	st, err := storage.NewFileObjectStorageForTest(testRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorage: %v", err)
	}

	t.Cleanup(func() {
		opts := storage.TempProjectTeardown(testRoot, st)
		if err := storage.RunProjectTestTeardown(opts); err != nil {
			t.Logf("project test teardown: %v", err)
		}
	})
	return st
}
