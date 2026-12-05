package docman

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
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

func TestVerifier_PathFilter(t *testing.T) {
	tmpDir := t.TempDir()
	ctx := context.Background()

	alphaRel := "docs/architecture/alpha.md"
	betaRel := "docs/architecture/beta.md"
	gammaRel := "docs/guides/gamma.md"

	writeDoc := func(rel, content string) (string, int64) {
		t.Helper()
		full := filepath.Join(tmpDir, rel)
		if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir failed for %s: %v", rel, err)
		}
		if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write failed for %s: %v", rel, err)
		}
		sum := sha256.Sum256([]byte(content))
		return hex.EncodeToString(sum[:]), int64(len(content))
	}

	alphaHash, alphaSize := writeDoc(alphaRel, "# Alpha\nSealed alpha content.")
	betaHash, betaSize := writeDoc(betaRel, "# Beta\nSealed beta content.")
	_, _ = writeDoc(gammaRel, "# Gamma\nUnsealed gamma content.")

	mockStorage := newMockDocStorageProvider()
	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-ALPHA-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   alphaRel,
		"content_hash":         alphaHash,
		"content_size":         alphaSize,
	})
	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-BETA-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   betaRel,
		"content_hash":         betaHash,
		"content_size":         betaSize,
	})
	_ = mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-GAMMA-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   gammaRel,
	})

	verifier := NewVerifier(mockStorage, tmpDir)

	// 1. Single path filter checks only alpha (ignores unsealed gamma)
	resSingle, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{alphaRel},
	})
	if err != nil {
		t.Fatalf("single path verify error: %v", err)
	}
	if resSingle.TotalChecked != 1 || resSingle.Passed != 1 || len(resSingle.Violations) != 0 {
		t.Fatalf("unexpected single path result: %+v", resSingle)
	}

	// 2. ./-prefixed relative path normalizes cleanly
	resDotRel, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{"./" + alphaRel},
	})
	if err != nil {
		t.Fatalf("./-prefixed path verify error: %v", err)
	}
	if resDotRel.TotalChecked != 1 || resDotRel.Passed != 1 || len(resDotRel.Violations) != 0 {
		t.Fatalf("unexpected ./-prefixed path result: %+v", resDotRel)
	}

	// 3. Absolute path inside projectRoot normalizes to workspace-relative POSIX path
	resAbs, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{filepath.Join(tmpDir, alphaRel)},
	})
	if err != nil {
		t.Fatalf("absolute path verify error: %v", err)
	}
	if resAbs.TotalChecked != 1 || resAbs.Passed != 1 || len(resAbs.Violations) != 0 {
		t.Fatalf("unexpected absolute path result: %+v", resAbs)
	}

	// 4. Comma-separated and repeatable paths with deduplication
	resMulti, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths: []string{alphaRel + ", ./" + betaRel, alphaRel},
	})
	if err != nil {
		t.Fatalf("multi path verify error: %v", err)
	}
	if resMulti.TotalChecked != 2 || resMulti.Passed != 2 || len(resMulti.Violations) != 0 {
		t.Fatalf("unexpected multi path result: %+v", resMulti)
	}

	// 5. Fail-closed on unregistered path (mixed with unsealed gamma + AutoSeal must NOT mutate gamma)
	_, err = verifier.Verify(ctx, "debug", VerifyOptions{
		Paths:    []string{gammaRel, "docs/architecture/unregistered.md"},
		AutoSeal: true,
	})
	if err == nil {
		t.Fatalf("expected error for unregistered path, got nil")
	}
	if !strings.Contains(err.Error(), "docs/architecture/unregistered.md") {
		t.Fatalf("expected error to name unregistered path, got: %v", err)
	}
	gammaObj, readErr := mockStorage.Read(ctx, nil, "DOC-GAMMA-001")
	if readErr != nil {
		t.Fatalf("failed reading gamma doc: %v", readErr)
	}
	if _, hasHash := gammaObj["content_hash"]; hasHash {
		t.Fatalf("expected gamma to remain unmutated on fail-closed path error, got: %+v", gammaObj)
	}

	// 6. --path + --auto-seal seals targeted unsealed gamma doc
	resSeal, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Paths:    []string{gammaRel},
		AutoSeal: true,
	})
	if err != nil {
		t.Fatalf("path auto-seal error: %v", err)
	}
	if resSeal.TotalChecked != 1 || resSeal.AutoSealed != 1 || resSeal.Passed != 1 || len(resSeal.Violations) != 0 {
		t.Fatalf("unexpected path auto-seal result: %+v", resSeal)
	}

	// 7. Empty/whitespace-only path filter fails closed
	if _, err := verifier.Verify(ctx, "debug", VerifyOptions{Paths: []string{" , "}}); err == nil {
		t.Fatalf("expected error for empty/whitespace-only Paths, got nil")
	}
}
