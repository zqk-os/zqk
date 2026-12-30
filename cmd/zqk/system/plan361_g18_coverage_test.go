// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type fakeWave3CASHandle struct{}

func (fakeWave3CASHandle) GetIndex() *storage.IDIndex              { return nil }
func (fakeWave3CASHandle) GetFilePathForID(string) (string, error) { return "", nil }
func (fakeWave3CASHandle) Create(string, []byte, ...string) error  { return nil }
func (fakeWave3CASHandle) GetHashForID(string) (string, error)     { return "", nil }

type fakeWave9Closer struct {
	err    error
	called bool
}

func (f *fakeWave9Closer) Shutdown(context.Context) error {
	f.called = true
	return f.err
}

func TestPlan361G18_ValidationDebugObjects(t *testing.T) {
	prevIDs := debugObjectIDs
	t.Cleanup(func() {
		debugObjectIDs = prevIDs
		debugObjectIDsOnce = sync.Once{}
	})

	assert.False(t, isDebugValidationObject(""))

	t.Setenv("ZQK_DEBUG_VALIDATION_OBJECT_IDS", "")
	debugObjectIDs = nil
	debugObjectIDsOnce = sync.Once{}
	assert.False(t, isDebugValidationObject("OBJ-1"))

	t.Setenv("ZQK_DEBUG_VALIDATION_OBJECT_IDS", " OBJ-1 , , OBJ-2 ")
	debugObjectIDs = nil
	debugObjectIDsOnce = sync.Once{}
	assert.True(t, isDebugValidationObject("OBJ-1"))
	assert.True(t, isDebugValidationObject("OBJ-2"))
	assert.False(t, isDebugValidationObject("OBJ-3"))
}

