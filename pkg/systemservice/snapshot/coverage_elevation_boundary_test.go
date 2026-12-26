// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package snapshot

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errYAMLMarshaler struct{}

func (errYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("forced yaml marshal failure")
}

type failingAfterWriter struct {
	remaining int
	writes    int
}

func (w *failingAfterWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.remaining <= 0 {
		return 0, errors.New("forced writer failure")
	}
	w.remaining--
	return len(p), nil
}

func TestCapture_DefaultExecRunnerMissingBinary(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	missingBin := filepath.Join(root, "does-not-exist-zqk-bin")
	_, err := Capture(CaptureOptions{
		ProjectRoot: root,
		Reason:      "exercise defaultExecRunner error path",
		BinaryPath:  missingBin,
		Now:         func() time.Time { return time.UnixMilli(1700000001234) },
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to generate snapshot")
}

func setupSnapshotBoundaryEnv(t *testing.T) (string, logging.Logger) {
	t.Helper()
	t.Parallel()
	return t.TempDir(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func TestExpand_ExplicitLoggerAndWriteErrorPropagation(t *testing.T) {
	root, logger := setupSnapshotBoundaryEnv(t)

	// Expand with OutputDir pointing to an existing regular file propagates WriteExpandedObjects error.
	snapPath := filepath.Join(root, "valid.csnap")
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{objects.FieldKeyID: "BLI-EXP-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "One"},
	})
	fileBlocker := filepath.Join(root, "output-is-file")
	require.NoError(t, fileutil.WriteStandardFile(fileBlocker, []byte("blocker")))

	_, err := Expand(context.Background(), ExpandOptions{
		CSnapFile:   snapPath,
		ProjectRoot: root,
		OutputDir:   fileBlocker,
		ShowObject:  -1,
		Logger:      logger,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create output directory")
}

func TestWriteExpandedObjects_NilMarshalAndDirectoryCollisionErrors(t *testing.T) {
	root, logger := setupSnapshotBoundaryEnv(t)

	// Nil object in slice is skipped cleanly.
	outNil := filepath.Join(root, "nil-out")
	written, skipped, err := WriteExpandedObjects(context.Background(), []map[string]any{nil}, outNil, 2, logger)
	require.NoError(t, err)
	assert.Equal(t, 0, written)
	assert.Equal(t, 1, skipped)

	// Custom yaml.Marshaler error triggers marshal error branch in writeExpandedObject.
	outMarshal := filepath.Join(root, "marshal-out")
	_, _, err = WriteExpandedObjects(context.Background(), []map[string]any{
		{
			objects.FieldKeyID:   "BLI-BAD-YAML",
			objects.FieldKeyKind: objects.KindBacklogItem,
			"bad":                errYAMLMarshaler{},
		},
	}, outMarshal, 1, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to marshal object")

	// Pre-existing directory at target .yaml path triggers WriteFile IO failure deterministically.
	outWrite := filepath.Join(root, "write-out")
	kindDir := filepath.Join(outWrite, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	collisionDir := filepath.Join(kindDir, "BLI-DIR-COLLIDE.yaml")
	require.NoError(t, fileutil.MkdirAll(collisionDir, paths.DirPerm755))

	_, _, err = WriteExpandedObjects(context.Background(), []map[string]any{
		{objects.FieldKeyID: "BLI-DIR-COLLIDE", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "A"},
		{objects.FieldKeyID: "BLI-DIR-COLLIDE", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "B"},
	}, outWrite, 2, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write object")
}

func TestVerify_IOFailurePropagationAndCorruptSnapshot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	store := &stubStorage{
		objs: map[string]map[string]any{
			"BLI-MATCH":    {objects.FieldKeyID: "BLI-MATCH", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Same"},
			"BLI-MISMATCH": {objects.FieldKeyID: "BLI-MISMATCH", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "LiveTitle"},
		},
	}

	// Missing/corrupt snapshot fails inside Verify after initial header write.
	corruptPath := filepath.Join(root, "corrupt.csnap")
	require.NoError(t, fileutil.WriteStandardFile(corruptPath, []byte("corrupt")))
	_, err := Verify(context.Background(), VerifyOptions{
		CSnapFile: corruptPath,
		Storage:   store,
		Out:       &bytes.Buffer{},
	})
	require.Error(t, err)

	// Build a snapshot that exercises MaxObjects, NotFound, Match, Mismatch with diffs, and Summary writes.
	snapPath := filepath.Join(root, "iofail.csnap")
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{objects.FieldKeyID: "BLI-NOT-FOUND", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Gone"},
		{objects.FieldKeyID: "BLI-MATCH", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Same"},
		{objects.FieldKeyID: "BLI-MISMATCH", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "SnapTitle"},
		{objects.FieldKeyID: "BLI-EXTRA", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "CappedByMax"},
	})

	// Count total writes on a clean run so we can deterministically fail every single write position.
	probe := &failingAfterWriter{remaining: 1000}
	stats, err := Verify(context.Background(), VerifyOptions{
		CSnapFile:  snapPath,
		Storage:    store,
		MaxObjects: 3,
		Out:        probe,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Verified)
	assert.Equal(t, 1, stats.NotFound)
	assert.Equal(t, 1, stats.Mismatches)
	require.Greater(t, probe.writes, 5)

	for failAt := range probe.writes {
		w := &failingAfterWriter{remaining: failAt}
		_, werr := Verify(context.Background(), VerifyOptions{
			CSnapFile:  snapPath,
			Storage:    store,
			MaxObjects: 3,
			Out:        w,
		})
		require.Error(t, werr, "expected Verify to fail when writer fails at write index %d", failAt)
	}
}

func TestVerify_CompareSpecificFieldsMismatchAndMapValueDiff(t *testing.T) {
	t.Parallel()

	// Specific fields mismatch path.
	match, diffs := CompareObjects(
		map[string]any{"title": "alpha", "status": "open"},
		map[string]any{"title": "beta", "status": "open"},
		[]string{"title", "status"},
	)
	assert.False(t, match)
	assert.Contains(t, diffs, "title")
	assert.NotContains(t, diffs, "status")

	// Metadata fields present in expanded object are ignored during full comparison.
	metaMatch, metaDiffs := CompareObjects(
		map[string]any{"title": "alpha", "created_at": "2026-01-01T00:00:00Z"},
		map[string]any{"title": "alpha"},
		nil,
	)
	assert.True(t, metaMatch)
	assert.Empty(t, metaDiffs)

	// Maps with identical keys and length but different values.
	assert.False(t, snapshotValuesEqual(
		map[string]any{"env": "prod", "tier": 1},
		map[string]any{"env": "staging", "tier": 1},
	))

	// OutputVerificationResult writer errors on mismatch header and diff line.
	require.Error(t, OutputVerificationResult(&failingAfterWriter{remaining: 0}, "BLI-1", false, map[string]string{"a": "1"}, 0, nil))
	require.Error(t, OutputVerificationResult(&failingAfterWriter{remaining: 1}, "BLI-1", false, map[string]string{"a": "1"}, 0, nil))

	// OutputVerificationSummary writer error mid-summary.
	require.Error(t, OutputVerificationSummary(&failingAfterWriter{remaining: 2}, VerificationStats{Verified: 1}, 1, false))
}
