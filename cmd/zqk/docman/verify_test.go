package docman

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestDocmanVerify_CLI(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: false, SkipFileStorage: false})
	tmpDir := proj.Root

	docPath := "docs/architecture/verify_sample.md"
	fullDoc := filepath.Join(tmpDir, docPath)
	if err := fileutil.MkdirAll(filepath.Dir(fullDoc), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	initialContent := "# Verify Sample\nContent line for verification test."
	if err := fileutil.WriteFile(fullDoc, []byte(initialContent), paths.FilePerm644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	// 1. Register the doc via CLI
	regCmd := NewRegisterCmd()
	regCmd.SetArgs([]string{"--shipped-only"})
	if err := regCmd.Execute(); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// 2. Run verify --shipped-only -> should succeed immediately since register seals hashes
	verifyCmd := NewVerifyCmd()
	var outBuf bytes.Buffer
	verifyCmd.SetOut(&outBuf)
	verifyCmd.SetArgs([]string{"--shipped-only"})
	if err := verifyCmd.Execute(); err != nil {
		t.Fatalf("verify failed on pristine docs: %v, output: %s", err, outBuf.String())
	}

	// 3. Tamper with file to introduce cryptographic drift
	tamperedContent := "# Verify Sample\nTampered content!"
	if err := fileutil.WriteFile(fullDoc, []byte(tamperedContent), paths.FilePerm644); err != nil {
		t.Fatalf("write tampered file failed: %v", err)
	}

	// 4. Run verify in strict mode -> must fail closed
	strictCmd := NewVerifyCmd()
	var strictBuf bytes.Buffer
	strictCmd.SetOut(&strictBuf)
	strictCmd.SetArgs([]string{"--shipped-only", "--strict=true"})
	if err := strictCmd.Execute(); err == nil {
		t.Fatalf("expected verify to fail on drifted content, but succeeded! output: %s", strictBuf.String())
	}

	// 5. Run verify with --auto-seal -> should heal the drift
	autoSealCmd := NewVerifyCmd()
	var autoSealBuf bytes.Buffer
	autoSealCmd.SetOut(&autoSealBuf)
	autoSealCmd.SetArgs([]string{"--shipped-only", "--auto-seal"})
	if err := autoSealCmd.Execute(); err != nil {
		t.Fatalf("verify --auto-seal failed: %v, output: %s", err, autoSealBuf.String())
	}

	// 6. Verify once more in strict mode -> should pass
	finalCmd := NewVerifyCmd()
	var finalBuf bytes.Buffer
	finalCmd.SetOut(&finalBuf)
	finalCmd.SetArgs([]string{"--shipped-only", "--strict=true"})
	if err := finalCmd.Execute(); err != nil {
		t.Fatalf("final verify failed after auto-seal: %v, output: %s", err, finalBuf.String())
	}
}

func TestDocmanVerify_ArchivedFilter_CLI(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: false, SkipFileStorage: false})
	tmpDir := proj.Root

	activeRel := "docs/architecture/active_verify_doc.md"
	archivedRel := "docs/architecture/archived_verify_doc.md"
	fullActive := filepath.Join(tmpDir, activeRel)
	fullArchived := filepath.Join(tmpDir, archivedRel)

	if err := fileutil.MkdirAll(filepath.Dir(fullActive), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(fullActive, []byte("# Active Verify Doc\nActive content."), paths.FilePerm644); err != nil {
		t.Fatalf("write active doc failed: %v", err)
	}
	if err := fileutil.WriteFile(fullArchived, []byte("# Archived Verify Doc\nArchived content."), paths.FilePerm644); err != nil {
		t.Fatalf("write archived doc failed: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	// Register both docs via CLI
	regCmd := NewRegisterCmd()
	regCmd.SetArgs([]string{"--shipped-only"})
	if err := regCmd.Execute(); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Transition archived_verify_doc.md doc_entry to archived status
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()
	factory, err := storage.NewStorageFactory(ctx, tmpDir)
	if err != nil {
		t.Fatalf("NewStorageFactory failed: %v", err)
	}
	sp := factory.GetStorageForKind(objects.KindDocEntry)
	listRes, err := sp.List(ctx, secCtx, storageCtx, storage.ListFilter{Kind: objects.KindDocEntry})
	if err != nil {
		t.Fatalf("List doc_entry failed: %v", err)
	}
	var archivedID string
	for _, obj := range listRes.Objects {
		rawPath, _ := obj[objects.FieldKeyPath].(string)
		if strings.HasSuffix(paths.NormalizeDocEntryPathForKey(rawPath), archivedRel) {
			archivedID, _ = obj[objects.FieldKeyID].(string)
			break
		}
	}
	if archivedID == "" {
		t.Fatalf("could not find registered doc_entry for %s", archivedRel)
	}
	if err := sp.Update(ctx, secCtx, archivedID, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusArchived,
	}); err != nil {
		t.Fatalf("failed to archive doc_entry %s: %v", archivedID, err)
	}

	// Remove the archived doc's target file from disk
	if err := fileutil.Remove(fullArchived); err != nil {
		t.Fatalf("failed to remove archived doc file: %v", err)
	}

	// 1. Default verify (--strict=true, no --include-archived) -> skips archived doc and passes
	defaultOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true"})
	if err != nil {
		t.Fatalf("expected default verify to skip archived missing doc and pass, got error: %v, output: %s", err, defaultOut)
	}
	if !strings.Contains(defaultOut, "Missing target: 0") || !strings.Contains(defaultOut, "Skipped (archived): 1") {
		t.Errorf("unexpected default verify output: %s", defaultOut)
	}

	// 2. Opt-in verify (--include-archived --strict=true) -> checks archived doc and fails with Missing target: 1
	inclOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true", "--include-archived"})
	if err == nil {
		t.Fatalf("expected verify --include-archived to fail on missing archived target, but succeeded! output: %s", inclOut)
	}
	if !strings.Contains(inclOut, "Missing target: 1") {
		t.Errorf("expected Missing target: 1 in --include-archived output, got: %s", inclOut)
	}

	// 3. Remove active doc's target file -> default verify STILL fails closed
	if err := fileutil.Remove(fullActive); err != nil {
		t.Fatalf("failed to remove active doc file: %v", err)
	}
	activeMissingOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true"})
	if err == nil {
		t.Fatalf("expected default verify to fail on missing active doc, but succeeded! output: %s", activeMissingOut)
	}
	if !strings.Contains(activeMissingOut, "Missing target: 1") {
		t.Errorf("expected Missing target: 1 for missing active doc, got: %s", activeMissingOut)
	}
}

func TestDocmanVerify_ArchiveMissing_CLI(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: false, SkipFileStorage: false})
	tmpDir := proj.Root

	keepRel := "docs/architecture/keep_verify_doc.md"
	dropRel := "docs/architecture/drop_verify_doc.md"
	fullKeep := filepath.Join(tmpDir, keepRel)
	fullDrop := filepath.Join(tmpDir, dropRel)

	if err := fileutil.MkdirAll(filepath.Dir(fullKeep), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(fullKeep, []byte("# Keep Verify Doc\nKept content."), paths.FilePerm644); err != nil {
		t.Fatalf("write keep doc failed: %v", err)
	}
	if err := fileutil.WriteFile(fullDrop, []byte("# Drop Verify Doc\nRemoved content."), paths.FilePerm644); err != nil {
		t.Fatalf("write drop doc failed: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	// Register both docs via CLI
	regCmd := NewRegisterCmd()
	regCmd.SetArgs([]string{"--shipped-only"})
	if err := regCmd.Execute(); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Delete the drop doc from disk to simulate a removed documentation file
	if err := fileutil.Remove(fullDrop); err != nil {
		t.Fatalf("failed to remove drop doc: %v", err)
	}

	// 1. Default read-only mode fails closed and does NOT archive the entry
	defaultOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true"})
	if err == nil {
		t.Fatalf("expected default verify to fail on missing target, output: %s", defaultOut)
	}
	if !strings.Contains(defaultOut, "Missing target: 1") {
		t.Errorf("expected Missing target: 1 in default output, got: %s", defaultOut)
	}

	// 2. --dry-run without --archive-missing behaves safely without mutating
	dryOnlyOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=false", "--dry-run"})
	if err != nil {
		t.Fatalf("expected --strict=false --dry-run to exit nil, got: %v, output: %s", err, dryOnlyOut)
	}
	if strings.Contains(dryOnlyOut, "Would archive") || strings.Contains(dryOnlyOut, "Archived (missing)") {
		t.Errorf("unexpected archive output when --archive-missing is false: %s", dryOnlyOut)
	}

	// 3. --archive-missing --dry-run reports candidate ID without mutating storage
	dryArchiveOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=false", "--archive-missing", "--dry-run"})
	if err != nil {
		t.Fatalf("expected --archive-missing --dry-run --strict=false to succeed, got: %v, output: %s", err, dryArchiveOut)
	}
	if !strings.Contains(dryArchiveOut, "Would archive (missing, dry-run): 1") || !strings.Contains(dryArchiveOut, "Dry-run archive candidates") {
		t.Errorf("expected dry-run archive summary in output, got: %s", dryArchiveOut)
	}

	// 4. --archive-missing transitions missing-target doc_entry to archived and succeeds in strict mode
	archiveOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true", "--archive-missing"})
	if err != nil {
		t.Fatalf("expected --archive-missing to remediate missing target and pass strict mode, got: %v, output: %s", err, archiveOut)
	}
	if !strings.Contains(archiveOut, "Archived (missing): 1") || !strings.Contains(archiveOut, "Archived missing doc_entry object(s):") {
		t.Errorf("expected archived summary in output, got: %s", archiveOut)
	}

	// 5. Subsequent default verify skips the newly archived entry and passes with 0 violations
	afterOut, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--shipped-only", "--strict=true"})
	if err != nil {
		t.Fatalf("expected subsequent default verify to pass after archiving missing entry, got: %v, output: %s", err, afterOut)
	}
	if !strings.Contains(afterOut, "Missing target: 0") || !strings.Contains(afterOut, "Skipped (archived): 1") {
		t.Errorf("unexpected subsequent verify output: %s", afterOut)
	}
}

func TestDocmanVerify_PathFilter_CLI(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: false, SkipFileStorage: false})
	tmpDir := proj.Root

	relA := "docs/architecture/path_filter_a.md"
	relB := "docs/architecture/path_filter_b.md"
	fullA := filepath.Join(tmpDir, relA)
	fullB := filepath.Join(tmpDir, relB)

	if err := fileutil.MkdirAll(filepath.Dir(fullA), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(fullA, []byte("# Path Filter A\nOriginal A."), paths.FilePerm644); err != nil {
		t.Fatalf("write doc A failed: %v", err)
	}
	if err := fileutil.WriteFile(fullB, []byte("# Path Filter B\nOriginal B."), paths.FilePerm644); err != nil {
		t.Fatalf("write doc B failed: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	// Register both docs via CLI
	regCmd := NewRegisterCmd()
	regCmd.SetArgs([]string{"--shipped-only"})
	if err := regCmd.Execute(); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Tamper doc B so it drifts while doc A stays clean
	if err := fileutil.WriteFile(fullB, []byte("# Path Filter B\nDrifted B!"), paths.FilePerm644); err != nil {
		t.Fatalf("write drifted doc B failed: %v", err)
	}

	// 1. Single --path on clean doc A -> passes without being affected by drifted doc B
	outSingle, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", relA})
	if err != nil {
		t.Fatalf("single --path verify failed: %v, output: %s", err, outSingle)
	}
	if !strings.Contains(outSingle, "Scanned 1 doc_entry object(s):") || !strings.Contains(outSingle, "Passed: 1") {
		t.Errorf("unexpected single --path output: %s", outSingle)
	}

	// 2. ./-prefixed relative path -> normalizes cleanly and passes
	outDotRel, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", "./" + relA})
	if err != nil {
		t.Fatalf("./-prefixed --path verify failed: %v, output: %s", err, outDotRel)
	}
	if !strings.Contains(outDotRel, "Scanned 1 doc_entry object(s):") || !strings.Contains(outDotRel, "Passed: 1") {
		t.Errorf("unexpected ./-prefixed --path output: %s", outDotRel)
	}

	// 3. Comma-separated --path including drifted doc B -> fails closed in strict mode
	outComma, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", relA + "," + relB})
	if err == nil {
		t.Fatalf("expected comma-separated --path with drifted doc B to fail, output: %s", outComma)
	}
	if !strings.Contains(outComma, "Scanned 2 doc_entry object(s):") || !strings.Contains(outComma, "Drifted: 1") {
		t.Errorf("unexpected comma-separated --path output: %s", outComma)
	}

	// 4. --path + --auto-seal on drifted doc B -> heals doc B only
	outSeal, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", relB, "--auto-seal"})
	if err != nil {
		t.Fatalf("--path --auto-seal failed: %v, output: %s", err, outSeal)
	}
	if !strings.Contains(outSeal, "Scanned 1 doc_entry object(s):") || !strings.Contains(outSeal, "Auto-sealed: 1") {
		t.Errorf("unexpected --path --auto-seal output: %s", outSeal)
	}

	// 5. Repeatable --path on both docs -> both pass now
	outRepeat, err := executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", relA, "--path", relB})
	if err != nil {
		t.Fatalf("repeatable --path verify failed: %v, output: %s", err, outRepeat)
	}
	if !strings.Contains(outRepeat, "Scanned 2 doc_entry object(s):") || !strings.Contains(outRepeat, "Passed: 2") {
		t.Errorf("unexpected repeatable --path output: %s", outRepeat)
	}

	// 6. Fail-closed on unregistered path
	_, err = executeElevationCommandWithOutput(NewVerifyCmd(), []string{"--path", "docs/architecture/unregistered_doc.md"})
	if err == nil {
		t.Fatalf("expected unregistered --path to fail closed, but succeeded")
	}
	if !strings.Contains(err.Error(), "docs/architecture/unregistered_doc.md") {
		t.Errorf("expected error to mention unregistered path, got: %v", err)
	}
}
