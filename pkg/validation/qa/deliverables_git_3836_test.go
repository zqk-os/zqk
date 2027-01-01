package qa

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateDeliverableArtifacts_Issue3836_GitCommitAndDefaultBranchFallback(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) string {
		cmd := testkit.ManagedCommand(t, t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return string(out)
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")

	deliverableRel := "pkg/feature/delivered.go"
	absPath := filepath.Join(repo, deliverableRel)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(absPath), 0o755))
	require.NoError(t, fileutil.WriteFile(absPath, []byte("package feature\n"), 0o644))
	runGit("add", deliverableRel)
	runGit("commit", "-m", "add deliverable")

	// Simulate an un-fast-forwarded local working tree where the file is not on disk locally,
	// but exists on main / cited commit_hashes.
	require.NoError(t, fileutil.Remove(absPath))

	obj := map[string]any{
		objects.FieldKeyID:        "BLI-GIT-3836",
		objects.FieldKeyKind:      objects.KindBacklogItem,
		objects.FieldKeyArtifacts: []any{deliverableRel},
	}
	paths, err := ValidateDeliverableArtifacts(obj, repo)
	require.NoError(t, err)
	require.Equal(t, []string{deliverableRel}, paths)
}
