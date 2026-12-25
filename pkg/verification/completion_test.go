package verification

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type completionStorageCtx = storage.StorageContext

type completionMockStore struct {
	storage.ObjectStorageProvider
	readObj map[string]any
	readErr error
	listRes *storage.QueryResult
	listErr error
}

func (m *completionMockStore) Read(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error) {
	if m.readErr != nil {
		return nil, m.readErr
	}
	return m.readObj, nil
}

func (m *completionMockStore) List(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *completionStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.listRes, nil
}

func clearCompletionRootEnvs(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.ZQKProjectRoot().Name(), "")
	t.Setenv(zqkenv.ZQKTestRoot().Name(), "")
}

func TestResolveCompletionProjectRoot(t *testing.T) {
	t.Run("prefers ProjectRoot over TestRoot", func(t *testing.T) {
		clearCompletionRootEnvs(t)
		t.Setenv(zqkenv.ProjectRoot().Name(), "/tmp/proj-root")
		t.Setenv(zqkenv.TestRoot().Name(), "/tmp/test-root")
		got, err := ResolveCompletionProjectRoot()
		if err != nil || got != "/tmp/proj-root" {
			t.Fatalf("got (%q, %v), want (/tmp/proj-root, nil)", got, err)
		}
	})

	t.Run("falls back to TestRoot", func(t *testing.T) {
		clearCompletionRootEnvs(t)
		t.Setenv(zqkenv.TestRoot().Name(), "/tmp/test-root")
		got, err := ResolveCompletionProjectRoot()
		if err != nil || got != "/tmp/test-root" {
			t.Fatalf("got (%q, %v), want (/tmp/test-root, nil)", got, err)
		}
	})

	t.Run("errors when both unset", func(t *testing.T) {
		clearCompletionRootEnvs(t)
		if _, err := ResolveCompletionProjectRoot(); err == nil {
			t.Fatal("expected error when project root unset")
		}
	})
}

func TestExtractArtifactRefs(t *testing.T) {
	t.Parallel()

	gotStr := ExtractArtifactRefs([]string{"a.txt", "  ", "b.txt"})
	if len(gotStr) != 2 || gotStr[0] != "a.txt" || gotStr[1] != "b.txt" {
		t.Fatalf("unexpected []string extraction: %v", gotStr)
	}

	gotAny := ExtractArtifactRefs([]any{"a.txt", "", 42, "b.txt"})
	if len(gotAny) != 2 || gotAny[0] != "a.txt" || gotAny[1] != "b.txt" {
		t.Fatalf("unexpected []any extraction: %v", gotAny)
	}

	if gotNil := ExtractArtifactRefs(123); gotNil != nil {
		t.Fatalf("expected nil for unsupported type, got %v", gotNil)
	}
}

