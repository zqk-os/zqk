package snapshot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSnapshotSaveAndSymlinkErrorPaths(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("system")
	missingDir := filepath.Join(t.TempDir(), "does", "not", "exist")

	saveCtx := &SnapshotSaveContext{
		SnapshotPath: missingDir,
		Logger:       logger,
		Results: []systemcheck.CheckResult{
			{ObjectID: "OBJ-1", ObjectKind: "goal"},
		},
	}

	// SaveJSONSnapshot error when target directory does not exist
	_, err := SaveJSONSnapshot(saveCtx, systemcheck.CheckSnapshot{}, "20261205-000000")
	require.Error(t, err)

	// CreateLatestSymlink & createLatestCompressedSymlink log debug error safely on missing dir
	CreateLatestSymlink(saveCtx, filepath.Join(missingDir, "check-snapshot-20261205-000000.json"))
	createLatestCompressedSymlink(saveCtx, filepath.Join(missingDir, "check-snapshot-20261205-000000.csnap"))

	// SaveCompressedSnapshot logs warn safely when write fails on missing dir
	objs := ConvertResultsToObjects(saveCtx.Results)
	SaveCompressedSnapshot(saveCtx, objs, time.Now().UTC())
}

func TestExpandAndDiffErrorPaths(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("system")
	tmp := t.TempDir()

	// Create a JSONL snapshot with a valid line and a malformed line
	inPath := filepath.Join(tmp, "in.jsonl")
	content := "{\"object_id\":\"OBJ-1\",\"object_kind\":\"goal\"}\n{bad-json\n{\"object_id\":\"OBJ-2\",\"object_kind\":\"goal\"}\n"
	require.NoError(t, fileutil.WriteFile(inPath, []byte(content), paths.FilePerm600))

	// Output file creation error when parent dir is missing
	badOut := filepath.Join(tmp, "missing", "out.jsonl")
	err := ExpandCheckSnapshotBackground(inPath, badOut, logger)
	require.Error(t, err)

	// Valid expansion skipping malformed line
	goodOut := filepath.Join(tmp, "out.jsonl")
	require.NoError(t, ExpandCheckSnapshotBackground(inPath, goodOut, logger))

	// LoadCheckResults skips malformed line cleanly
	loaded, err := LoadCheckResults(inPath)
	require.NoError(t, err)
	require.Len(t, loaded, 2)

	// CompareCheckOutputs write error when diff parent dir is missing
	err = CompareCheckOutputs(inPath, goodOut, filepath.Join(tmp, "missing", "diff.json"), logger)
	require.Error(t, err)
}
