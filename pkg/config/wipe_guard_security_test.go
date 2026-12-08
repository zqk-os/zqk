package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCanWipeProject_RejectsBypassPatterns(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		projectName string
		yamlBody    string
	}{
		{
			name:        "commented_is_unguarded_true",
			projectName: "demo",
			yamlBody:    "# is_unguarded: true\nproject:\n  name: demo\n  is_unguarded: false\napproval_block:\n  approved_by: alice\n  approved_at: \"2026-01-01\"\n  reason: cleanup\n",
		},
		{
			name:        "empty_approval_fields_from_template",
			projectName: "demo",
			yamlBody:    "project:\n  name: demo\n  is_unguarded: true\napproval_block:\n  approved_by: \"\"\n  approved_at: \"\"\n  reason: \"\"\n",
		},
		{
			name:        "commented_approval_fields",
			projectName: "demo",
			yamlBody:    "project:\n  name: demo\n  is_unguarded: true\n# approved_by: alice\n# approved_at: 2026-01-01\n# reason: cleanup\n",
		},
		{
			name:        "whitespace_only_reason",
			projectName: "demo",
			yamlBody:    "project:\n  name: demo\n  is_unguarded: true\napproval_block:\n  approved_by: alice\n  approved_at: \"2026-01-01\"\n  reason: \"   \"\n",
		},
		{
			name:        "mismatched_project_name",
			projectName: "prod-repo",
			yamlBody:    "project:\n  name: scratch-repo\n  is_unguarded: true\napproval_block:\n  approved_by: alice\n  approved_at: \"2026-01-01\"\n  reason: cleanup\n",
		},
		{
			name:        "malformed_yaml",
			projectName: "demo",
			yamlBody:    "project:\n  is_unguarded: [unclosed\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if err := RestoreConfig(root); err != nil {
				t.Fatalf("RestoreConfig: %v", err)
			}
			guardPath := filepath.Join(root, paths.ProjectDataDir, "wipe_guard.yaml")
			if err := fileutil.WriteSecureFile(guardPath, []byte(tc.yamlBody)); err != nil {
				t.Fatalf("write wipe_guard: %v", err)
			}
			err := CanWipeProject(root, tc.projectName)
			if !errors.Is(err, ErrWipeNotApproved) {
				t.Fatalf("CanWipeProject(%s) = %v, want ErrWipeNotApproved", tc.name, err)
			}
		})
	}
}
