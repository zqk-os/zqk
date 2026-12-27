package workflow

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckBranchBase_BehindMainRecommendsMergeNeverRebase(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	runGitInDir(t, repo, "checkout", "-b", "fix/behind-main")
	runGitInDir(t, repo, "checkout", "main")
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "upstream.txt"), []byte("upstream\n"), paths.FilePerm644))
	runGitInDir(t, repo, "add", "upstream.txt")
	runGitInDir(t, repo, "commit", "-m", "advance main")
	runGitInDir(t, repo, "checkout", "fix/behind-main")

	msg, ok := CheckBranchBase(repo)
	require.False(t, ok, "branch behind main must fail CheckBranchBase")
	assert.Contains(t, msg, "git fetch origin && git merge --no-edit origin/main")
	assert.Contains(t, msg, "never rebase or force-push")
	assert.NotContains(t, msg, "git rebase")
	assert.NotContains(t, strings.ReplaceAll(strings.ToLower(msg), "never rebase", ""), "rebase")
}
