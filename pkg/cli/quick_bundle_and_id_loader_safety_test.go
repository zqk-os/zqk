package cli

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProcessQuickBundleNilAndNullEntrySafety(t *testing.T) {
	if err := ProcessQuickBundle([]byte("backlog_item:\n  title: x\n"), nil, nil, nil); err == nil {
		t.Fatalf("ProcessQuickBundle(nil creator) should fail")
	}

	// Null criterion entry must fail cleanly instead of panicking on nil map write.
	nullCritYAML := []byte("backlog_item:\n  title: x\ncriteria:\n  - null\n")
	err := ProcessQuickBundle(nullCritYAML, func(kind string, data map[string]any) (string, error) {
		return "BLI-1", nil
	}, nil, nil)
	if err == nil {
		t.Fatalf("ProcessQuickBundle with null criteria entry should fail")
	}

	// Null agent_task entry must fail cleanly instead of panicking on nil map write.
	nullTaskYAML := []byte("backlog_item:\n  title: x\nagent_tasks:\n  - null\n")
	err = ProcessQuickBundle(nullTaskYAML, func(kind string, data map[string]any) (string, error) {
		return "BLI-1", nil
	}, nil, nil)
	if err == nil {
		t.Fatalf("ProcessQuickBundle with null agent_task entry should fail")
	}

	// Whitespace-only returned ID must fail closed.
	err = ProcessQuickBundle([]byte("backlog_item:\n  title: x\n"), func(kind string, data map[string]any) (string, error) {
		return "   ", nil
	}, nil, nil)
	if err == nil {
		t.Fatalf("ProcessQuickBundle with whitespace-only ID should fail")
	}
}

func TestLoadIDsFromFlagsNilCmdAndBlankFileEntries(t *testing.T) {
	if _, err := LoadIDsFromFlags(nil, nil); err == nil {
		t.Fatalf("LoadIDsFromFlags(nil) should fail")
	}

	dir := t.TempDir()
	blankFile := filepath.Join(dir, "blank_ids.yaml")
	if err := fileutil.WriteFileAtomic(blankFile, []byte("- \"   \"\n- \"\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("ids", "", "")
	cmd.Flags().String("file", blankFile, "")
	if _, err := LoadIDsFromFlags(cmd, nil); err == nil {
		t.Fatalf("LoadIDsFromFlags with only blank YAML entries should fail")
	}
}
