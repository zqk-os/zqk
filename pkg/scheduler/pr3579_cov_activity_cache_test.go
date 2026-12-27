package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const pr3579CacheJobID = "SCH-PR3579-CACHE"

func pr3579ActivityCachePath(root string) string {
	return filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, activityCacheFile)
}

func pr3579WriteActivityCacheFile(t *testing.T, root string, data []byte) {
	t.Helper()
	path := pr3579ActivityCachePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(path, data, paths.FilePerm600))
}

func pr3579NewLocalActivityCache(t *testing.T) *ActivityCache {
	t.Helper()
	c, ok := NewActivityCache().(*ActivityCache)
	require.True(t, ok)
	t.Cleanup(c.Stop)
	return c
}

func TestActivityCacheEntry_LastTerminalPicksLatestOutcome(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var nilEntry *ActivityCacheEntry
	at, status := nilEntry.LastTerminal()
	assert.True(t, at.IsZero())
	assert.Empty(t, status)

	at, status = (&ActivityCacheEntry{LastStarted: t0}).LastTerminal()
	assert.True(t, at.IsZero(), "a run that never finished has no terminal outcome")
	assert.Empty(t, status)

	at, status = (&ActivityCacheEntry{LastCompleted: t0, LastFailed: t0.Add(time.Second)}).LastTerminal()
	assert.Equal(t, t0.Add(time.Second), at)
	assert.Equal(t, jobExecStateFailed, status)

	at, status = (&ActivityCacheEntry{LastCompleted: t0.Add(time.Second), LastFailed: t0}).LastTerminal()
	assert.Equal(t, t0.Add(time.Second), at)
	assert.Equal(t, jobExecStateCompleted, status)
}

func TestReadActivityCacheEntry_ReadsOnDiskHistory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	entry, ok, err := ReadActivityCacheEntry(emptyValue, pr3579CacheJobID)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, entry)

	_, ok, err = ReadActivityCacheEntry(root, pr3579CacheJobID)
	require.NoError(t, err, "a project without history is not an error")
	assert.False(t, ok)

	data, err := json.Marshal(map[string]any{"entries": map[string]*ActivityCacheEntry{
		pr3579CacheJobID: {JobID: pr3579CacheJobID, TotalCompleted: 3, LastDefinitionRevision: "abc123def456"},
	}})
	require.NoError(t, err)
	pr3579WriteActivityCacheFile(t, root, data)

	entry, ok, err = ReadActivityCacheEntry(root, pr3579CacheJobID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 3, entry.TotalCompleted)
	assert.Equal(t, "abc123def456", entry.LastDefinitionRevision)

	_, ok, err = ReadActivityCacheEntry(root, "SCH-PR3579-ABSENT")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestReadActivityCacheEntry_ReportsUnreadableHistory(t *testing.T) {
	t.Parallel()
	corrupt := t.TempDir()
	pr3579WriteActivityCacheFile(t, corrupt, []byte("{truncated"))
	_, ok, err := ReadActivityCacheEntry(corrupt, pr3579CacheJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse activity cache")
	assert.False(t, ok)

	isDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(pr3579ActivityCachePath(isDir), paths.DirPerm750))
	_, ok, err = ReadActivityCacheEntry(isDir, pr3579CacheJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read activity cache")
	assert.False(t, ok)
}

func TestActivityCache_LoadCacheDiscardsCorruptOrStaleFiles(t *testing.T) {
	t.Parallel()
	c := pr3579NewLocalActivityCache(t)
	root := t.TempDir()
	c.UpdateEvent(pr3579CacheJobID, auditEventSchedulerStarted, 0, nil)

	pr3579WriteActivityCacheFile(t, root, []byte("not json"))
	require.NoError(t, c.LoadCache(root))
	_, kept := c.GetEntry(pr3579CacheJobID)
	assert.True(t, kept, "an unparseable file resets metadata but keeps in-memory entries")
	require.NotNil(t, c.GetMetadata())
	assert.Equal(t, root, c.GetMetadata().ProjectRoot)

	pr3579WriteActivityCacheFile(t, root, []byte(`{"metadata":{"version":"0.1"},"entries":{}}`))
	require.NoError(t, c.LoadCache(root))
	_, kept = c.GetEntry(pr3579CacheJobID)
	assert.False(t, kept, "a version mismatch starts from an empty cache")
	assert.Equal(t, activityCacheVersion, c.GetMetadata().Version)
}

func TestActivityCache_CacheDirOverrideAndUncacheableIDs(t *testing.T) {
	t.Parallel()
	c := pr3579NewLocalActivityCache(t)
	c.cacheDir = t.TempDir()
	assert.Equal(t, filepath.Join(c.cacheDir, activityCacheFile), c.getCacheFilePath("/ignored/root"))

	longID := "SCH-" + strings.Repeat("x", maxSchedulerJobIDLenForCache)
	c.UpdateEvent(longID, auditEventSchedulerStarted, 0, nil)
	_, stored := c.GetEntry(longID)
	assert.False(t, stored, "legacy long job IDs are never cached")

	c.entries[longID] = &ActivityCacheEntry{JobID: longID}
	c.UpdateEvent(pr3579CacheJobID, "scheduler_job_failed", time.Second, nil)
	require.NoError(t, c.doSaveCache("/ignored/root"))

	data, err := fileutil.ReadFile(filepath.Join(c.cacheDir, activityCacheFile))
	require.NoError(t, err)
	var saved struct {
		Entries map[string]*ActivityCacheEntry `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(data, &saved))
	assert.NotContains(t, saved.Entries, longID, "long IDs are pruned on save")
	require.Contains(t, saved.Entries, pr3579CacheJobID)
	assert.Equal(t, FailureReasonCommandError, saved.Entries[pr3579CacheJobID].LastFailureReasonClass,
		"a failure without an error message is still classified")
}

func TestActivityCache_RecordDefinitionRevisionGuards(t *testing.T) {
	t.Parallel()
	c := pr3579NewLocalActivityCache(t)
	c.UpdateEvent(pr3579CacheJobID, auditEventSchedulerStarted, 0, nil)

	c.RecordDefinitionRevision(emptyValue, "abc")
	c.RecordDefinitionRevision(pr3579CacheJobID, emptyValue)
	entry, ok := c.GetEntry(pr3579CacheJobID)
	require.True(t, ok)
	assert.Empty(t, entry.LastDefinitionRevision)

	ctx := contextWithJobDefinition(context.Background(), &ScheduledJob{ID: pr3579CacheJobID, CommandArgs: []string{"v2"}})
	recordActivityDefinitionRevision(ctx, c, pr3579CacheJobID, "scheduler_job_completed")
	entry, ok = c.GetEntry(pr3579CacheJobID)
	require.True(t, ok)
	assert.Empty(t, entry.LastDefinitionRevision, "only a run start records the revision")

	recordActivityDefinitionRevision(ctx, c, pr3579CacheJobID, auditEventSchedulerStarted)
	entry, ok = c.GetEntry(pr3579CacheJobID)
	require.True(t, ok)
	assert.Len(t, entry.LastDefinitionRevision, definitionRevisionHexLen)
}
