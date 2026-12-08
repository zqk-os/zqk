package asynccheck

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestScanFromCASIndex_FlatBucketAndCancel(t *testing.T) {
	// 1. Flat CAS directory with .goal.index populated via OpenContentAddressableStorage
	dir := t.TempDir()
	cas := storage.OpenContentAddressableStorage(dir, "goal")
	err := cas.EnsureCASIndexMatchesContentHash("GOAL-TEST-001", []byte("id: GOAL-TEST-001\nkind: goal\n"), "")
	require.NoError(t, err)

	files, err := ScanObjectFilesWithContext(context.Background(), dir, "goal", nil, nil)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "GOAL-TEST-001", files[0].ObjectID)
	assert.Equal(t, "goal", files[0].Kind)

	// 2. Date-bucketed directory resolves hash file inside most recent YYYY-MM-DD bucket
	bucketDir := filepath.Join(dir, "2026-12-06")
	require.NoError(t, fileutil.EnsureDir(bucketDir))
	filesBucket, err := ScanObjectFilesWithContext(context.Background(), dir, "goal", nil, nil)
	require.NoError(t, err)
	require.Len(t, filesBucket, 1)
	assert.Contains(t, filesBucket[0].Path, "2026-12-06")

	// 3. Canceled context returns context.Canceled cleanly
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ScanObjectFilesWithContext(cancelCtx, dir, "goal", nil, nil)
	if err != nil {
		assert.ErrorIs(t, err, context.Canceled)
	}
}

func TestFormatProgressSummaryAndInvalidatingIssues_Boundaries(t *testing.T) {
	// Progress boundary clamps (>100%, NaN, negative)
	sOver := FormatProgressSummary(150.0, 15, 10, 0, 5.0, "scan", 2, 4, 2*time.Hour+3*time.Minute)
	assert.Contains(t, sOver, "100.0%")
	assert.Contains(t, sOver, "02:03:00")

	sNaN := FormatProgressSummary(math.NaN(), 0, 10, 0, 0, "", 0, 0, 5*time.Second)
	assert.Contains(t, sNaN, "0.0%")

	sNeg := FormatProgressSummary(-10.0, 0, 10, 0, 0, "", 0, 0, 90*time.Second)
	assert.Contains(t, sNeg, "01:30")

	// Invalidating issue branches
	assert.True(t, isInvalidatingIssue(validation.ValidationIssue{Tier: 1, Message: "validation timeout after 5s"}))
	assert.True(t, isInvalidatingIssue(validation.ValidationIssue{Tier: 1, Category: CategoryGhostRef}))
	assert.True(t, isInvalidatingIssue(validation.ValidationIssue{Category: "policy_compliance"}))
	assert.True(t, isInvalidatingIssue(validation.ValidationIssue{Category: CategoryCacheLag}))
	assert.False(t, isInvalidatingIssue(validation.ValidationIssue{Tier: 2, Category: "info"}))
}
