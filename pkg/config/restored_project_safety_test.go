package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCanWipeProjectRejectsCommentSpoofingAndEmptyApprovalValues(t *testing.T) {
	root := t.TempDir()
	if err := RestoreConfig(root); err != nil {
		t.Fatalf("RestoreConfig: %v", err)
	}
	guardPath := filepath.Join(root, paths.ProjectDataDir, "wipe_guard.yaml")

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "commented is_unguarded true",
			yaml: "# is_unguarded: true\nproject:\n  is_unguarded: false\napproval_block:\n  approved_by: alice\n  approved_at: \"2026-01-01\"\n  reason: ok\n",
		},
		{
			name: "empty approval_block strings",
			yaml: "project:\n  is_unguarded: true\napproval_block:\n  approved_by: \"\"\n  approved_at: \"\"\n  reason: \"\"\n",
		},
		{
			name: "whitespace approval_block strings",
			yaml: "project:\n  is_unguarded: true\napproval_block:\n  approved_by: \"   \"\n  approved_at: \"2026-01-01\"\n  reason: \"cleanup\"\n",
		},
		{
			name: "commented approval_block",
			yaml: "project:\n  is_unguarded: true\n# approval_block:\n#   approved_by: alice\n#   approved_at: 2026-01-01\n#   reason: spoofed\n",
		},
		{
			name: "malformed yaml",
			yaml: "project: [unclosed\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := fileutil.WriteFileAtomic(guardPath, []byte(tc.yaml), paths.FilePerm600); err != nil {
				t.Fatalf("write guard: %v", err)
			}
			err := CanWipeProject(root, "proj")
			if !errors.Is(err, ErrWipeNotApproved) {
				t.Fatalf("expected ErrWipeNotApproved for %s, got %v", tc.name, err)
			}
		})
	}

	if err := CanWipeProject("   ", "proj"); err == nil {
		t.Fatalf("expected error for whitespace root")
	}
	if err := RestoreConfig("   "); err == nil {
		t.Fatalf("expected error for whitespace root in RestoreConfig")
	}
}
