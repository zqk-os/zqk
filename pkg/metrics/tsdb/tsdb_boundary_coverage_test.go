package tsdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileTSDB_AndMemoryTSDB_BoundaryPaths(t *testing.T) {
	// 1. OpenFileTSDB: empty root and non-directory file root fail closed
	_, err := OpenFileTSDB("")
	require.Error(t, err)

	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), 0o600))
	_, err = OpenFileTSDB(blockerFile)
	require.Error(t, err)

	// 2. FileTSDB Write/Read boundary paths (canceled ctx, empty metric, zero timestamp)
	db, err := OpenFileTSDB(filepath.Join(t.TempDir(), "tsdb"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, db.Write(canceledCtx, "cpu", DataPoint{Value: 1.25}), context.Canceled)
	_, err = db.Read(canceledCtx, "cpu", time.Now().Add(-time.Hour), time.Now())
	require.ErrorIs(t, err, context.Canceled)

	require.Error(t, db.Write(context.Background(), "", DataPoint{Value: 1.0}))
	_, err = db.Read(context.Background(), "", time.Now().Add(-time.Hour), time.Now())
	require.Error(t, err)

	before := time.Now().UTC().Add(-time.Second)
	require.NoError(t, db.Write(context.Background(), "zero_ts_metric", DataPoint{Value: 2.5}))
	pts, err := db.Read(context.Background(), "zero_ts_metric", before, time.Now().UTC().Add(time.Second))
	require.NoError(t, err)
	require.Len(t, pts, 1)
	assert.InDelta(t, 2.5, pts[0].Value, 0.001)

	// Write a second metric without reading so Close() exercises active writer shutdown.
	require.NoError(t, db.Write(context.Background(), "unflushed_metric", DataPoint{Value: 3.75}))
	require.NoError(t, db.Close())

	// 3. MemoryTSDB ring-buffer retention cap (> DefaultMaxPointsPerMetric) and canceled ctx
	mem := NewMemoryTSDB()
	require.ErrorIs(t, mem.Write(canceledCtx, "m", DataPoint{Value: 1}), context.Canceled)
	_, err = mem.Read(canceledCtx, "m", before, time.Now())
	require.ErrorIs(t, err, context.Canceled)

	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for i := 0; i < DefaultMaxPointsPerMetric+5; i++ {
		require.NoError(t, mem.Write(context.Background(), "ring", DataPoint{
			Timestamp: base.Add(time.Duration(i) * time.Second),
			Value:     float64(i),
		}))
	}
	got, err := mem.Read(context.Background(), "ring", base, base.Add(2000*time.Second))
	require.NoError(t, err)
	require.Len(t, got, DefaultMaxPointsPerMetric)
	assert.Equal(t, float64(5), got[0].Value)
	require.NoError(t, mem.Close())
}
