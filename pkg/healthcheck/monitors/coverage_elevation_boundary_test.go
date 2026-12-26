package monitors

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeSeriesPoints(t *testing.T, dir, series string, pts []metrics.TimeSeriesPoint) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	w, err := metrics.NewTimeSeriesWriter(metrics.TimeSeriesConfig{
		ChunkDuration: objectVolumeChunkWindow,
		Dir:           dir,
		Series:        series,
	})
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter: %v", err)
	}
	for _, pt := range pts {
		if err := w.Append(pt); err != nil {
			t.Fatalf("Append(%+v): %v", pt, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestCoverageElevation_SchedulerEventsMonitorReadErrorAndBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := NewSchedulerEventsMonitor()

	// Directory at summaryPath causes a non-IsNotExist ReadFile error (EISDIR).
	dirRoot := t.TempDir()
	sumDirPath := scheduler.SummaryPath(dirRoot)
	if err := fileutil.MkdirAll(sumDirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir summary dir: %v", err)
	}
	if res, err := m.Run(ctx, dirRoot); err == nil || res != nil {
		t.Fatalf("expected read error for directory summary path, got res=%+v err=%v", res, err)
	}

	// Slow-only job plus zero-run job reports degraded with slow=1, failures=0.
	slowRoot := t.TempDir()
	slowPath := scheduler.SummaryPath(slowRoot)
	if err := fileutil.MkdirAll(filepath.Dir(slowPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir slow dir: %v", err)
	}
	body, err := json.Marshal(scheduler.SchedulerMetricsSummary{
		WindowEndISO: time.Now().UTC().Format(time.RFC3339),
		JobStats: map[string]scheduler.JobExecutionStats{
			"zero_runs": {Completed: 0, Failed: 0},
			"slow_only": {Completed: 1, Failed: 0, TotalDurationSec: float64(scheduler.SlowJobThresholdSec + 10)},
		},
	})
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	if err := fileutil.WriteFile(slowPath, body, paths.FilePerm644); err != nil {
		t.Fatalf("write summary: %v", err)
	}
	res, err := m.Run(ctx, slowRoot)
	if err != nil {
		t.Fatalf("Run slowRoot: %v", err)
	}
	if res.Status != statusDegraded || !strings.Contains(res.Summary, summarySlowJobs) {
		t.Fatalf("expected degraded slow summary, got status=%q summary=%q", res.Status, res.Summary)
	}
}

func TestCoverageElevation_VolumeMonitorsStatAndReadErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name      string
		subdir    string
		seriesFmt string
		run       func(string) (*string, *string, map[string]any, error)
	}{
		{
			name:      "object_volume",
			subdir:    paths.MetricsObjectVolumeSubdir,
			seriesFmt: objectVolumeSeriesFmt,
			run: func(root string) (*string, *string, map[string]any, error) {
				r, err := (&objectVolumeMonitor{}).Run(ctx, root)
				if err != nil {
					return nil, nil, nil, err
				}
				return &r.Status, &r.Summary, r.Details, nil
			},
		},
		{
			name:      "stream_volume",
			subdir:    paths.MetricsStreamVolumeSubdir,
			seriesFmt: streamVolumeSeriesFmt,
			run: func(root string) (*string, *string, map[string]any, error) {
				r, err := (&streamVolumeMonitor{}).Run(ctx, root)
				if err != nil {
					return nil, nil, nil, err
				}
				return &r.Status, &r.Summary, r.Details, nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Regular file at .zqk causes ENOTDIR (non-IsNotExist) on Stat(metricsDir).
			statRoot := t.TempDir()
			if err := fileutil.WriteFile(filepath.Join(statRoot, paths.ProjectDataDir), []byte("not-a-dir"), paths.FilePerm644); err != nil {
				t.Fatalf("write blocking file: %v", err)
			}
			status, summary, details, err := tc.run(statRoot)
			if err != nil {
				t.Fatalf("stat error path returned err: %v", err)
			}
			if *status != statusDegraded || !strings.Contains(*summary, "metrics dir error") || details[detailsErrorKey] == "" {
				t.Fatalf("unexpected stat error result: status=%q summary=%q details=%+v", *status, *summary, details)
			}

			// Directory at chunk path causes EISDIR inside reader.Range.
			readRoot := t.TempDir()
			metricsDir := filepath.Join(readRoot, paths.ProjectDataDir, paths.MetricsDir, tc.subdir)
			series := fmt.Sprintf(tc.seriesFmt, objects.KindAuditEvent)
			chunkHour := time.Now().UTC().Add(-2 * time.Hour).Truncate(objectVolumeChunkWindow)
			chunkPath := filepath.Join(metricsDir, fmt.Sprintf("%s_%s.chunk", metrics.SanitizeSeriesName(series), chunkHour.Format("20060102T1504")))
			if err := fileutil.MkdirAll(chunkPath, paths.DirPerm755); err != nil {
				t.Fatalf("mkdir chunk dir: %v", err)
			}
			status, summary, details, err = tc.run(readRoot)
			if err != nil {
				t.Fatalf("read error path returned err: %v", err)
			}
			if *status != statusDegraded || !strings.Contains(*summary, "failed to read") || details[detailsErrorKey] == "" {
				t.Fatalf("unexpected read error result: status=%q summary=%q details=%+v", *status, *summary, details)
			}
		})
	}
}

func TestCoverageElevation_VolumeMonitorsRateAndSampleBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ov := &objectVolumeMonitor{}
	now := time.Now().UTC()
	series := fmt.Sprintf(objectVolumeSeriesFmt, objects.KindAuditEvent)

	// 1. Single sample -> ok, rate 0.
	singleRoot := t.TempDir()
	singleDir := filepath.Join(singleRoot, paths.ProjectDataDir, paths.MetricsDir, paths.MetricsObjectVolumeSubdir)
	writeSeriesPoints(t, singleDir, series, []metrics.TimeSeriesPoint{
		{Ts: now.Add(-10 * time.Minute), Value: 42},
	})
	res, err := ov.Run(ctx, singleRoot)
	if err != nil || res.Status != statusOK {
		t.Fatalf("single sample: res=%+v err=%v", res, err)
	}

	// 2. Identical timestamps -> dt == 0, rate 0, ok.
	zeroDtRoot := t.TempDir()
	zeroDtDir := filepath.Join(zeroDtRoot, paths.ProjectDataDir, paths.MetricsDir, paths.MetricsObjectVolumeSubdir)
	tsSame := now.Add(-15 * time.Minute).Truncate(time.Second)
	writeSeriesPoints(t, zeroDtDir, series, []metrics.TimeSeriesPoint{
		{Ts: tsSame, Value: 10},
		{Ts: tsSame, Value: 150},
	})
	res, err = ov.Run(ctx, zeroDtRoot)
	if err != nil || res.Status != statusOK {
		t.Fatalf("zero dt sample: res=%+v err=%v", res, err)
	}

	// 3. Low count but degraded rate (> 4000/h, <= 8000/h).
	degRoot := t.TempDir()
	degDir := filepath.Join(degRoot, paths.ProjectDataDir, paths.MetricsDir, paths.MetricsObjectVolumeSubdir)
	writeSeriesPoints(t, degDir, series, []metrics.TimeSeriesPoint{
		{Ts: now.Add(-6 * time.Minute), Value: 0},
		{Ts: now.Add(-1 * time.Minute), Value: 500},
	})
	res, err = ov.Run(ctx, degRoot)
	if err != nil || res.Status != statusDegraded {
		t.Fatalf("degraded rate: res=%+v err=%v", res, err)
	}

	// 4. Low count but fail rate (> 8000/h).
	failRoot := t.TempDir()
	failDir := filepath.Join(failRoot, paths.ProjectDataDir, paths.MetricsDir, paths.MetricsObjectVolumeSubdir)
	writeSeriesPoints(t, failDir, series, []metrics.TimeSeriesPoint{
		{Ts: now.Add(-6 * time.Minute), Value: 0},
		{Ts: now.Add(-1 * time.Minute), Value: 900},
	})
	res, err = ov.Run(ctx, failRoot)
	if err != nil || res.Status != statusFail {
		t.Fatalf("fail rate: res=%+v err=%v", res, err)
	}
}

