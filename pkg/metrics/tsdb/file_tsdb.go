package tsdb

import (
	"context"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

// TRACK: FileTSDB wires chunked timeseries prototype for embedded telemetry.

const (
	fileTSDBChunkDuration = time.Hour
	fileTSDBValueScale    = 1000.0 // persist float64 as milli-units int64
	fileTSDBRootLockName  = ".tsdb.root.lock"
	windowsGOOS           = "windows"

	errFileTSDBRootFlockFmt   = "tsdb: flock root lock %q"
	errFileTSDBRootUnflockFmt = "tsdb: unlock root lock %q"
	errFileTSDBRootLockOpen   = "tsdb: open root lock %q"
	errFileTSDBRootLockClose  = "tsdb: close root lock %q"
)

// FileTSDB stores metrics under root using pkg/metrics chunked timeseries encoding.
// Multiple OpenFileTSDB handles for the same root share one process-wide writer
// registry and root lock so cumulative delta baselines stay coherent (F-OBS-010).
type FileTSDB struct {
	root  string
	state *fileTSDBRootState
}

type fileTSDBRootState struct {
	mu      sync.Mutex
	refs    int
	closed  bool
	writers map[string]*metrics.TimeSeriesWriter
}

var fileTSDBRoots sync.Map // abs root path -> *fileTSDBRootState

func fileTSDBRootKey(root string) string {
	clean := filepath.Clean(strings.TrimSpace(root))
	abs, err := filepath.Abs(clean)
	if err != nil {
		return clean
	}
	return abs
}

func acquireFileTSDBRootState(root string) *fileTSDBRootState {
	key := fileTSDBRootKey(root)
	if existing, ok := fileTSDBRoots.Load(key); ok {
		st := existing.(*fileTSDBRootState)
		st.mu.Lock()
		if !st.closed {
			st.refs++
			st.mu.Unlock()
			return st
		}
		st.mu.Unlock()
	}
	st := &fileTSDBRootState{
		refs:    1,
		writers: make(map[string]*metrics.TimeSeriesWriter),
	}
	actual, loaded := fileTSDBRoots.LoadOrStore(key, st)
	if !loaded {
		return st
	}
	shared := actual.(*fileTSDBRootState)
	shared.mu.Lock()
	if shared.closed {
		shared.closed = false
		shared.writers = make(map[string]*metrics.TimeSeriesWriter)
		shared.refs = 1
		shared.mu.Unlock()
		return shared
	}
	shared.refs++
	shared.mu.Unlock()
	return shared
}

func withFileTSDBRootFlock(root string, fn func() error) (retErr error) {
	if err := fileutil.EnsureDir(root); err != nil {
		return errfmt.Newf("tsdb: ensure root").Wrap(err)
	}
	lockPath := filepath.Join(root, fileTSDBRootLockName)
	lockFile, err := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf(errFileTSDBRootLockOpen, lockPath).Wrap(err)
	}
	defer func() {
		if closeErr := lockFile.Close(); closeErr != nil && retErr == nil {
			retErr = errfmt.Newf(errFileTSDBRootLockClose, lockPath).Wrap(closeErr)
		}
	}()

	if runtime.GOOS != windowsGOOS {
		if flockErr := syscallutil.FileFlock(lockFile, syscallutil.LockEx); flockErr != nil {
			return errfmt.Newf(errFileTSDBRootFlockFmt, lockPath).Wrap(flockErr)
		}
		defer func() {
			if unlockErr := syscallutil.FileFlock(lockFile, syscallutil.LockUn); unlockErr != nil && retErr == nil {
				retErr = errfmt.Newf(errFileTSDBRootUnflockFmt, lockPath).Wrap(unlockErr)
			}
		}()
	}
	return fn()
}

func (db *FileTSDB) withRootLocked(fn func() error) error {
	if db == nil || db.state == nil {
		return errfmt.Errorf("tsdb: file db is nil")
	}
	db.state.mu.Lock()
	defer db.state.mu.Unlock()
	return withFileTSDBRootFlock(db.root, fn)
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
		root:  root,
		state: acquireFileTSDBRootState(root),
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

	return db.withRootLocked(func() error {
		if db.state.closed {
			return errfmt.Errorf("tsdb: database is closed")
		}
		w, err := db.writerForLocked(metric)
		if err != nil {
			return err
		}
		return w.Append(metrics.TimeSeriesPoint{Ts: point.Timestamp.UTC(), Value: scaled})
	})
}

// Read returns points in [start, end] for metric (milli-units converted back to float64).
// Non-destructive: flushes without resetting writer delta state (F-OBS-010).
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

	var out []DataPoint
	err := db.withRootLocked(func() error {
		// Flush active writer non-destructively so reads see latest appends
		// without closing or resetting the writer's delta-encoding state.
		if w, ok := db.state.writers[metric]; ok {
			if flushErr := w.Flush(); flushErr != nil {
				return flushErr
			}
		}

		cfg := metrics.TimeSeriesConfig{
			ChunkDuration: fileTSDBChunkDuration,
			Dir:           db.root,
			Series:        metric,
		}
		out = nil
		qErr := metrics.QueryRangePoints(ctx, cfg, normalizeReadBound(start), normalizeReadBound(end), func(p metrics.TimeSeriesPoint) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			out = append(out, DataPoint{
				Timestamp: p.Ts,
				Value:     float64(p.Value) / fileTSDBValueScale,
			})
			return nil
		})
		if qErr != nil {
			return qErr
		}
		if len(out) == 0 {
			return errfmt.Errorf("metric not found")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeReadBound(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

// Close flushes and closes shared series writers when this is the last handle for root.
func (db *FileTSDB) Close() error {
	if db == nil || db.state == nil {
		return nil
	}
	var first error
	if lockErr := db.withRootLocked(func() error {
		if db.state.refs > 0 {
			db.state.refs--
		}
		if db.state.refs > 0 {
			return nil
		}
		db.state.closed = true
		for name, w := range db.state.writers {
			if err := w.Close(); err != nil && first == nil {
				first = err
			}
			delete(db.state.writers, name)
		}
		fileTSDBRoots.Delete(fileTSDBRootKey(db.root))
		return nil
	}); lockErr != nil && first == nil {
		first = lockErr
	}
	return first
}

func (db *FileTSDB) writerForLocked(metric string) (*metrics.TimeSeriesWriter, error) {
	if db.state.writers == nil {
		db.state.writers = make(map[string]*metrics.TimeSeriesWriter)
	}
	if w, ok := db.state.writers[metric]; ok {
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
	db.state.writers[metric] = w
	return w, nil
}
