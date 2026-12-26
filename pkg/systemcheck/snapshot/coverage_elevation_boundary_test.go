// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errJSONMarshaler struct{}

func (errJSONMarshaler) MarshalJSON() ([]byte, error) {
	return nil, errors.New("simulated json marshal error")
}

type spySnapshotLogger struct {
	errCh chan error
}

func newSpySnapshotLogger() *spySnapshotLogger {
	return &spySnapshotLogger{errCh: make(chan error, 8)}
}

func (l *spySnapshotLogger) Debug(string, ...logging.Field) {}
func (l *spySnapshotLogger) Info(string, ...logging.Field)  {}
func (l *spySnapshotLogger) Warn(string, ...logging.Field)  {}
func (l *spySnapshotLogger) Fatal(string, error, ...logging.Field) {
}
func (l *spySnapshotLogger) WithFields(...logging.Field) logging.Logger  { return l }
func (l *spySnapshotLogger) WithContext(context.Context) logging.Logger  { return l }
func (l *spySnapshotLogger) WithObjectRef(string, string) logging.Logger { return l }
func (l *spySnapshotLogger) Error(_ string, err error, _ ...logging.Field) {
	select {
	case l.errCh <- err:
	default:
	}
}

func waitForSpyError(t *testing.T, spy *spySnapshotLogger) error {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case err := <-spy.errCh:
		return err
	case <-timer.C:
		t.Fatal("timed out waiting for background error log")
		return nil
	}
}

func TestCoverageElevation_BackgroundErrorLoggingPaths(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// 1. ExpandCheckSnapshot logs error when background expansion fails on missing input.
	expandSpy := newSpySnapshotLogger()
	require.NoError(t, ExpandCheckSnapshot(
		filepath.Join(tmpDir, "missing-input.jsonl"),
		filepath.Join(tmpDir, "out.jsonl"),
		expandSpy,
	))
	require.Error(t, waitForSpyError(t, expandSpy))

	// 2. SaveCheckSnapshot logs error when snapshotPath collides with an existing file.
	conflictFile := filepath.Join(tmpDir, "existing-file")
	require.NoError(t, fileutil.WriteFile(conflictFile, []byte("blocker"), paths.FilePerm600))

	saveSpy := newSpySnapshotLogger()
	require.NoError(t, SaveCheckSnapshot(
		[]systemcheck.CheckResult{{ObjectID: "OBJ-ERR", ObjectKind: "goal"}},
		conflictFile,
		tmpDir,
		"check",
		saveSpy,
	))
	require.Error(t, waitForSpyError(t, saveSpy))
}

func newSnapshotTestFixture(t *testing.T) (string, *spySnapshotLogger) {
	t.Helper()
	t.Parallel()
	return t.TempDir(), newSpySnapshotLogger()
}

func TestCoverageElevation_DirectoryReadErrorsAndMalformedLines(t *testing.T) {
	tmpDir, logger := newSnapshotTestFixture(t)

	// Opening a directory succeeds on POSIX, then ReadBytes fails with EISDIR (non-EOF read error).
	dirAsFile := filepath.Join(tmpDir, "dir-as-input")
	require.NoError(t, fileutil.MkdirAll(dirAsFile, paths.DirPerm755))

	_, err := LoadCheckResults(dirAsFile)
	require.Error(t, err)

	err = ExpandCheckSnapshotBackground(dirAsFile, filepath.Join(tmpDir, "unused.jsonl"), logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read snapshot line")

	// Multiple malformed lines plus trailing line without newline exercise skippedCount > 0 and EOF.
	inPath := filepath.Join(tmpDir, "multi-malformed.jsonl")
	outPath := filepath.Join(tmpDir, "multi-malformed-out.jsonl")
	raw := "{bad-1\n{bad-2\n\n{\"object_id\":\"OBJ-LAST\",\"object_kind\":\"goal\"}"
	require.NoError(t, fileutil.WriteFile(inPath, []byte(raw), paths.FilePerm600))

	require.NoError(t, ExpandCheckSnapshotBackground(inPath, outPath, logger))
	loaded, err := LoadCheckResults(outPath)
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.Equal(t, "OBJ-LAST", loaded[0].ObjectID)
}

func TestCoverageElevation_SaveJSONCollisionSymlinkRenameAndCompressErr(t *testing.T) {
	tmpDir, logger := newSnapshotTestFixture(t)

	// 1. Pre-create directories for current and adjacent seconds so WriteFileAtomic fails with EISDIR.
	collisionDir := filepath.Join(tmpDir, "json-collision")
	require.NoError(t, fileutil.MkdirAll(collisionDir, paths.DirPerm755))
	now := time.Now().UTC()
	for offset := -1; offset <= 2; offset++ {
		ts := now.Add(time.Duration(offset) * time.Second).Format("20060102-150405")
		blocker := filepath.Join(collisionDir, fmt.Sprintf("check-snapshot-%s.json", ts))
		require.NoError(t, fileutil.MkdirAll(blocker, paths.DirPerm755))
	}
	err := SaveCheckSnapshotBackground(
		[]systemcheck.CheckResult{{ObjectID: "OBJ-1"}},
		collisionDir,
		tmpDir,
		"check",
		logger,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write snapshot file")

	// 2. Rename collision: destination symlink name is an existing non-empty directory.
	symlinkDir := filepath.Join(tmpDir, "symlink-collision")
	targetBlockDir := filepath.Join(symlinkDir, "check-snapshot-latest.json")
	require.NoError(t, fileutil.MkdirAll(targetBlockDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(targetBlockDir, "keep"), []byte("1"), paths.FilePerm600))

	err = swapSymlinkAtomic(symlinkDir, "check-snapshot-latest.json", "check-snapshot-1.json")
	require.Error(t, err)

	// 3. CreateCompressedSnapshot fails cleanly when an object fails JSON checksum marshaling.
	saveCtx := &SnapshotSaveContext{
		SnapshotPath: tmpDir,
		Logger:       logger,
	}
	badObjs := []map[string]any{{"object_id": "BAD-1", "invalid": errJSONMarshaler{}}}
	SaveCompressedSnapshot(saveCtx, badObjs, now)
}

func TestCoverageElevation_ExpandSyncFailureOnDevNull(t *testing.T) {
	tmpDir, logger := newSnapshotTestFixture(t)

	// Build 1001 valid lines so periodic sync (every 1000) and final sync both run on os.DevNull.
	inPath := filepath.Join(tmpDir, "sync-test.jsonl")
	var sb strings.Builder
	for i := 0; i < 1001; i++ {
		data, err := json.Marshal(systemcheck.CheckResult{ObjectID: fmt.Sprintf("SYNC-%d", i)})
		require.NoError(t, err)
		sb.Write(data)
		sb.WriteByte('\n')
	}
	require.NoError(t, fileutil.WriteFile(inPath, []byte(sb.String()), paths.FilePerm600))

	// On POSIX (macOS/Linux), fsync on /dev/null returns EINVAL/ENOTSUP, covering periodic + final sync error paths.
	err := ExpandCheckSnapshotBackground(inPath, os.DevNull, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to sync expanded snapshot output")
}
