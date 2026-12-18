package tsdb

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TRACK: FileTSDB wires chunked timeseries prototype for embedded telemetry.

const (
	fileTSDBChunkDuration = time.Hour
	fileTSDBValueScale    = 1000.0 // persist float64 as milli-units int64
)

// FileTSDB stores metrics under root using pkg/metrics chunked timeseries encoding.
type FileTSDB struct {
	root   string
	mu     sync.Mutex
	closed bool
	// writers keyed by metric name; closed on Close.
	writers map[string]*metrics.TimeSeriesWriter
}

func validateMetricName(metric string) error {
	if err := strutil.ErrorOnBlank(metric, "tsdb: metric name required"); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(metric)
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, "/\\\x00") || strings.Contains(trimmed, "..") {
		return errfmt.Errorf("tsdb: invalid metric name %q", metric)
	}
	return nil
}

// OpenFileTSDB creates a disk-backed TSDB under root (created if missing).
func OpenFileTSDB(root string) (*FileTSDB, error) {
	if err := strutil.ErrorOnBlank(root, "tsdb: file root required"); err != nil {
		return nil, err
	}
	if err := fileutil.EnsureDir(root); err != nil {
		return nil, errfmt.Newf("tsdb: ensure root").Wrap(err)
	}
	return &FileTSDB{
		root:    root,
		writers: make(map[string]*metrics.TimeSeriesWriter),
	}, nil
}

// Write appends a point for metric (float values stored as milli-units).
func (db *FileTSDB) Write(ctx context.Context, metric string, point DataPoint) error {
	if db == nil {
		return errfmt.Errorf("tsdb: file db is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateMetricName(metric); err != nil {
		return err
	}
	if math.IsNaN(point.Value) || math.IsInf(point.Value, 0) {
		return errfmt.Errorf("tsdb: point value must be finite")
	}
	if point.Timestamp.IsZero() {
		point.Timestamp = time.Now().UTC()
	}
	scaled := int64(math.Round(point.Value * fileTSDBValueScale))

	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return errfmt.Errorf("tsdb: database is closed")
	}
	w, err := db.writerForLocked(metric)
	if err != nil {
		return err
	}
	return w.Append(metrics.TimeSeriesPoint{Ts: point.Timestamp.UTC(), Value: scaled})
}

// Read returns points in [start, end] for metric (milli-units converted back to float64).
// Non-destructive: flushes without resetting writer delta state (BLI-1797491816588857000-588731c7 / F-OBS-010).
func (db *FileTSDB) Read(ctx context.Context, metric string, start, end time.Time) ([]DataPoint, error) {
	if db == nil {
		return nil, errfmt.Errorf("tsdb: file db is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateMetricName(metric); err != nil {
		return nil, err
	}
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, errfmt.Errorf("metric not found")
	}

	db.mu.Lock()
	defer db.mu.Unlock()
	// Flush active writer non-destructively so reads see latest appends
	// without closing or resetting the writer's delta-encoding state.
	if w, ok := db.writers[metric]; ok {
		if err := w.Flush(); err != nil {
			return nil, err
		}
	}

	cfg := metrics.TimeSeriesConfig{
		ChunkDuration: fileTSDBChunkDuration,
		Dir:           db.root,
		Series:        metric,
	}
	var out []DataPoint
	err := metrics.QueryRangePoints(ctx, cfg, normalizeReadBound(start), normalizeReadBound(end), func(p metrics.TimeSeriesPoint) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		out = append(out, DataPoint{
			Timestamp: p.Ts,
			Value:     float64(p.Value) / fileTSDBValueScale,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errfmt.Errorf("metric not found")
	}
	return out, nil
}

func normalizeReadBound(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

// Close flushes and closes all open series writers.
func (db *FileTSDB) Close() error {
	if db == nil {
		return nil
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	db.closed = true
	var first error
	for name, w := range db.writers {
		if err := w.Close(); err != nil && first == nil {
			first = err
		}
		delete(db.writers, name)
	}
	return first
}

func (db *FileTSDB) writerForLocked(metric string) (*metrics.TimeSeriesWriter, error) {
	if db.writers == nil {
		db.writers = make(map[string]*metrics.TimeSeriesWriter)
	}
	if w, ok := db.writers[metric]; ok {
		return w, nil
	}
	cfg := metrics.TimeSeriesConfig{
		ChunkDuration: fileTSDBChunkDuration,
		Dir:           db.root,
		Series:        metric,
	}
	w, err := metrics.NewTimeSeriesWriter(cfg)
	if err != nil {
		return nil, err
	}
	db.writers[metric] = w
	return w, nil
}
