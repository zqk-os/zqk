package rollback

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestRollbackCmd_RejectsNegativeLastNonPositiveWithinAndTraversalPointID(t *testing.T) {
	tmpRoot := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpRoot, nil)
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)

	t.Run("negative_last", func(t *testing.T) {
		cmd := NewRollbackCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"list", "--last", "-1"})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "must be >= 0") {
			t.Fatalf("expected negative --last error, got: %v", err)
		}
	})

	t.Run("non_positive_within", func(t *testing.T) {
		for _, val := range []string{"0s", "-1h"} {
			cmd := NewRollbackCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"list", "--within", val})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "must be > 0") {
				t.Fatalf("within=%q expected >0 error, got: %v", val, err)
			}
		}
	})

	t.Run("blank_and_traversal_point_id", func(t *testing.T) {
		for _, bad := range []string{"   ", "../escape", "foo/bar", `foo\bar`} {
			cmd := NewRollbackCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"apply", bad})
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("pointID=%q expected error, got nil", bad)
			}
		}
	})
}
