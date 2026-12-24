package git

import (
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
)

// OperationMetrics tracks metrics for Git operations
type OperationMetrics struct {
	// Analysis metrics
	CommitsAnalyzed   int64
	CommitsLinked     int64
	CommitsFailed     int64
	TotalAnalysisTime time.Duration
	TotalLinkingTime  time.Duration

	// Per-operation metrics
	AvgAnalysisTime time.Duration
	AvgLinkingTime  time.Duration

	// Error tracking
	RetryCount   int64
	TimeoutCount int64

	mu sync.RWMutex
}

var globalMetrics = &OperationMetrics{}

func withGlobalMetricsRLock(opName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		&globalMetrics.mu, opName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func withGlobalMetricsLock(opName string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		&globalMetrics.mu, opName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

// GetMetrics returns the global operation metrics
func GetMetrics() *OperationMetrics {
	var metrics *OperationMetrics
	withGlobalMetricsRLock(LockNameGitMetricsGet, func() {
		// Return a copy to avoid race conditions
		metrics = &OperationMetrics{
			CommitsAnalyzed:   globalMetrics.CommitsAnalyzed,
			CommitsLinked:     globalMetrics.CommitsLinked,
			CommitsFailed:     globalMetrics.CommitsFailed,
			TotalAnalysisTime: globalMetrics.TotalAnalysisTime,
			TotalLinkingTime:  globalMetrics.TotalLinkingTime,
			AvgAnalysisTime:   globalMetrics.AvgAnalysisTime,
			AvgLinkingTime:    globalMetrics.AvgLinkingTime,
			RetryCount:        globalMetrics.RetryCount,
			TimeoutCount:      globalMetrics.TimeoutCount,
		}
	})
	return metrics
}

// RecordAnalysis records metrics for a commit analysis operation
func RecordAnalysis(duration time.Duration, success bool) {
	withGlobalMetricsLock(LockNameGitMetricsRecordAnalysis, func() {
		globalMetrics.CommitsAnalyzed++
		globalMetrics.TotalAnalysisTime += duration

		// Update average (exponential moving average)
		if globalMetrics.CommitsAnalyzed == 1 {
			globalMetrics.AvgAnalysisTime = duration
		} else {
			//nolint:gocritic // Documenting EMA formula for clarity
			globalMetrics.AvgAnalysisTime = time.Duration(
				float64(globalMetrics.AvgAnalysisTime)*0.9 + float64(duration)*0.1)
		}

		if !success {
			globalMetrics.CommitsFailed++
		}
	})
}

// RecordLinking records metrics for a commit linking operation
func RecordLinking(duration time.Duration, success bool) {
	withGlobalMetricsLock(LockNameGitMetricsRecordLinking, func() {
		if success {
			globalMetrics.CommitsLinked++
		} else {
			globalMetrics.CommitsFailed++
		}

		globalMetrics.TotalLinkingTime += duration

		// Update average (exponential moving average)
		totalOps := globalMetrics.CommitsLinked + globalMetrics.CommitsFailed
		if totalOps == 1 {
			globalMetrics.AvgLinkingTime = duration
		} else {
			//nolint:gocritic // Documenting EMA formula for clarity
			globalMetrics.AvgLinkingTime = time.Duration(
				float64(globalMetrics.AvgLinkingTime)*0.9 + float64(duration)*0.1)
		}
	})
}

// RecordRetry records a retry operation
func RecordRetry() {
	withGlobalMetricsLock(LockNameGitMetricsRecordRetry, func() {
		globalMetrics.RetryCount++
	})
}

// RecordTimeout records a timeout
func RecordTimeout() {
	withGlobalMetricsLock(LockNameGitMetricsRecordTimeout, func() {
		globalMetrics.TimeoutCount++
	})
}

// ResetMetrics resets all metrics (useful for testing)
func ResetMetrics() {
	withGlobalMetricsLock(LockNameGitMetricsReset, func() {
		globalMetrics.CommitsAnalyzed = 0
		globalMetrics.CommitsLinked = 0
		globalMetrics.CommitsFailed = 0
		globalMetrics.TotalAnalysisTime = 0
		globalMetrics.TotalLinkingTime = 0
		globalMetrics.AvgAnalysisTime = 0
		globalMetrics.AvgLinkingTime = 0
		globalMetrics.RetryCount = 0
		globalMetrics.TimeoutCount = 0
	})
}
