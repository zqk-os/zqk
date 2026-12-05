package docman

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegisterShippedDocs_EmptyRoot(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("debug")
	if _, _, err := RegisterShippedDocs(context.Background(), "", logger); err == nil {
		t.Errorf("expected error on empty projectRoot")
	}
}

func TestValidateDocEntryYAML(t *testing.T) {
	t.Parallel()
	valid := []byte("title: Valid Doc\ncategory: architecture\n")
	if err := validateDocEntryYAML(valid); err != nil {
		t.Errorf("expected valid YAML, got error: %v", err)
	}

	invalid := []byte("title: [broken: yaml")
	if err := validateDocEntryYAML(invalid); err == nil {
		t.Errorf("expected error on invalid YAML")
	}
}

func TestVerifier_SubtreeFilterAndMissingFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmpDir := t.TempDir()

	mockStorage := newMockDocStorageProvider()

	// Doc pointing to non-existent file
	docMissing := map[string]any{
		objects.FieldKeyID:     "DOC-MISSING-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: "active",
		objects.FieldKeyPath:   "docs/guides/missing.md",
	}
	_ = mockStorage.Create(ctx, nil, docMissing)

	// Doc pointing to real file under architecture
	relArch := "docs/architecture/real.md"
	absArch := filepath.Join(tmpDir, relArch)
	_ = fileutil.MkdirAll(filepath.Dir(absArch), paths.DirPerm750)
	_ = fileutil.WriteFile(absArch, []byte("# Real Title\nBody content."), paths.FilePerm600)

	docArch := map[string]any{
		objects.FieldKeyID:     "DOC-ARCH-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: "active",
		objects.FieldKeyPath:   relArch,
	}
	_ = mockStorage.Create(ctx, nil, docArch)

	verifier := NewVerifier(mockStorage, tmpDir)

	// 1. Test IDs filter with empty IDs mixed in
	resIDs, err := verifier.Verify(ctx, "debug", VerifyOptions{
		IDs: []string{"", "DOC-MISSING-001", "  "},
	})
	if err != nil {
		t.Fatalf("Verify IDs failed: %v", err)
	}
	if resIDs.TotalChecked != 1 || resIDs.Missing != 1 {
		t.Errorf("expected 1 checked and 1 missing, got checked=%d, missing=%d", resIDs.TotalChecked, resIDs.Missing)
	}

	// 2. Test Subtrees filter (matching docs/architecture only)
	resSub, err := verifier.Verify(ctx, "debug", VerifyOptions{
		Subtrees: []string{"docs/architecture"},
	})
	if err != nil {
		t.Fatalf("Verify Subtrees failed: %v", err)
	}
	if resSub.TotalChecked != 1 {
		t.Errorf("expected 1 doc matching docs/architecture, got %d", resSub.TotalChecked)
	}

	// 3. Test ShippedOnly option with empty subtrees
	resShipped, err := verifier.Verify(ctx, "debug", VerifyOptions{
		ShippedOnly: true,
	})
	if err != nil {
		t.Fatalf("Verify ShippedOnly failed: %v", err)
	}
	if resShipped.TotalChecked == 0 {
		t.Errorf("expected non-zero docs checked under ShippedOnly")
	}
}

