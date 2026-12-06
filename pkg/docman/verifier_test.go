package docman

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifier_VerifyAndAutoSeal(t *testing.T) {
	tmpDir := t.TempDir()
	relDoc := "docs/architecture/test_doc.md"
	fullDocPath := filepath.Join(tmpDir, relDoc)
	if err := fileutil.MkdirAll(filepath.Dir(fullDocPath), paths.DirPerm750); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	content := "# Architecture Title\nOriginal content line."
	if err := fileutil.WriteFile(fullDocPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write doc: %v", err)
	}

	h := sha256.Sum256([]byte(content))
	correctHash := hex.EncodeToString(h[:])
	correctSize := int64(len(content))

	mockStorage := newMockDocStorageProvider()

	// 1. Unsealed active doc
	doc1 := map[string]any{
		objects.FieldKeyID:     "DOC-TEST-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: "active",
		objects.FieldKeyPath:   relDoc,
	}
	_ = mockStorage.Create(context.Background(), nil, doc1)

	verifier := NewVerifier(mockStorage, tmpDir)

	// Verify unsealed without auto-seal -> should report unsealed
	res, err := verifier.Verify(context.Background(), "debug", VerifyOptions{
		IDs: []string{"DOC-TEST-001"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Unsealed != 1 || len(res.Violations) != 1 {
		t.Fatalf("expected 1 unsealed violation, got res: %+v", res)
	}

	// Verify with auto-seal -> should seal and pass
	resAuto, err := verifier.Verify(context.Background(), "debug", VerifyOptions{
		IDs:      []string{"DOC-TEST-001"},
		AutoSeal: true,
	})
	if err != nil {
		t.Fatalf("unexpected error during auto-seal: %v", err)
	}
	if resAuto.AutoSealed != 1 || resAuto.Passed != 1 || len(resAuto.Violations) != 0 {
		t.Fatalf("expected auto-seal success, got: %+v", resAuto)
	}

	// Verify the object in storage now has hash and size
	updatedObj, err := mockStorage.Read(context.Background(), nil, "DOC-TEST-001")
	if err != nil {
		t.Fatalf("failed to read updated doc: %v", err)
	}
	if updatedObj["content_hash"] != correctHash {
		t.Errorf("expected hash %s, got %v", correctHash, updatedObj["content_hash"])
	}
	if updatedObj["content_size"] != correctSize {
		t.Errorf("expected size %d, got %v", correctSize, updatedObj["content_size"])
	}

	// Tamper file content to create drift
	tamperedContent := "# Architecture Title\nTampered line."
	if err := fileutil.WriteFile(fullDocPath, []byte(tamperedContent), paths.FilePerm644); err != nil {
		t.Fatalf("failed to tamper doc: %v", err)
	}

	// Verify drift detection without auto-seal
	resDrift, err := verifier.Verify(context.Background(), "debug", VerifyOptions{
		IDs: []string{"DOC-TEST-001"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resDrift.Drifted != 1 || len(resDrift.Violations) == 0 {
		t.Fatalf("expected drift violation, got: %+v", resDrift)
	}
}

func TestVerifier_ArchiveMissingAndDryRun(t *testing.T) {
	tmpDir := t.TempDir()
	existingRel := "docs/architecture/existing_doc.md"
	missingRel := "docs/architecture/deleted_doc.md"
	fullExisting := filepath.Join(tmpDir, existingRel)
	if err := fileutil.MkdirAll(filepath.Dir(fullExisting), paths.DirPerm750); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	content := "# Existing Doc\nStill present on disk."
	if err := fileutil.WriteFile(fullExisting, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write existing doc: %v", err)
	}
	h := sha256.Sum256([]byte(content))
	existingHash := hex.EncodeToString(h[:])
	existingSize := int64(len(content))

	mockStorage := newMockDocStorageProvider()
	ctx := context.Background()

	existingID := "DOC-EXIST-001"
	missingID := "DOC-MISS-001"

	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     existingID,
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   existingRel,
		"content_hash":         existingHash,
		"content_size":         existingSize,
	})
	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     missingID,
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   missingRel,
		"content_hash":         existingHash,
		"content_size":         existingSize,
	})

	verifier := NewVerifier(mockStorage, tmpDir)

	// 1. Default read-only mode: missing target reported as violation, NOT mutated
	resDefault, err := verifier.Verify(ctx, "debug", VerifyOptions{})
	if err != nil {
		t.Fatalf("default verify error: %v", err)
	}
	if resDefault.TotalChecked != 2 || resDefault.Passed != 1 || resDefault.Missing != 1 || len(resDefault.Violations) != 1 {
		t.Fatalf("unexpected default verify result: %+v", resDefault)
	}
	if resDefault.ArchivedMissing != 0 || len(resDefault.DryRunArchiveIDs) != 0 {
		t.Fatalf("expected zero archive actions in default mode, got: %+v", resDefault)
	}
	missingObj, _ := mockStorage.Read(ctx, nil, missingID)
	if missingObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Fatalf("expected missing doc status to remain active in default mode, got %v", missingObj[objects.FieldKeyStatus])
	}

	// 2. Negative/boundary case: --dry-run without --archive-missing behaves safely without mutating
	resDryOnly, err := verifier.Verify(ctx, "debug", VerifyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run only verify error: %v", err)
	}
	if resDryOnly.Missing != 1 || len(resDryOnly.Violations) != 1 || resDryOnly.ArchivedMissing != 0 || len(resDryOnly.DryRunArchiveIDs) != 0 {
		t.Fatalf("unexpected dry-run only result: %+v", resDryOnly)
	}
	missingObj, _ = mockStorage.Read(ctx, nil, missingID)
	if missingObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Fatalf("expected missing doc status to remain active with dry-run only, got %v", missingObj[objects.FieldKeyStatus])
	}

	// 3. --archive-missing --dry-run: reports candidate missing entry, status remains unchanged
	resDryArchive, err := verifier.Verify(ctx, "debug", VerifyOptions{
		ArchiveMissing: true,
		DryRun:         true,
	})
	if err != nil {
		t.Fatalf("archive-missing dry-run error: %v", err)
	}
	if resDryArchive.Missing != 1 || resDryArchive.ArchivedMissing != 0 || len(resDryArchive.DryRunArchiveIDs) != 1 || resDryArchive.DryRunArchiveIDs[0] != missingID {
		t.Fatalf("unexpected archive-missing dry-run result: %+v", resDryArchive)
	}
	if len(resDryArchive.Violations) != 1 {
		t.Fatalf("expected violation preserved during dry-run, got: %+v", resDryArchive.Violations)
	}
	missingObj, _ = mockStorage.Read(ctx, nil, missingID)
	if missingObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Fatalf("expected missing doc status to remain active after dry-run, got %v", missingObj[objects.FieldKeyStatus])
	}

	// 4. --archive-missing: archives missing-target entry, leaves existing entry active, clears violation
	resArchive, err := verifier.Verify(ctx, "debug", VerifyOptions{
		ArchiveMissing: true,
	})
	if err != nil {
		t.Fatalf("archive-missing error: %v", err)
	}
	if resArchive.Missing != 1 || resArchive.ArchivedMissing != 1 || len(resArchive.ArchivedMissingIDs) != 1 || resArchive.ArchivedMissingIDs[0] != missingID {
		t.Fatalf("unexpected archive-missing result: %+v", resArchive)
	}
	if len(resArchive.Violations) != 0 {
		t.Fatalf("expected 0 remaining violations after archiving missing target, got: %+v", resArchive.Violations)
	}
	missingObj, _ = mockStorage.Read(ctx, nil, missingID)
	if missingObj[objects.FieldKeyStatus] != objects.ObjectStatusArchived {
		t.Fatalf("expected missing doc status to be archived, got %v", missingObj[objects.FieldKeyStatus])
	}
	existingObj, _ := mockStorage.Read(ctx, nil, existingID)
	if existingObj[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Fatalf("expected existing doc status to remain active, got %v", existingObj[objects.FieldKeyStatus])
	}

	// 5. Subsequent Verify skips newly archived entry with 0 violations
	resAfter, err := verifier.Verify(ctx, "debug", VerifyOptions{})
	if err != nil {
		t.Fatalf("subsequent verify error: %v", err)
	}
	if resAfter.TotalChecked != 1 || resAfter.Passed != 1 || resAfter.Missing != 0 || resAfter.SkippedArchived != 1 || len(resAfter.Violations) != 0 {
		t.Fatalf("expected subsequent verify to skip archived entry cleanly, got: %+v", resAfter)
	}
}

