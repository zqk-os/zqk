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
