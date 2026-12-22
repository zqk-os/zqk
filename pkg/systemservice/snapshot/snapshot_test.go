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