func TestPlan361G18_ValidationScannerForScheduler(t *testing.T) {
	ctx := context.Background()
	scanner := NewValidationScannerForScheduler()

	n, err := scanner.EnqueueAll(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	n, err = scanner.EnqueueAll(ctx, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	proj := testkit.PrepareIsolatedTempProject(t, nil)
	projectRoot, err := setupSystemTestEnvironmentRoot(t, proj.Root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if waitErr := WaitProjectCacheBackgroundWork(context.Background(), projectRoot); waitErr != nil {
			t.Errorf("WaitProjectCacheBackgroundWork: %v", waitErr)
		}
	})

	criteriaDir := datacell.CellCASPrimaryDir(projectRoot, "criteria")
	require.NoError(t, fileutil.MkdirAll(criteriaDir, paths.DirPerm755))
	critPath := filepath.Join(criteriaDir, "CRIT-G18.yaml")
	critYAML := "id: CRIT-G18\nkind: criteria\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\nstatus: not_started\ntitle: G18\n"
	require.NoError(t, fileutil.WriteFile(critPath, []byte(critYAML), paths.FilePerm644))

	cache := GetGlobalObjectIDCache()
	cache.Clear()
	t.Cleanup(func() { cache.Clear() })
	require.NoError(t, cache.BuildCache(ctx, projectRoot, true))
	require.True(t, cache.IsPopulatedForProject(projectRoot))

	n, err = scanner.EnqueueAll(ctx, projectRoot)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 0)

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	n, err = scanner.EnqueueAll(cancelledCtx, projectRoot)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestPlan361G18_VendorPurgeLiveError(t *testing.T) {
	t.Parallel()

	cmd := NewVendorPurgeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(isolatedVendorPurgeProjectRoot(t)))
	cmd.SetArgs([]string{
		"--execute",
		"--confirm",
		"--vendor", "not-a-real-vendor",
		"--home", t.TempDir(),
		"-f", "json",
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vendor-purge live")
	assert.Contains(t, err.Error(), "unknown vendor")
}

func TestPlan361G18_Wave10Helpers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.NotNil(t, wave10StorageContext())
	assert.NotNil(t, wave10OpenFileCAS(dir, "goal"))
	assert.NotNil(t, wave10OpenStorageCAS(dir, "goal"))
	assert.NotNil(t, wave10ResolveServiceManager())
	assert.NotNil(t, wave10CreateAuditRouter(dir, nil))

	assert.Equal(t, emptyValue, wave10OptionalFlagString(nil, "str"))

	cmd := &cobra.Command{Use: "test"}
	assert.Equal(t, emptyValue, wave10OptionalFlagString(cmd, "missing"))

	cmd.Flags().String("str", "hello", "")
	assert.Equal(t, "hello", wave10OptionalFlagString(cmd, "str"))

	cmd.Flags().Int("num", 42, "")
	assert.Equal(t, emptyValue, wave10OptionalFlagString(cmd, "num"))
}

func TestPlan361G18_Wave3Helpers(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "primary", wave3FirstString("primary", "secondary"))

	hash := strings.Repeat("a", 64)
	_, err := wave3EnqueueGlobalCASIndexUpdate("fix", "OBJ-1", hash, fakeWave3CASHandle{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported CAS handle type")

	cas := storage.NewContentAddressableStorage(t.TempDir(), "goal")
	ch, err := wave3EnqueueGlobalCASIndexUpdate("fix", "OBJ-1", hash, cas)
	require.NoError(t, err)
	require.NotNil(t, ch)

	logger := logging.GetLoggerFromProfile("test")
	doneOK := make(chan error, 1)
	doneOK <- nil
	assert.True(t, wave3WaitCASIndexUpdate(logger, doneOK, "OBJ-1", "fix", hash, "timeout", "fail"))

	doneErr := make(chan error, 1)
	doneErr <- errors.New("index update failed")
	assert.False(t, wave3WaitCASIndexUpdate(logger, doneErr, "OBJ-1", "fix", hash, "timeout", "fail"))
}

func TestPlan361G18_Wave9Helpers(t *testing.T) {
	ctx := context.Background()
	prevFactory := wave9StorageFactoryProvider
	wave9StorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("stub factory")
	}
	t.Cleanup(func() { wave9StorageFactoryProvider = prevFactory })

	_, err := openWave9StorageFactory(ctx, t.TempDir())
	require.Error(t, err)
	assert.NotNil(t, openWave9CAS(t.TempDir(), "goal"))
	assert.NotNil(t, resolveWave9HostServiceManager())
	assert.NotNil(t, buildWave9OrchestrationManager(nil, nil, nil))

	evtLogger := logging.NewEventLogger(ctx)
	stdLogger := logging.GetLoggerFromProfile("test")
	wave9LogWarn(evtLogger, "warn evt", "k", "v", errors.New("err"))
	wave9LogWarn((*logging.EventLogger)(nil), "warn nil evt", "k", "v", errors.New("err"))
	wave9LogWarn(stdLogger, "warn std", "k", "v", errors.New("err"))
	wave9LogWarn((logging.Logger)(nil), "warn nil std", "k", "v", errors.New("err"))

	wave9ShutdownBestEffort(ctx, nil, stdLogger, "nil")
	okCloser := &fakeWave9Closer{}
	wave9ShutdownBestEffort(ctx, okCloser, stdLogger, "ok")
	assert.True(t, okCloser.called)
	errCloser := &fakeWave9Closer{err: errors.New("close failed")}
	wave9ShutdownBestEffort(ctx, errCloser, stdLogger, "err")
	assert.True(t, errCloser.called)

	assert.False(t, wave9OptionalBoolFlag(nil, "b", stdLogger))
	assert.Equal(t, "", wave9OptionalStringFlag(nil, "s", stdLogger))
	assert.Equal(t, 0, wave9OptionalIntFlag(nil, "i", stdLogger))

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("b", true, "")
	cmd.Flags().String("s", "val", "")
	cmd.Flags().Int("i", 7, "")
	assert.True(t, wave9OptionalBoolFlag(cmd, "b", stdLogger))
	assert.Equal(t, "val", wave9OptionalStringFlag(cmd, "s", stdLogger))
	assert.Equal(t, 7, wave9OptionalIntFlag(cmd, "i", stdLogger))
	assert.False(t, wave9OptionalBoolFlag(cmd, "s", stdLogger))
	assert.Equal(t, "", wave9OptionalStringFlag(cmd, "i", stdLogger))
	assert.Equal(t, 0, wave9OptionalIntFlag(cmd, "b", stdLogger))
}