func TestVerifier_ArchivedFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmpDir := t.TempDir()

	mockStorage := newMockDocStorageProvider()

	// Active doc with valid, sealed file on disk
	relActive := "docs/architecture/active.md"
	absActive := filepath.Join(tmpDir, relActive)
	if err := fileutil.MkdirAll(filepath.Dir(absActive), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(absActive, []byte("# Active Doc\nSealed content."), paths.FilePerm600); err != nil {
		t.Fatalf("write file failed: %v", err)
	}
	activeHash, activeSize, err := storage.ComputeFileIntegrity(absActive)
	if err != nil {
		t.Fatalf("compute integrity failed: %v", err)
	}
	if err := mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-ACTIVE-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   relActive,
		"content_hash":         activeHash,
		"content_size":         activeSize,
	}); err != nil {
		t.Fatalf("create active doc failed: %v", err)
	}

	// Archived doc whose target file is missing on disk
	if err := mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-ARCHIVED-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusArchived,
		objects.FieldKeyPath:   "docs/architecture/retired.md",
	}); err != nil {
		t.Fatalf("create archived doc failed: %v", err)
	}

	verifier := NewVerifier(mockStorage, tmpDir)

	// 1. Default (IncludeArchived: false) -> archived doc is skipped, 0 missing, passes
	resDefault, err := verifier.Verify(ctx, "debug", VerifyOptions{})
	if err != nil {
		t.Fatalf("Verify default failed: %v", err)
	}
	if resDefault.TotalChecked != 1 || resDefault.Passed != 1 || resDefault.Missing != 0 || resDefault.SkippedArchived != 1 || len(resDefault.Violations) != 0 {
		t.Errorf("default verify mismatch: got checked=%d passed=%d missing=%d skipped_archived=%d violations=%d",
			resDefault.TotalChecked, resDefault.Passed, resDefault.Missing, resDefault.SkippedArchived, len(resDefault.Violations))
	}

	// 2. Opt-in (IncludeArchived: true) -> archived doc IS checked and reports Missing == 1
	resIncl, err := verifier.Verify(ctx, "debug", VerifyOptions{
		IncludeArchived: true,
	})
	if err != nil {
		t.Fatalf("Verify IncludeArchived failed: %v", err)
	}
	if resIncl.TotalChecked != 2 || resIncl.Passed != 1 || resIncl.Missing != 1 || resIncl.SkippedArchived != 0 || len(resIncl.Violations) != 1 {
		t.Errorf("include-archived verify mismatch: got checked=%d passed=%d missing=%d skipped_archived=%d violations=%d",
			resIncl.TotalChecked, resIncl.Passed, resIncl.Missing, resIncl.SkippedArchived, len(resIncl.Violations))
	}

	// 3. Active (non-archived) doc with missing target file STILL fails closed by default
	if err := mockStorage.Create(ctx, nil, map[string]any{
		objects.FieldKeyID:     "DOC-ACTIVE-MISSING-001",
		objects.FieldKeyKind:   objects.KindDocEntry,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyPath:   "docs/architecture/active_missing.md",
	}); err != nil {
		t.Fatalf("create active missing doc failed: %v", err)
	}
	resActiveMissing, err := verifier.Verify(ctx, "debug", VerifyOptions{})
	if err != nil {
		t.Fatalf("Verify with active missing failed: %v", err)
	}
	if resActiveMissing.TotalChecked != 2 || resActiveMissing.Passed != 1 || resActiveMissing.Missing != 1 || resActiveMissing.SkippedArchived != 1 || len(resActiveMissing.Violations) != 1 {
		t.Errorf("active missing verify mismatch: got checked=%d passed=%d missing=%d skipped_archived=%d violations=%d",
			resActiveMissing.TotalChecked, resActiveMissing.Passed, resActiveMissing.Missing, resActiveMissing.SkippedArchived, len(resActiveMissing.Violations))
	}
}

func TestParser_EdgeCases(t *testing.T) {
	t.Parallel()
	parser := NewParser()

	// takeFirstSentence edge cases
	if s := parser.takeFirstSentence("No punctuation in this sentence"); s != "No punctuation in this sentence" {
		t.Errorf("unexpected takeFirstSentence: %q", s)
	}
	if s := parser.takeFirstSentence("What is this? It has question."); s != "What is this" {
		t.Errorf("unexpected takeFirstSentence with question mark: %q", s)
	}
	if s := parser.takeFirstSentence("Attention! This has exclamation."); s != "Attention" {
		t.Errorf("unexpected takeFirstSentence with exclamation mark: %q", s)
	}

	// extractStatus edge cases
	if st := parser.extractStatus("Some doc with **Status**: Deprecated here."); st != "deprecated" {
		t.Errorf("expected deprecated status, got %q", st)
	}
	if st := parser.extractStatus("Some doc with **Status**: Superseded here."); st != "deprecated" {
		t.Errorf("expected deprecated status for superseded, got %q", st)
	}
	if st := parser.extractStatus("Some doc with **Status**: Active here."); st != "active" {
		t.Errorf("expected active status, got %q", st)
	}

	// determineGroupAndCategory edge cases
	grp, cat := parser.determineGroupAndCategory("docs/architecture/storage/doc.md")
	if grp != "architecture" || cat != "storage" {
		t.Errorf("expected architecture/storage, got %q/%q", grp, cat)
	}

	grp2, cat2 := parser.determineGroupAndCategory("docs/architecture/validation/doc.md")
	if grp2 != "architecture" || cat2 != "validation" {
		t.Errorf("expected architecture/validation, got %q/%q", grp2, cat2)
	}

	grp3, cat3 := parser.determineGroupAndCategory("docs/marketing/doc.md")
	if grp3 != "other" || cat3 != "strategic" {
		t.Errorf("expected other/strategic, got %q/%q", grp3, cat3)
	}

	grp4, cat4 := parser.determineGroupAndCategory("docs/process/_internal/doc.md")
	if grp4 != "process" || cat4 != "internal" {
		t.Errorf("expected process/internal, got %q/%q", grp4, cat4)
	}
}
