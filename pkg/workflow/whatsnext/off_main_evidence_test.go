package whatsnext_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

type offMainMockStorage struct {
	storage.ObjectStorageProvider
	plans []map[string]any
	blis  []map[string]any
}

func (m *offMainMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	switch filter.Kind {
	case objects.KindPriorityPlan:
		return &storage.QueryResult{Objects: m.plans}, nil
	case objects.KindBacklogItem:
		return &storage.QueryResult{Objects: m.blis}, nil
	default:
		return &storage.QueryResult{}, nil
	}
}

func runWhatsNextGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), string(out))
	return strings.TrimSpace(string(out))
}

func commitWhatsNextFile(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	runWhatsNextGit(t, dir, "add", "-A")
	runWhatsNextGit(t, dir, "commit", "-m", msg)
	return runWhatsNextGit(t, dir, "rev-parse", "HEAD")
}

func TestEvaluateOffMainEvidenceAdvisories_LocalVsSquashMergedPR(t *testing.T) {
	t.Parallel()

	bare := t.TempDir()
	runWhatsNextGit(t, bare, "init", "--bare", "-b", "main")
	local := t.TempDir()
	runWhatsNextGit(t, local, "clone", bare, ".")
	runWhatsNextGit(t, local, "checkout", "-B", "main")
	runWhatsNextGit(t, local, "config", "user.email", "test@example.com")
	runWhatsNextGit(t, local, "config", "user.name", "test")
	commitWhatsNextFile(t, local, "README.md", "init\n", "chore: init")
	runWhatsNextGit(t, local, "push", "-u", "origin", "main")

	// Off-main local commit
	runWhatsNextGit(t, local, "checkout", "-b", "feat/wn-stranded")
	localSHA := commitWhatsNextFile(t, local, "pkg/w/a.go", "package w\n", "feat: [BLI-WN-OFF] stranded")

	// Squash-merged via PR #101
	runWhatsNextGit(t, local, "checkout", "main")
	runWhatsNextGit(t, local, "checkout", "-b", "feat/wn-squashed")
	preSquashSHA := commitWhatsNextFile(t, local, "pkg/w/b.go", "package w\n", "feat: squashed wn work")
	runWhatsNextGit(t, local, "checkout", "main")
	runWhatsNextGit(t, local, "merge", "--squash", "feat/wn-squashed")
	runWhatsNextGit(t, local, "commit", "-m", "feat: squashed wn work (#101)")
	runWhatsNextGit(t, local, "push", "origin", "main")

	sp := &offMainMockStorage{
		plans: []map[string]any{
			{
				objects.FieldKeyID:     "PRI-WN-OFF",
				objects.FieldKeyTitle:  "Off main plan",
				objects.FieldKeyStatus: objects.ObjectStatusComplete,
			},
			{
				objects.FieldKeyID:     "PRI-WN-SQUASH",
				objects.FieldKeyTitle:  "Squash merged plan",
				objects.FieldKeyStatus: objects.ObjectStatusComplete,
			},
		},
		blis: []map[string]any{
			{
				objects.FieldKeyID:              "BLI-WN-OFF",
				objects.FieldKeyTitle:           "Stranded BLI",
				objects.FieldKeyStatus:          objects.ObjectStatusComplete,
				objects.FieldKeyPriorityPlanRef: "PRI-WN-OFF",
				objects.FieldKeyBranchName:      "feat/wn-stranded",
				objects.FieldKeyCommitHashes:    []string{localSHA},
			},
			{
				objects.FieldKeyID:              "BLI-WN-SQUASH",
				objects.FieldKeyTitle:           "Squashed BLI",
				objects.FieldKeyStatus:          objects.ObjectStatusComplete,
				objects.FieldKeyPriorityPlanRef: "PRI-WN-SQUASH",
				objects.FieldKeyBranchName:      "feat/wn-squashed",
				objects.FieldKeyNotes:           "PR #101",
				objects.FieldKeyCommitHashes:    []string{preSquashSHA},
			},
		},
	}

	advisories := whatsnext.EvaluateOffMainEvidenceAdvisories(context.Background(), sp, local)
	require.Len(t, advisories, 1)
	assert.Equal(t, "PRI-WN-OFF", advisories[0].PlanID)
	assert.Equal(t, "BLI-WN-OFF", advisories[0].BLIID)
	assert.Contains(t, advisories[0].RecoveryHint, "origin/main")
}
