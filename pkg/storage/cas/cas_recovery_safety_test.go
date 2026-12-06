package cas

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupCASRecoveryTestKindDir(t *testing.T, projectRoot, kind string, mappings map[string]string) string {
	t.Helper()
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == "" {
		dirName = "audit"
	}
	kindDir := filepath.Join(processDir, dirName)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(kindDir, "."+kind+".index")
	indexData := map[string]any{
		objects.FieldKeyVersion: "1.0",
		objects.FieldKeyKind:    kind,
		"mappings":              mappings,
	}
	data, err := json.MarshalIndent(indexData, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(indexPath, data, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	return kindDir
}

func TestRecoverCASObject_BlocksHashAndObjectIDTraversal(t *testing.T) {
	projectRoot := t.TempDir()
	secretPath := filepath.Join(projectRoot, "outside.yaml")
	if err := fileutil.WriteFile(secretPath, []byte("secret: true\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	setupCASRecoveryTestKindDir(t, projectRoot, "audit_event", map[string]string{
		"AUD-HASH-ESC":     "../../outside",
		"../../../outside": testCASHash64,
	})

	opts := &CASRecoveryOptions{
		RecreateFromIDBased:      true,
		RemoveFromIndexIfMissing: false,
	}

	if _, err := RecoverCASObject(context.Background(), projectRoot, "AUD-HASH-ESC", "audit_event", opts, nil); err == nil {
		t.Fatal("expected error for traversal hash in index")
	}

	if _, err := RecoverCASObject(context.Background(), projectRoot, "../../../outside", "audit_event", opts, nil); err == nil {
		t.Fatal("expected error for traversal objectID in ID-based fallback")
	}
}

func TestRecoverCASObject_WritesNewHashFileBeforeIndexUpdate(t *testing.T) {
	projectRoot := t.TempDir()
	kindDir := setupCASRecoveryTestKindDir(t, projectRoot, "audit_event", map[string]string{
		"AUD-1": testCASHash64,
	})

	// Write an ID-based YAML file whose hash differs from testCASHash64.
	idFile := filepath.Join(kindDir, "AUD-1.yaml")
	if err := fileutil.WriteFile(idFile, []byte("id: AUD-1\nstatus: ok\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	var fileExistedAtEnqueue bool
	opts := &CASRecoveryOptions{
		RecreateFromIDBased:      true,
		RemoveFromIndexIfMissing: false,
		EnqueueIndexUpdate: func(kind, objectID, hash string, _ *filecas.ContentAddressableStorage) error {
			newHashFile := filepath.Join(kindDir, hash+".yaml")
			if _, err := fileutil.Stat(newHashFile); err == nil {
				fileExistedAtEnqueue = true
			}
			return nil
		},
	}

	res, err := RecoverCASObject(context.Background(), projectRoot, "AUD-1", "audit_event", opts, nil)
	if err != nil {
		t.Fatalf("RecoverCASObject failed: %v", err)
	}
	if !res.Success || res.Action != "recreated" {
		t.Fatalf("expected recreated success, got %+v", res)
	}
	if !fileExistedAtEnqueue {
		t.Fatal("expected new hash file to be persisted BEFORE EnqueueIndexUpdate was called")
	}
}

func TestRecoverCASKindAndValidateCASIndex_NilCtxSortedAndTraversalSafe(t *testing.T) {
	projectRoot := t.TempDir()
	setupCASRecoveryTestKindDir(t, projectRoot, "audit_event", map[string]string{
		"AUD-Z":   testCASHash64,
		"AUD-A":   testCASHash64,
		"AUD-ESC": "../../outside",
	})

	issues, err := ValidateCASIndex(projectRoot, "audit_event")
	if err != nil {
		t.Fatalf("ValidateCASIndex failed: %v", err)
	}
	if len(issues) != 3 {
		t.Fatalf("expected 3 validation issues, got %d", len(issues))
	}
	if issues[0].ObjectID != "AUD-A" || issues[1].ObjectID != "AUD-ESC" || issues[2].ObjectID != "AUD-Z" {
		t.Fatalf("expected sorted validation issues [AUD-A AUD-ESC AUD-Z], got [%s %s %s]",
			issues[0].ObjectID, issues[1].ObjectID, issues[2].ObjectID)
	}
	if issues[1].Error == nil {
		t.Fatal("expected traversal hash issue to carry validation error")
	}

	// Nil ctx must not panic.
	opts := &CASRecoveryOptions{
		RecreateFromIDBased:      false,
		RemoveFromIndexIfMissing: false,
	}
	results, err := RecoverCASKind(nil, projectRoot, "audit_event", opts, nil) //nolint:staticcheck // intentionally testing nil ctx guard
	if err != nil {
		t.Fatalf("RecoverCASKind(nil) failed: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 recovery results, got %d", len(results))
	}
	if results[0].ObjectID != "AUD-A" || results[1].ObjectID != "AUD-ESC" || results[2].ObjectID != "AUD-Z" {
		t.Fatalf("expected sorted recovery results [AUD-A AUD-ESC AUD-Z], got [%s %s %s]",
			results[0].ObjectID, results[1].ObjectID, results[2].ObjectID)
	}
}
