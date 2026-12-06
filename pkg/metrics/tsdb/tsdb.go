package tsdb

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// DataPoint represents a single metric reading.
type DataPoint struct {
	Timestamp time.Time
	Value     float64
}

// TSDB defines the interface for time series database operations.
// TRACK: follow-up in kernel backlog
type TSDB interface {
	Write(ctx context.Context, metric string, point DataPoint) error
	Read(ctx context.Context, metric string, start, end time.Time) ([]DataPoint, error)
	Close() error
}

// DefaultMaxPointsPerMetric is the maximum number of data points retained per metric in MemoryTSDB.
const DefaultMaxPointsPerMetric = 1000

// MemoryTSDB provides a simple in-memory implementation of TSDB.
type MemoryTSDB struct {
	mu   sync.RWMutex
	data map[string][]DataPoint
}

// NewMemoryTSDB initializes and returns a new MemoryTSDB.
func NewMemoryTSDB() *MemoryTSDB {
	return &MemoryTSDB{
		data: make(map[string][]DataPoint),
	}
}

// Write adds a new data point for a given metric.
func (db *MemoryTSDB) Write(ctx context.Context, metric string, point DataPoint) error {
	if db == nil {
		return errfmt.Errorf("tsdb: memory db is nil")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if math.IsNaN(point.Value) || math.IsInf(point.Value, 0) {
		return errfmt.Errorf("tsdb: point value must be finite")
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data == nil {
		db.data = make(map[string][]DataPoint)
	}
	pts := append(db.data[metric], point)
	if len(pts) > DefaultMaxPointsPerMetric {
		// Compact into the front of the slice so the backing array does not grow unboundedly.
		excess := len(pts) - DefaultMaxPointsPerMetric
		copy(pts, pts[excess:])
		pts = pts[:DefaultMaxPointsPerMetric]
	}
	db.data[metric] = pts
	return nil
}

// Read retrieves data points for a given metric within the time range [start, end].
func (db *MemoryTSDB) Read(ctx context.Context, metric string, start, end time.Time) ([]DataPoint, error) {
	if db == nil {
		return nil, errfmt.Errorf("tsdb: memory db is nil")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	db.mu.RLock()
	defer db.mu.RUnlock()

	points, ok := db.data[metric]
	if !ok {
		return nil, errfmt.Errorf("metric not found")
	}

	var result []DataPoint
	for _, p := range points {
		if (p.Timestamp.Equal(start) || p.Timestamp.After(start)) && (p.Timestamp.Equal(end) || p.Timestamp.Before(end)) {
			result = append(result, p)
		}
	}
	return result, nil
}

// Close closes the database connection (no-op for memory).
func (db *MemoryTSDB) Close() error {
	return nil
}
