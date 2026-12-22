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
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubStorage struct {
	storage.ObjectStorageProvider
	objs map[string]map[string]any
}

func (s *stubStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, errors.New("not found")
}

func writeFixtureSnapshot(t *testing.T, path string, objs []map[string]any) {
	t.Helper()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	cs, err := storage.CreateCompressedSnapshot(objs, time.Now().UTC(), logger)
	require.NoError(t, err)
	require.NoError(t, storage.WriteCompressedSnapshot(cs, path))
}

func TestCapture_ValidationAndRunner(t *testing.T) {
	t.Parallel()

	_, err := Capture(CaptureOptions{ProjectRoot: t.TempDir()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reason")

	_, err = Capture(CaptureOptions{Reason: "incident"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root")

	fixedTime := time.UnixMilli(1700000000000)
	var capturedDir, capturedBin string
	var capturedArgs []string
	res, err := Capture(CaptureOptions{
		ProjectRoot: "/tmp/example-root",
		Reason:      "support escalation",
		Now:         func() time.Time { return fixedTime },
		ExecRunner: func(dir, bin string, args ...string) error {
			capturedDir = dir
			capturedBin = bin
			capturedArgs = args
			return nil
		},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1700000000000), res.Timestamp)
	assert.Equal(t, "/tmp/example-root", capturedDir)
	assert.Equal(t, "bin/zqk", capturedBin)
	assert.Contains(t, capturedArgs, "state-commit")

	_, err = Capture(CaptureOptions{
		ProjectRoot: "/tmp/example-root",
		Reason:      "boom",
		ExecRunner:  func(string, string, ...string) error { return errors.New("exit 1") },
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to generate snapshot")
}

func TestExpand_VerifyShowWriteAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "abc", checksumPreview("abc"))
	assert.Equal(t, "0123456789abcdef...", checksumPreview("0123456789abcdef1234"))

	var nilCtx context.Context
	_, err := Expand(nilCtx, ExpandOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")

	root := t.TempDir()
	_, err = Expand(context.Background(), ExpandOptions{CSnapFile: filepath.Join(root, "missing.csnap"), ProjectRoot: root})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	corruptPath := filepath.Join(root, "corrupt.csnap")
	require.NoError(t, fileutil.WriteStandardFile(corruptPath, []byte("invalid")))
	var eventStatuses []string
	_, err = Expand(context.Background(), ExpandOptions{
		CSnapFile:   corruptPath,
		ProjectRoot: root,
		EventEmitter: func(ev ExpandEvent) {
			eventStatuses = append(eventStatuses, ev.Status)
		},
	})
	require.Error(t, err)
	assert.Equal(t, []string{"start", "error"}, eventStatuses)

	snapPath := filepath.Join(root, "valid.csnap")
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{objects.FieldKeyID: "BLI-SNAP-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Item 1"},
		{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Missing ID"},
		{objects.FieldKeyID: "UNK-1", objects.FieldKeyKind: "unknown_kind"},
		{objects.FieldKeyID: "NO-KIND"},
	})

	eventStatuses = nil
	outDir := filepath.Join(root, "out")
	res, err := Expand(context.Background(), ExpandOptions{
		CSnapFile:   snapPath,
		ProjectRoot: root,
		OutputDir:   outDir,
		ShowObject:  -1,
		EventEmitter: func(ev ExpandEvent) {
			eventStatuses = append(eventStatuses, ev.Status)
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 4, res.ObjectsExpanded)
	assert.Equal(t, 1, res.ObjectsWritten)
	assert.Equal(t, 3, res.ObjectsSkipped)
	assert.Equal(t, []string{"start", "complete"}, eventStatuses)

	_, err = Expand(context.Background(), ExpandOptions{CSnapFile: snapPath, ProjectRoot: root, ShowObject: 99})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "out of range")

	_, _, err = WriteExpandedObjects(context.Background(), nil, "", 2, nil)
	require.Error(t, err)
}

func TestVerify_AndCompareObjects(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	snapPath := filepath.Join(root, "verify.csnap")
	ts := time.Date(2026, 6, 1, 10, 20, 30, 500000000, time.UTC)
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{
			objects.FieldKeyID:     "BLI-1",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyTitle:  "Alpha",
			"priority":             float64(1),
			"criteria_refs":        []any{"CRIT-1"},
			"labels":               map[string]any{"env": "prod"},
			"completed_at":         ts.Truncate(time.Second).Format(time.RFC3339),
			objects.FieldKeyStatus: "originated",
		},
		{
			objects.FieldKeyID:    "BLI-2",
			objects.FieldKeyKind:  objects.KindBacklogItem,
			objects.FieldKeyTitle: "Missing",
		},
	})

	store := &stubStorage{
		objs: map[string]map[string]any{
			"BLI-1": {
				objects.FieldKeyID:     "BLI-1",
				objects.FieldKeyKind:   objects.KindBacklogItem,
				objects.FieldKeyTitle:  "Alpha",
				"priority":             int(1),
				"criteria_refs":        []string{"CRIT-1"},
				"labels":               map[string]string{"env": "prod"},
				"completed_at":         ts.Format(time.RFC3339Nano),
				objects.FieldKeyStatus: "originated",
				"updated_at":           ts.Add(time.Hour).Format(time.RFC3339),
			},
		},
	}

	var out bytes.Buffer
	stats, err := Verify(context.Background(), VerifyOptions{
		CSnapFile: snapPath,
		Storage:   store,
		Out:       &out,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Verified)
	assert.Equal(t, 1, stats.NotFound)

	_, err = Verify(context.Background(), VerifyOptions{
		CSnapFile: snapPath,
		Storage:   store,
		Strict:    true,
		Out:       &out,
	})
	require.Error(t, err)

	// Negative boundaries.
	var nilCtx context.Context
	_, err = Verify(nilCtx, VerifyOptions{Storage: store})
	require.Error(t, err)
	_, err = Verify(nilCtx, VerifyOptions{CSnapFile: snapPath})
	require.Error(t, err)
	_, _, err = VerifySingleObject(nilCtx, nil, map[string]any{}, "BLI-1", nil, false)
	require.Error(t, err)
	_, _, err = VerifySingleObject(nilCtx, store, nil, "BLI-1", nil, false)
	require.Error(t, err)
	_, err = ReadAndExpandSnapshot("")
	require.Error(t, err)

	match, diffs := CompareObjects(map[string]any{"a": 1, "b": "x"}, map[string]any{"a": 1, "b": "y"}, []string{"a"})
	assert.True(t, match)
	assert.Empty(t, diffs)
}

func TestExpandSummaryVerifyOnlyAndWriteErrors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	snapPath := filepath.Join(root, "extra.csnap")
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "One"},
		{objects.FieldKeyTitle: "NoIDOrKind"},
	})

	// VerifyOnly succeeds without expanding output.
	res, err := Expand(context.Background(), ExpandOptions{
		CSnapFile:   snapPath,
		ProjectRoot: root,
		VerifyOnly:  true,
		ShowObject:  -1,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ObjectsWritten)

	// ShowObject valid index logs target object.
	res, err = Expand(context.Background(), ExpandOptions{
		CSnapFile:   snapPath,
		ProjectRoot: root,
		ShowObject:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, res.ObjectsExpanded)

	// Empty OutputDir triggers logExpandedSummary.
	res, err = Expand(context.Background(), ExpandOptions{
		CSnapFile:   snapPath,
		ProjectRoot: root,
		ShowObject:  -1,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, res.ObjectsExpanded)

	// WriteExpandedObjects handles numWorkers<=0, file-as-dir outputDir, cancelled ctx, and kind-dir collision.
	blocker := filepath.Join(root, "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	_, _, err = WriteExpandedObjects(context.Background(), nil, blocker, 0, nil)
	require.Error(t, err)

	kindCollisionOut := filepath.Join(root, "collision")
	require.NoError(t, fileutil.EnsureDir(kindCollisionOut))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(kindCollisionOut, objects.GetDirectoryFromKind(objects.KindBacklogItem)), []byte("x")))
	_, _, err = WriteExpandedObjects(context.Background(), []map[string]any{
		{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem},
	}, kindCollisionOut, 0, nil)
	require.Error(t, err)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	written, skipped, err := WriteExpandedObjects(canceledCtx, []map[string]any{
		{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem},
	}, filepath.Join(root, "canceled"), 1, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, written)
	assert.Equal(t, 0, skipped)

	// Custom binary path and nil Now work in Capture.
	capRes, err := Capture(CaptureOptions{
		ProjectRoot: root,
		Reason:      "custom bin",
		BinaryPath:  "/usr/local/bin/zqk",
		ExecRunner:  func(string, string, ...string) error { return nil },
	})
	require.NoError(t, err)
	assert.NotZero(t, capRes.Timestamp)
}

func TestVerifyMismatchesOutputAndNumericComparisons(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	snapPath := filepath.Join(root, "mismatches.csnap")
	writeFixtureSnapshot(t, snapPath, []map[string]any{
		{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Exp", "only_exp": "v1"},
		{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "MissingID"},
		{objects.FieldKeyID: "BLI-3", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "SkipByMax"},
	})
	store := &stubStorage{
		objs: map[string]map[string]any{
			"BLI-1": {objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "Live", "only_live": "v2"},
		},
	}

	// Non-strict with MaxObjects=2 records mismatch and missing ID; Out=nil uses io.Discard.
	stats, err := Verify(context.Background(), VerifyOptions{
		CSnapFile:  snapPath,
		Storage:    store,
		MaxObjects: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, stats.Mismatches)

	// Strict fails on mismatch.
	_, err = Verify(context.Background(), VerifyOptions{
		CSnapFile: snapPath,
		Storage:   store,
		Strict:    true,
	})
	require.Error(t, err)

	// OutputVerificationResult covers nil out, index>=5 match suppression, and mismatch diff output.
	require.NoError(t, OutputVerificationResult(nil, "BLI-1", true, nil, 0, nil))
	var out bytes.Buffer
	require.NoError(t, OutputVerificationResult(&out, "BLI-1", true, nil, 6, nil))
	assert.Empty(t, out.String())
	require.NoError(t, OutputVerificationResult(&out, "BLI-1", false, map[string]string{"title": "exp!=live"}, 0, []string{"title"}))
	assert.Contains(t, out.String(), "title: exp!=live")
	require.NoError(t, OutputVerificationSummary(nil, VerificationStats{Verified: 1}, 1, false))
	require.Error(t, OutputVerificationSummary(nil, VerificationStats{Mismatches: 1}, 1, true))

	// snapshotValuesEqual negative/edge branches.
	assert.True(t, snapshotValuesEqual(nil, nil))
	assert.False(t, snapshotValuesEqual(nil, "x"))
	assert.False(t, snapshotValuesEqual([]int{1}, []int{1, 2}))
	assert.False(t, snapshotValuesEqual([]int{1}, []int{2}))
	assert.False(t, snapshotValuesEqual(map[string]int{"a": 1}, map[string]int{"a": 1, "b": 2}))
	assert.False(t, snapshotValuesEqual(map[string]int{"a": 1}, map[string]int{"b": 1}))
	_, ok := parseSnapshotTimestamp("2026-01-01")
	assert.False(t, ok)
	_, ok = parseSnapshotTimestamp("not-a-timestamp-at-all-12345")
	assert.False(t, ok)
	now := time.Now().UTC().Truncate(time.Second)
	assert.True(t, snapshotValuesEqual(now, now.Format(time.RFC3339)))

	// toFloat64 covers all numeric types and non-numeric fallback.
	for _, v := range []any{int(1), int8(1), int16(1), int32(1), int64(1), uint(1), uint8(1), uint16(1), uint32(1), uint64(1), float32(1), float64(1)} {
		got, isNum := toFloat64(v)
		assert.True(t, isNum)
		assert.Equal(t, float64(1), got)
	}
	_, isNum := toFloat64("nope")
	assert.False(t, isNum)
}
