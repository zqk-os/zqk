package cli

import (
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDataLoader_LoadFromString(t *testing.T) {
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))

	// Valid inline YAML
	data, path, err := dl.LoadFromString("id: GOAL-1\ntitle: My Goal\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path != "" {
		t.Errorf("expected empty path for inline string")
	}
	if data["id"] != "GOAL-1" || data["title"] != "My Goal" {
		t.Errorf("unexpected parsed data: %+v", data)
	}

	// Invalid inline YAML
	_, _, err = dl.LoadFromString(":\ninvalid: [")
	if err == nil {
		t.Errorf("expected parse error for invalid YAML")
	}
}

func TestDataLoader_LoadFromFile(t *testing.T) {
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))
	tmpDir := t.TempDir()

	validFile := filepath.Join(tmpDir, "valid.yaml")
	if err := fileutil.WriteFile(validFile, []byte("name: test-scenario\nsteps:\n  - step1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	data, path, err := dl.LoadFromFile(validFile)
	if err != nil {
		t.Fatalf("unexpected error loading file: %v", err)
	}
	if path != validFile {
		t.Errorf("expected path %s, got %s", validFile, path)
	}
	if data["name"] != "test-scenario" {
		t.Errorf("expected test-scenario, got %+v", data)
	}

	// Non-existent file
	_, _, err = dl.LoadFromFile(filepath.Join(tmpDir, "does-not-exist.yaml"))
	if err == nil {
		t.Errorf("expected error for missing file")
	}

	// Invalid YAML file
	invalidFile := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteFile(invalidFile, []byte("{\ninvalid: json: ["), 0644); err != nil {
		t.Fatal(err)
	}
	_, _, err = dl.LoadFromFile(invalidFile)
	if err == nil {
		t.Errorf("expected error for invalid YAML file")
	}
}

func TestDataLoader_LoadData_CommandFlags(t *testing.T) {
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("data", "", "")
	cmd.Flags().StringArray("field", nil, "")

	// 1. With --data
	if err := cmd.Flags().Set("data", "id: REQ-1\ndescription: A requirement"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	data, _, err := dl.LoadData(cmd, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if data["id"] != "REQ-1" {
		t.Errorf("expected REQ-1, got %+v", data)
	}

	// 2. With --field overrides
	if err := cmd.Flags().Set("data", "id: REQ-1\ntitle: Old Title"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if err := cmd.Flags().Set("field", "title=New Title"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	data, _, err = dl.LoadData(cmd, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if data["title"] != "New Title" {
		t.Errorf("expected overridden title 'New Title', got %v", data["title"])
	}
}

func TestDataLoader_DraftAndStdin(t *testing.T) {
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))

	// Nil / empty hints
	p, err := dl.tryLastDraft(nil)
	if err != nil || p != "" {
		t.Errorf("expected empty path for nil hint")
	}
	p, err = dl.tryLastDraft(&LastDraftHint{})
	if err != nil || p != "" {
		t.Errorf("expected empty path for empty hint")
	}

	data, path, err, handled := dl.loadFromDraftIfAvailable(nil)
	if handled || data != nil || path != "" || err != nil {
		t.Errorf("expected handled=false for nil hint")
	}

	// With actual draft file and draft pointer
	tmpDir := t.TempDir()
	draftFile := filepath.Join(tmpDir, "draft.yaml")
	if err := fileutil.WriteFile(draftFile, []byte("title: Draft Object\nstatus: draft\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Write draft pointer in tmpDir
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)
	hint := &LastDraftHint{Scope: LastDraftScopeObject, Kind: "goal"}
	pointerErr := WriteLastDraftPointer(tmpDir, hint.Scope, hint.Kind, draftFile)
	if pointerErr == nil {
		data, path, err := dl.loadFromTerminalOrDraft(hint)
		if err != nil || path != draftFile || data["title"] != "Draft Object" {
			t.Errorf("expected draft data from loadFromTerminalOrDraft, got: %+v (err=%v)", data, err)
		}
	}
}

func TestDataLoader_EmptyPipeNoDraftAndBadFlag(t *testing.T) {
	dl := NewDataLoader(logging.NewEventLogger(pkgctx.NewSystemContext()))

	// 1. tryLastDraft when project root exists but no draft pointer file exists
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())
	p, err := dl.tryLastDraft(&LastDraftHint{Scope: LastDraftScopeObject, Kind: "nonexistent_kind"})
	if err != nil || p != "" {
		t.Errorf("expected empty path and nil error, got (%q, %v)", p, err)
	}

	// 2. LoadFromStdin with empty closed pipe
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	origStdin := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = origStdin
		if closeErr := r.Close(); closeErr != nil {
			t.Logf("close pipe reader: %v", closeErr)
		}
	}()

	_, _, err = dl.LoadFromStdin()
	if err == nil {
		t.Errorf("expected error for empty stdin pipe")
	}

	// 3. LoadData with mismatched flag type triggers flagsBag.Err()
	badCmd := &cobra.Command{Use: "bad"}
	badCmd.Flags().Int("file", 0, "")
	if _, _, err := dl.LoadData(badCmd, nil); err == nil {
		t.Errorf("expected flag type error from LoadData")
	}
}
