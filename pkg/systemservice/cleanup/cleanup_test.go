package cleanup

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDuplicatesHelpersAndResultBuilder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.Equal(t, filepath.Join(dir, "abc.yaml"), BuildHashFilePath(dir, "abc", ""))
	assert.Equal(t, filepath.Join(dir, "b1", "abc.yaml"), BuildHashFilePath(dir, "abc", "b1"))

	hashName := strings.Repeat("a", 64) + ".yaml"
	assert.True(t, IsTraditionalYAMLFile("BLI-1.yaml", false))
	assert.True(t, IsTraditionalYAMLFile("BLI-1.yml", false))
	assert.False(t, IsTraditionalYAMLFile("BLI-1.yaml", true))
	assert.False(t, IsTraditionalYAMLFile(".hidden.yaml", false))
	assert.False(t, IsTraditionalYAMLFile(hashName, false))

	hashPath := filepath.Join(dir, strings.Repeat("b", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(hashPath, []byte("kind: backlog_item\nid: \"BLI-SVC-1\"\n")))
	id, err := ExtractObjectIDFromYAMLHead(hashPath, IDHeadBytes)
	require.NoError(t, err)
	assert.Equal(t, "BLI-SVC-1", id)

	emptyID, err := ExtractObjectIDFromYAMLHead("", IDHeadBytes)
	require.NoError(t, err)
	assert.Empty(t, emptyID)
	zeroBytesID, err := ExtractObjectIDFromYAMLHead(hashPath, 0)
	require.NoError(t, err)
	assert.Empty(t, zeroBytesID)

	logger := logging.GetLoggerFromProfile("system")
	primary, dups := ScanHashFiles(dir, true, logger)
	assert.Equal(t, hashPath, primary["BLI-SVC-1"])
	assert.Empty(t, dups)

	emptyPrimary, emptyDups := ScanHashFiles("", false, nil)
	assert.Empty(t, emptyPrimary)
	assert.Empty(t, emptyDups)

	// BuildDuplicatesResult hides Kind list past ResultKindEchoLimit.
	ctx := &DuplicatesContext{
		DryRun:         true,
		Kinds:          []string{"backlog_item", "goal"},
		HashDuplicates: true,
		QuarantineDir:  filepath.Join(dir, "q"),
	}
	res := BuildDuplicatesResult(ctx, 2, 1, nil)
	assert.True(t, res.DryRun)
	assert.Equal(t, 2, res.KindsScanned)
	assert.Equal(t, ctx.Kinds, res.Kinds)
	assert.Equal(t, ctx.QuarantineDir, res.QuarantineDir)

	many := make([]string, ResultKindEchoLimit+1)
	ctx.Kinds = many
	assert.Nil(t, BuildDuplicatesResult(ctx, 0, 0, nil).Kinds)
	assert.Equal(t, 3, BuildDuplicatesResult(nil, 3, 0, nil).Removed)
}

func TestQuarantineCleanupAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	// Negative boundary checks.
	_, errs := RunQuarantine(nil)
	require.NotEmpty(t, errs)
	_, errs = RunQuarantine(&QuarantineContext{})
	require.NotEmpty(t, errs)
	_, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: t.TempDir(), OlderThan: -time.Minute})
	require.NotEmpty(t, errs)

	// Missing directory is a clean no-op.
	removed, errs := RunQuarantine(&QuarantineContext{QuarantineRoot: filepath.Join(t.TempDir(), "absent"), OlderThan: time.Hour})
	assert.Equal(t, 0, removed)
	assert.Empty(t, errs)

	// Regular file instead of directory fails closed.
	notDir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteStandardFile(notDir, []byte("x")))
	_, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: notDir, OlderThan: time.Hour})
	require.NotEmpty(t, errs)

	// Old YAML removed while fresh YAML kept; dry-run preserves files.
	qRoot := t.TempDir()
	oldFile := filepath.Join(qRoot, "old.yaml")
	freshFile := filepath.Join(qRoot, "fresh.yaml")
	require.NoError(t, fileutil.WriteStandardFile(oldFile, []byte("id: OLD-1\n")))
	require.NoError(t, fileutil.WriteStandardFile(freshFile, []byte("id: FRESH-1\n")))
	past := time.Now().Add(-48 * time.Hour)
	require.NoError(t, fileutil.Chtimes(oldFile, past, past))

	removed, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: qRoot, OlderThan: 24 * time.Hour, DryRun: true, Verbose: true})
	assert.Empty(t, errs)
	assert.Equal(t, 1, removed)
	assert.FileExists(t, oldFile)

	removed, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: qRoot, OlderThan: 24 * time.Hour, Verbose: true})
	assert.Empty(t, errs)
	assert.Equal(t, 1, removed)
	assert.NoFileExists(t, oldFile)
	assert.FileExists(t, freshFile)
}

func TestStaleCASAndParallelCleanupBoundaries(t *testing.T) {
	t.Parallel()

	// Nil/empty inputs never panic.
	total, skipped, errs := CleanupKindsInParallel(nil)
	assert.Equal(t, 0, total)
	assert.Equal(t, 0, skipped)
	assert.Empty(t, errs)

	done, qErr := QuarantineOrDeleteDuplicateHashFile(nil, "backlog_item", "BLI-1", "")
	assert.False(t, done)
	assert.NoError(t, qErr)

	stale := RunStaleCASForResults("", nil, nil, nil)
	assert.Empty(t, stale.KindsRun)
	assert.Equal(t, 0, stale.FilesHandled)

	res := []systemcheck.CheckResult{
		{
			ObjectKind: "backlog_item",
			ObjectID:   "BLI-1",
			Issues:     []systemcheck.Issue{{Message: "Stale CAS version detected"}},
		},
	}
	stale = RunStaleCASForResults("", res, nil, nil)
	assert.Equal(t, []string{"backlog_item"}, stale.KindsRun)
	assert.Empty(t, res[0].Issues)
	assert.NotEmpty(t, res[0].AutoFixed)
	assert.Empty(t, InspectGitStatusForPaths("", []string{"a.yaml"}))
	assert.Empty(t, SelectKeeperCASPath(nil, "BLI-1", nil, ""))
}
