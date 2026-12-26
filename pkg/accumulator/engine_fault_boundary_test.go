package accumulator

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

var errSimulatedMarshalFail = errors.New("simulated marshal failure")

type marshalFailPayload struct {
	Label string `json:"label"`
}

func (m marshalFailPayload) MarshalJSON() ([]byte, error) {
	return nil, errSimulatedMarshalFail
}

func (m *marshalFailPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		Label string `json:"label"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.Label = raw.Label
	return nil
}

type marshalFailAccumulator struct {
	name string
}

func (a *marshalFailAccumulator) Name() string { return a.name }
func (a *marshalFailAccumulator) DefaultPayload() marshalFailPayload {
	return marshalFailPayload{Label: "default"}
}
func (a *marshalFailAccumulator) ApplyEvent(*lifecycle.LifecycleEvent) bool { return false }
func (a *marshalFailAccumulator) BuildPayload() marshalFailPayload {
	return marshalFailPayload{Label: "built"}
}
func (a *marshalFailAccumulator) ScanFromStorage(context.Context, storage.ObjectStorageProvider) error {
	return nil
}

type heartbeatHookAccumulator struct {
	name    string
	onBuild func()
}

func (a *heartbeatHookAccumulator) Name() string { return a.name }
func (a *heartbeatHookAccumulator) DefaultPayload() DummyPayload {
	return DummyPayload{Note: "default"}
}
func (a *heartbeatHookAccumulator) ApplyEvent(*lifecycle.LifecycleEvent) bool { return false }
func (a *heartbeatHookAccumulator) BuildPayload() DummyPayload {
	if a.onBuild != nil {
		a.onBuild()
	}
	return DummyPayload{Count: 1, Note: "heartbeat"}
}
func (a *heartbeatHookAccumulator) ScanFromStorage(context.Context, storage.ObjectStorageProvider) error {
	return nil
}

func TestEngine_WriteAndLoadFaultBoundaries(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// 1. Marshal failure in writeEnvelope
	marshalEng, err := NewEngine[marshalFailPayload](AccumulatorSpec{
		Name:        "marshal-fail",
		StoragePath: filepath.Join(tmpDir, "marshal_fail.json"),
	}, &marshalFailAccumulator{name: "marshal-fail"})
	require.NoError(t, err)
	err = marshalEng.SaveToLiteFile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal envelope")

	// 2. WriteFile failure via ENAMETOOLONG (>255 byte temp filename)
	longName := strings.Repeat("a", 250)
	longEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:        "long-name",
		StoragePath: filepath.Join(tmpDir, longName),
	}, &DummyAccumulator{name: "long-name"})
	require.NoError(t, err)
	err = longEng.SaveToLiteFile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write temp lite file")

	// 3. Rename failure when targetPath is an existing directory (EISDIR on darwin & linux root)
	targetDir := filepath.Join(tmpDir, "dir_blocks_rename.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(targetDir, "nested"), paths.DirPerm755))
	renameEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:        "rename-fail",
		StoragePath: targetDir,
	}, &DummyAccumulator{name: "rename-fail"})
	require.NoError(t, err)
	err = renameEng.SaveToLiteFile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rename lite file")

	// 4. LoadEnvelopeFromLiteFile Format 2 flat payload type mismatch
	badFlatPath := filepath.Join(tmpDir, "bad_flat_payload.json")
	require.NoError(t, fileutil.WriteFile(badFlatPath, []byte(`{"count":"not-an-int","note":"bad"}`), paths.FilePerm644))
	_, err = LoadEnvelopeFromLiteFile[DummyPayload](badFlatPath, "1.0.0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "neither envelope nor flat payload")
}

func TestEngine_QuiescentAndAsyncRebuildWriteErrorBoundaries(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// Seed lifecycle WAL and read its actual filesystem mtime so we avoid Chtimes/Sleep.
	walFile := prepareLifecycleWALPath(t, tmpDir)
	require.NoError(t, fileutil.WriteFile(walFile, []byte("wal-seed\n"), paths.FilePerm644))
	walInfo, err := fileutil.Stat(walFile)
	require.NoError(t, err)

	// Set materialized_at 400ms before walModTime:
	// - age >= 400ms > 50ms staleness tolerance
	// - walModTime <= matAt + 1s clock skew margin -> isQuiescentSince == true
	oldMat := walInfo.ModTime().UTC().Add(-400 * time.Millisecond)
	storagePath := filepath.Join(tmpDir, "quiescent_fail.json")
	rawJSON, err := json.Marshal(map[string]any{
		"schema_version":  "1.0.0",
		"materialized_at": oldMat.Format(time.RFC3339Nano),
		"payload":         map[string]any{"label": "persisted"},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(storagePath, rawJSON, paths.FilePerm644))

	marshalEng, err := NewEngine[marshalFailPayload](AccumulatorSpec{
		Name:               "quiescent-write-err",
		ProjectRoot:        tmpDir,
		StoragePath:        storagePath,
		StalenessTolerance: 50 * time.Millisecond,
	}, &marshalFailAccumulator{name: "quiescent-write-err"})
	require.NoError(t, err)

	// 1. GetOrRecoverPayload quiescent touch swallows writeEnvelope error cleanly.
	env, err := marshalEng.GetOrRecoverPayload(context.Background(), &MockStorageProvider{})
	require.NoError(t, err)
	require.NotNil(t, env)
	assert.False(t, env.Stale)
	assert.Equal(t, "persisted", env.Payload.Label)

	// 2. persistWALHeartbeat existing-file writeEnvelope error is logged cleanly.
	marshalEng.persistWALHeartbeat(time.Now().UTC())

	// 3. TriggerAsyncRebuild scan succeeds, SaveToLiteFile fails (file blocks state dir).
	blocker := filepath.Join(tmpDir, "blocker_file")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	saveFailEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:           "async-save-fail",
		StoragePath:    filepath.Join(blocker, "nested", "lite.json"),
		RebuildTimeout: time.Second,
	}, &DummyAccumulator{name: "async-save-fail"})
	require.NoError(t, err)

	require.True(t, saveFailEng.TriggerAsyncRebuild(&MockStorageProvider{}))
	assert.True(t, saveFailEng.WaitUntilIdle(2*time.Second))
}

func TestEngine_SubscribeWALHeartbeatAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	// 1. SubscribeWAL returns immediately when GetOrCreateLifecycleWAL fails (.zqk is a file).
	badRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644))
	badWalEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:        "bad-wal-root",
		ProjectRoot: badRoot,
	}, &DummyAccumulator{name: "bad-wal-root"})
	require.NoError(t, err)
	badWalEng.SubscribeWAL(context.Background(), nil)

	// 2. Zero StalenessTolerance triggers default 1-minute heartbeat interval guard.
	zeroTolRoot := t.TempDir()
	t.Cleanup(func() {
		if closeErr := lifecycle.CloseLifecycleWAL(zeroTolRoot); closeErr != nil {
			t.Errorf("CloseLifecycleWAL(%s): %v", zeroTolRoot, closeErr)
		}
	})
	zeroTolEng := &Engine[DummyPayload]{
		spec: AccumulatorSpec{
			Name:               "zero-tol",
			ProjectRoot:        zeroTolRoot,
			StoragePath:        filepath.Join(zeroTolRoot, "zero_tol.json"),
			StalenessTolerance: 0,
			PollInterval:       5 * time.Millisecond,
		},
		acc: &DummyAccumulator{name: "zero-tol"},
	}
	zeroCtx, zeroCancel := context.WithCancel(context.Background())
	zeroTolEng.StartBackgroundWALSubscriber(zeroCtx, nil)
	zeroCancel()
	zeroTolEng.WaitBackgroundWALSubscribers()

	// 3. Heartbeat branch fires deterministically and writes a parseable cursor checkpoint.
	hbRoot := t.TempDir()
	t.Cleanup(func() {
		if closeErr := lifecycle.CloseLifecycleWAL(hbRoot); closeErr != nil {
			t.Errorf("CloseLifecycleWAL(%s): %v", hbRoot, closeErr)
		}
	})
	heartbeatFired := make(chan struct{})
	signalOnce := sync.OnceFunc(func() { close(heartbeatFired) })
	hbStorage := filepath.Join(hbRoot, "hb_state.json")
	hbEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:               "hb-engine",
		ProjectRoot:        hbRoot,
		StoragePath:        hbStorage,
		StalenessTolerance: 4 * time.Millisecond,
		PollInterval:       2 * time.Millisecond,
	}, &heartbeatHookAccumulator{name: "hb-engine", onBuild: signalOnce})
	require.NoError(t, err)

	hbCtx, hbCancel := context.WithCancel(context.Background())
	hbEng.StartBackgroundWALSubscriber(hbCtx, nil)
	select {
	case <-heartbeatFired:
	case <-time.After(2 * time.Second):
		hbCancel()
		hbEng.WaitBackgroundWALSubscribers()
		t.Fatal("timed out waiting for WAL heartbeat persistence")
	}
	hbCancel()
	hbEng.WaitBackgroundWALSubscribers()

	// 4. Valid checkpoint cursor round-trips through loadWALCheckpoint.
	cursorPath := filepath.Join(hbRoot, "valid.cursor")
	wantCursor := walutil.ReplayCursor{Offset: 128}
	require.NoError(t, fileutil.WriteFile(cursorPath, walutil.FormatReplayCursorCheckpoint(wantCursor), paths.FilePerm644))
	gotCursor := hbEng.loadWALCheckpoint(cursorPath)
	assert.Equal(t, wantCursor, gotCursor)

	// 5. flushWALMutation logs SaveToLiteFile error and drops non-blocking notify when channel is full.
	blocker := filepath.Join(hbRoot, "flush_blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	flushEng, err := NewEngine[DummyPayload](AccumulatorSpec{
		Name:        "flush-fail",
		StoragePath: filepath.Join(blocker, "lite.json"),
	}, &DummyAccumulator{name: "flush-fail"})
	require.NoError(t, err)
	fullCh := make(chan struct{}, 1)
	fullCh <- struct{}{}
	flushEng.flushWALMutation(time.Now().UTC(), "", wantCursor, fullCh)
}