func TestComputeTestCaseHash(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	subDir := filepath.Join(root, "sub")
	if err := fileutil.EnsureDir(subDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	fileA := filepath.Join(root, "a.txt")
	fileB := filepath.Join(subDir, "b.txt")
	if err := fileutil.WriteFile(fileA, []byte("alpha"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile a.txt: %v", err)
	}
	if err := fileutil.WriteFile(fileB, []byte("beta"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile b.txt: %v", err)
	}

	h1, err := ComputeTestCaseHash(root, []string{"sub/b.txt", "a.txt"})
	if err != nil {
		t.Fatalf("ComputeTestCaseHash(rel): %v", err)
	}
	h2, err := ComputeTestCaseHash(root, []string{"a.txt", "sub/b.txt"})
	if err != nil {
		t.Fatalf("ComputeTestCaseHash(sorted): %v", err)
	}
	if h1 == "" || h1 != h2 {
		t.Fatalf("expected identical non-empty hashes, got %q and %q", h1, h2)
	}

	if _, err := ComputeTestCaseHash(root, []string{fileA}); err != nil {
		t.Fatalf("ComputeTestCaseHash(abs inside root): %v", err)
	}

	errCases := []struct {
		name      string
		projRoot  string
		artifacts []string
	}{
		{"blank project root", "   ", []string{"a.txt"}},
		{"blank artifact", root, []string{"   "}},
		{"nul byte artifact", root, []string{"bad\x00.txt"}},
		{"relative escape", root, []string{"../escape.txt"}},
		{"absolute escape", root, []string{filepath.Join(outside, "secret.txt")}},
		{"missing file", root, []string{"missing.txt"}},
		{"directory instead of file", root, []string{"sub"}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ComputeTestCaseHash(tc.projRoot, tc.artifacts); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestVerifyTestCaseCompletion(t *testing.T) {
	root := t.TempDir()
	artPath := filepath.Join(root, "proof.txt")
	if err := fileutil.WriteFile(artPath, []byte("verified-data"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	expectedHash, err := ComputeTestCaseHash(root, []string{"proof.txt"})
	if err != nil {
		t.Fatalf("ComputeTestCaseHash: %v", err)
	}

	clearCompletionRootEnvs(t)
	if err := VerifyTestCaseCompletion(map[string]any{}, "TST-1"); err == nil {
		t.Fatal("expected error when project root unset")
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	if err := VerifyTestCaseCompletion(map[string]any{}, "TST-1"); err == nil {
		t.Fatal("expected error when verification_hash missing")
	}
	if err := VerifyTestCaseCompletion(map[string]any{
		objects.FieldKeyVerificationHash: expectedHash,
	}, "TST-1"); err == nil {
		t.Fatal("expected error when verified_artifact_refs missing")
	}
	if err := VerifyTestCaseCompletion(map[string]any{
		objects.FieldKeyVerificationHash:     expectedHash,
		objects.FieldKeyVerifiedArtifactRefs: []string{"missing.txt"},
	}, "TST-1"); err == nil {
		t.Fatal("expected error when artifact missing")
	}
	if err := VerifyTestCaseCompletion(map[string]any{
		objects.FieldKeyVerificationHash:     strings.Repeat("0", 64),
		objects.FieldKeyVerifiedArtifactRefs: []string{"proof.txt"},
	}, "TST-1"); err == nil {
		t.Fatal("expected error on hash mismatch")
	}
	if err := VerifyTestCaseCompletion(map[string]any{
		objects.FieldKeyVerificationHash:     expectedHash,
		objects.FieldKeyVerifiedArtifactRefs: []string{"proof.txt"},
	}, "TST-1"); err != nil {
		t.Fatalf("expected valid test_case verification, got %v", err)
	}
}

func computeExpectedBLIHash(t *testing.T, root string, tcID string, artifacts []string) string {
	t.Helper()
	tcHash, err := ComputeTestCaseHash(root, artifacts)
	if err != nil {
		t.Fatalf("ComputeTestCaseHash: %v", err)
	}
	h := sha256.New()
	h.Write([]byte("TST-EMPTY:\n"))
	h.Write([]byte(tcID + ":" + tcHash + "\n"))
	return hex.EncodeToString(h.Sum(nil))
}

func TestVerifyBacklogItemCompletionAndVerifyObjectCompletion(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(root, "art.txt"), []byte("bli-proof"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	tcHash, err := ComputeTestCaseHash(root, []string{"art.txt"})
	if err != nil {
		t.Fatalf("ComputeTestCaseHash: %v", err)
	}
	bliHash := computeExpectedBLIHash(t, root, "TST-FULL", []string{"art.txt"})

	clearCompletionRootEnvs(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	if _, err := VerifyObjectCompletion(t.Context(), nil, nil, "BLI-1"); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := VerifyObjectCompletion(t.Context(), nil, &completionMockStore{readErr: storage.ErrObjectNotFound}, "BLI-1"); err == nil {
		t.Fatal("expected error for ErrObjectNotFound")
	}
	if _, err := VerifyObjectCompletion(t.Context(), nil, &completionMockStore{readErr: errors.New("io fail")}, "BLI-1"); err == nil {
		t.Fatal("expected error for Read failure")
	}
	if _, err := VerifyObjectCompletion(t.Context(), nil, &completionMockStore{
		readObj: map[string]any{objects.FieldKeyKind: objects.KindGoal},
	}, "GOAL-1"); err == nil {
		t.Fatal("expected error for unsupported kind")
	}

	tcStore := &completionMockStore{
		readObj: map[string]any{
			objects.FieldKeyKind:                 objects.KindTestCase,
			objects.FieldKeyVerificationHash:     tcHash,
			objects.FieldKeyVerifiedArtifactRefs: []string{"art.txt"},
		},
	}
	rep, err := VerifyObjectCompletion(t.Context(), nil, tcStore, "TST-FULL")
	if err != nil || rep.Kind != objects.KindTestCase || rep.ObjectID != "TST-FULL" {
		t.Fatalf("expected TestCase CompletionReport, got rep=%+v err=%v", rep, err)
	}
	tcStore.readObj[objects.FieldKeyVerificationHash] = "bad"
	if _, err := VerifyObjectCompletion(t.Context(), nil, tcStore, "TST-FULL"); err == nil {
		t.Fatal("expected error for failing test_case")
	}

	bliObj := map[string]any{
		objects.FieldKeyKind:             objects.KindBacklogItem,
		objects.FieldKeyVerificationHash: bliHash,
	}
	bliStore := &completionMockStore{
		readObj: bliObj,
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "TST-FULL", objects.FieldKeyVerifiedArtifactRefs: []string{"art.txt"}},
				{objects.FieldKeyID: "TST-EMPTY"},
			},
		},
	}
	repBLI, err := VerifyObjectCompletion(t.Context(), nil, bliStore, "BLI-1")
	if err != nil || repBLI.Kind != objects.KindBacklogItem {
		t.Fatalf("expected BacklogItem CompletionReport, got rep=%+v err=%v", repBLI, err)
	}

	if err := VerifyBacklogItemCompletion(t.Context(), nil, bliStore, map[string]any{}, "BLI-1"); err == nil {
		t.Fatal("expected error for missing BLI verification_hash")
	}
	if err := VerifyBacklogItemCompletion(t.Context(), nil, &completionMockStore{listErr: errors.New("list err")}, bliObj, "BLI-1"); err == nil {
		t.Fatal("expected error for list failure")
	}
	if err := VerifyBacklogItemCompletion(t.Context(), nil, &completionMockStore{listRes: &storage.QueryResult{}}, bliObj, "BLI-1"); err == nil {
		t.Fatal("expected error for empty test cases")
	}
	if err := VerifyBacklogItemCompletion(t.Context(), nil, &completionMockStore{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "TST-BAD", objects.FieldKeyVerifiedArtifactRefs: []string{"missing.txt"}},
			},
		},
	}, bliObj, "BLI-1"); err == nil {
		t.Fatal("expected error for missing artifact in BLI test case")
	}

	clearCompletionRootEnvs(t)
	if err := VerifyBacklogItemCompletion(t.Context(), nil, bliStore, bliObj, "BLI-1"); err == nil {
		t.Fatal("expected error when project root unset during BLI verification")
	}
}
