package docman

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestDocmanRegister_ShippedOnly(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: false, SkipFileStorage: false})
	tmpDir := proj.Root

	// Create files in shipped subtrees and non-shipped
	docs := map[string]string{
		"docs/architecture/arch.md":      "# Architecture\nDesign overview.",
		"docs/best-practices/bp.md":      "# Best Practices\nStandards.",
		"docs/onboarding/first_run.md":   "# First Run\nWalkthrough.",
		"docs/onboarding/archive/old.md": "# Old\nDeprecated.",
		"docs/launch/launch.md":          "# Launch\nNotes.",
	}
	for rel, content := range docs {
		full := filepath.Join(tmpDir, rel)
		if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write file failed: %v", err)
		}
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	// Change cwd
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer func() {
		if err := fileutil.Chdir(originalDir); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	// Run docman register --shipped-only
	cmd := NewRegisterCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetArgs([]string{"--shipped-only"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("register --shipped-only failed: %v", err)
	}

	// Verify doc_entries in storage
	factory, err := storage.NewStorageFactory(context.Background(), tmpDir)
	if err != nil {
		t.Fatalf("storage factory failed: %v", err)
	}
	sp := factory.GetStorageForKind(objects.KindDocEntry)
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	res, err := sp.List(context.Background(), secCtx, storageCtx, storage.ListFilter{Kind: objects.KindDocEntry})
	if err != nil {
		t.Fatalf("list doc_entry failed: %v", err)
	}

	registered := make(map[string]bool)
	for _, obj := range res.Objects {
		p, _ := obj[objects.FieldKeyPath].(string)
		clean := paths.NormalizeDocEntryPathForKey(p)
		registered[clean] = true
	}
	t.Logf("registered count=%d: %v", len(registered), registered)

	for _, exp := range docman.ShippedInitDocSubtrees {
		var found bool
		for regPath := range registered {
			if filepath.HasPrefix(regPath, exp) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected at least one doc registered under %s", exp)
		}
	}

	if registered["docs/onboarding/archive/old.md"] {
		t.Errorf("archive doc should NOT be registered")
	}
	if registered["docs/launch/launch.md"] {
		t.Errorf("launch doc should NOT be registered with --shipped-only")
	}
}

func TestDocmanRegister_PathFlag(t *testing.T) {
	tmpDir, _ := setupDocmanTestWorkspace(t)

	writeDocmanTestFile(t, tmpDir, "docs/releases/v0.11.8.md", "# Release v0.11.8\nTargeted release notes.")
	writeDocmanTestFile(t, tmpDir, "docs/architecture/adr_new.md", "# New ADR\nTargeted ADR.")
	writeDocmanTestFile(t, tmpDir, "docs/guides/repeatable.md", "# Repeatable Guide\nTargeted via second --path flag.")
	writeDocmanTestFile(t, tmpDir, "docs/guides/untargeted.md", "# Untargeted\nMust stay unregistered.")
	writeDocmanTestFile(t, tmpDir, "docs/notes.txt", "Not a markdown file")

	// Help includes --path flag and example
	helpOut, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{"--help"})
	if err != nil {
		t.Fatalf("register --help failed: %v", err)
	}
	if !strings.Contains(helpOut, "--path") || !strings.Contains(helpOut, "docs/releases/v0.11.8.md") {
		t.Errorf("expected --help to include --path flag and release example, got:\n%s", helpOut)
	}

	// Dry-run single --path
	dryOut, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{"--dry-run", "--path", "docs/releases/v0.11.8.md"})
	if err != nil {
		t.Fatalf("register --dry-run --path failed: %v", err)
	}
	if !strings.Contains(dryOut, "Would create 1 doc_entry objects") {
		t.Errorf("expected dry-run to report 1 doc_entry, got:\n%s", dryOut)
	}

	// Single --path registration
	out, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{"--path", "docs/releases/v0.11.8.md"})
	if err != nil {
		t.Fatalf("register --path failed: %v", err)
	}
	if !strings.Contains(out, "Created 1 doc_entry objects") || !strings.Contains(out, "Skipped 0 files") {
		t.Errorf("expected Created 1 / Skipped 0, got:\n%s", out)
	}

	// Repeat registration with ./-prefixed relative path skips
	repeatOut, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{"--path", "./docs/releases/v0.11.8.md"})
	if err != nil {
		t.Fatalf("register repeat --path failed: %v", err)
	}
	if !strings.Contains(repeatOut, "Created 0 doc_entry objects") || !strings.Contains(repeatOut, "Skipped 1 files") {
		t.Errorf("expected Created 0 / Skipped 1, got:\n%s", repeatOut)
	}

	// Repeatable + comma-separated --path
	multiOut, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{
		"--path", "docs/releases/v0.11.8.md,./docs/architecture/adr_new.md",
		"--path", "docs/guides/repeatable.md",
	})
	if err != nil {
		t.Fatalf("register multi --path failed: %v", err)
	}
	if !strings.Contains(multiOut, "Created 2 doc_entry objects") || !strings.Contains(multiOut, "Skipped 1 files") {
		t.Errorf("expected Created 2 / Skipped 1, got:\n%s", multiOut)
	}

	// Verify storage contains only the 3 targeted docs and NOT untargeted.md
	factory, err := storage.NewStorageFactory(context.Background(), tmpDir)
	if err != nil {
		t.Fatalf("storage factory failed: %v", err)
	}
	sp := factory.GetStorageForKind(objects.KindDocEntry)
	res, err := sp.List(context.Background(), pkgctx.NewSystemSecurityContext(), pkgctx.NewStorageContext(), storage.ListFilter{Kind: objects.KindDocEntry})
	if err != nil {
		t.Fatalf("list doc_entry failed: %v", err)
	}
	registered := make(map[string]bool)
	for _, obj := range res.Objects {
		p, _ := obj[objects.FieldKeyPath].(string)
		registered[paths.NormalizeDocEntryPathForKey(p)] = true
	}
	if !registered["docs/releases/v0.11.8.md"] || !registered["docs/architecture/adr_new.md"] || !registered["docs/guides/repeatable.md"] {
		t.Errorf("expected targeted docs to be registered, got: %v", registered)
	}
	if registered["docs/guides/untargeted.md"] {
		t.Errorf("untargeted doc should NOT be registered")
	}

	// Fail-closed negative CLI cases
	negCases := []struct {
		name string
		arg  string
	}{
		{"missing file", "docs/missing.md"},
		{"path traversal", "../outside.md"},
		{"non-markdown file", "docs/notes.txt"},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executeDocmanCommandWithOutput(NewRegisterCmd(), []string{"--path", tc.arg})
			if err == nil {
				t.Fatalf("expected error for %s (%q), got nil", tc.name, tc.arg)
			}
		})
	}
}