func TestCoverageElevation_WalBacklogMonitorFaultPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	wb := &walBacklogMonitor{}

	// 1. Regular file at .zqk/wal triggers non-IsNotExist Stat error (ENOTDIR).
	statErrRoot := t.TempDir()
	zqkDir := filepath.Join(statErrRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.WalDir), []byte("blocking-file"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocking wal file: %v", err)
	}
	res, err := wb.Run(ctx, statErrRoot)
	if err != nil {
		t.Fatalf("stat error Run returned err: %v", err)
	}
	if res.Status != statusDegraded || res.Summary != "object WAL stat error" {
		t.Fatalf("unexpected WAL stat error result: %+v", res)
	}

	// 2. Existing WAL with corrupt checkpoint JSON triggers appliedErr branch.
	appliedErrRoot := t.TempDir()
	walPath := storage.GetWALPath(appliedErrRoot)
	if err := fileutil.MkdirAll(filepath.Dir(walPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir wal dir: %v", err)
	}
	if err := fileutil.WriteFile(walPath, []byte(`{"o":"c","k":"note","i":"n1","s":1}`+"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write wal: %v", err)
	}
	ckPath := walPath + storage.ObjectWALCheckpointExt
	if err := fileutil.WriteFile(ckPath, []byte("{corrupt-checkpoint"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt checkpoint: %v", err)
	}
	res, err = wb.Run(ctx, appliedErrRoot)
	if err != nil {
		t.Fatalf("applied error Run returned err: %v", err)
	}
	if res.Status != statusDegraded || res.Summary != "failed to read applied WAL seq" {
		t.Fatalf("unexpected applied error result: %+v", res)
	}

	// 3. Directory at object.wal fails both ReadLastSeqFromTail and ReplayWALChunk with EISDIR.
	scanErrRoot := t.TempDir()
	scanWalDir := storage.GetWALPath(scanErrRoot)
	if err := fileutil.MkdirAll(scanWalDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir wal dir-as-file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(scanWalDir, "entry"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write dummy child in wal dir: %v", err)
	}
	res, err = wb.Run(ctx, scanErrRoot)
	if err != nil {
		t.Fatalf("scan error Run returned err: %v", err)
	}
	if res.Status != statusDegraded || res.Summary != "failed to scan WAL for last seq" {
		t.Fatalf("unexpected scan error result: %+v", res)
	}
}