func TestVerifier_Verify_PathsFilter(t *testing.T) {
	tmpDir := t.TempDir()

	docARel := "docs/architecture/a.md"
	docBRel := "docs/guides/b.md"
	fullA := filepath.Join(tmpDir, docARel)
	fullB := filepath.Join(tmpDir, docBRel)

	for _, full := range []string{fullA, fullB} {
		if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
	}

	contentA := "# Doc A\nAlpha"
	contentB := "# Doc B\nBeta"
	if err := fileutil.WriteFile(fullA, []byte(contentA), paths.FilePerm644); err != nil {
		t.Fatalf("write A failed: %v", err)
	}
	if err := fileutil.WriteFile(fullB, []byte(contentB), paths.FilePerm644); err != nil {
		t.Fatalf("write B failed: %v", err)
	}

	hashA := sha256.Sum256([]byte(contentA))
	hashB := sha256.Sum256([]byte(contentB))

	mockStorage := newMockDocStorageProvider()
	ctx := context.Background()

	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-PATH-A",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   docARel,
		"content_hash":         hex.EncodeToString(hashA[:]),
		"content_size":         int64(len(contentA)),
	})
	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-PATH-B",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   docBRel,
		"content_hash":         hex.EncodeToString(hashB[:]),
		"content_size":         int64(len(contentB)),
	})

	verifier := NewVerifier(mockStorage, tmpDir)

	// 1. Single path with leading ./ normalizes cleanly and verifies only doc A
	resSingle, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{"./docs/architecture/a.md"},
	})
	if err != nil {
		t.Fatalf("single path verify error: %v", err)
	}
	if resSingle.TotalChecked != 1 || resSingle.Passed != 1 || len(resSingle.Violations) != 0 {
		t.Fatalf("expected 1 checked / 1 passed for single path, got: %+v", resSingle)
	}

	// 2. Comma-separated paths verify both docs
	resCSV, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{"docs/architecture/a.md, docs/guides/b.md"},
	})
	if err != nil {
		t.Fatalf("csv path verify error: %v", err)
	}
	if resCSV.TotalChecked != 2 || resCSV.Passed != 2 {
		t.Fatalf("expected 2 checked / 2 passed for csv paths, got: %+v", resCSV)
	}

	// 3. Unmatched path checks 0 entries cleanly
	resUnmatched, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{"docs/nonexistent.md"},
	})
	if err != nil {
		t.Fatalf("unmatched path verify error: %v", err)
	}
	if resUnmatched.TotalChecked != 0 || resUnmatched.Passed != 0 {
		t.Fatalf("expected 0 checked for unmatched path, got: %+v", resUnmatched)
	}
}
