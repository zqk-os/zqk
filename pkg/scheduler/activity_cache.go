package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ActivityCacheEntry represents a single job's activity statistics
type ActivityCacheEntry struct {
	JobID                  string    `json:"job_id"`
	LastStarted            time.Time `json:"last_started,omitempty"`
	LastCompleted          time.Time `json:"last_completed,omitempty"`
	LastFailed             time.Time `json:"last_failed,omitempty"`
	TotalStarted           int       `json:"total_started"`
	TotalCompleted         int       `json:"total_completed"`
	TotalFailed            int       `json:"total_failed"`
	FailureStreak          int       `json:"failure_streak,omitempty"`
	LastDuration           float64   `json:"last_duration_seconds,omitempty"`
	LastError              string    `json:"last_error,omitempty"`
	LastFailureReasonClass string    `json:"last_failure_reason_class,omitempty"`
	LastEventTime          time.Time `json:"last_event_time"`
	LastEventType          string    `json:"last_event_type"`
	// LastRequested is when the daemon last dequeued a trigger request for the job.
	LastRequested time.Time `json:"last_requested,omitempty"`
	// LastDefinitionRevision is the definition revision (ScheduledJob.DefinitionRevision) of the last started run.
	LastDefinitionRevision string `json:"last_definition_revision,omitempty"`
}

// ActivityEventTriggerRequested marks a dequeued trigger request in the activity cache.
const ActivityEventTriggerRequested = "scheduler_job_trigger_requested"

// LastTerminal returns the time and status ("completed" or "failed") of the job's latest finished run.
func (e *ActivityCacheEntry) LastTerminal() (time.Time, string) {
	if e == nil {
		return time.Time{}, emptyValue
	}
	if e.LastFailed.After(e.LastCompleted) {
		return e.LastFailed, jobExecStateFailed
	}
	if e.LastCompleted.IsZero() {
		return time.Time{}, emptyValue
	}
	return e.LastCompleted, jobExecStateCompleted
}

// ActivityCacheMetadata stores cache metadata
type ActivityCacheMetadata struct {
	Version     string    `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
	ProjectRoot string    `json:"project_root"`
}

// ActivityCache is a thread-safe cache for scheduler job activity
type ActivityCache struct {
	mu       sync.RWMutex
	entries  map[string]*ActivityCacheEntry // jobID -> entry
	metadata *ActivityCacheMetadata
	cacheDir string

	// Single-writer pattern: save requests go through a channel to avoid blocking workers on file I/O
	saveCh       chan saveRequest
	writerOnce   sync.Once
	writerCtx    context.Context
	writerCancel context.CancelFunc
	writerWg     sync.WaitGroup
}

type saveRequest struct {
	projectRoot string
}

const (
	activityCacheVersion = "1.0"
	activityCacheFile    = "scheduler_activity_cache.json"
	// maxSchedulerJobIDLenForCache matches storage limit; legacy long-id jobs are pruned from cache.
	maxSchedulerJobIDLenForCache = 200
	// maxActivityCacheEntries caps in-memory (and persisted) entries so the cache cannot grow unbounded.
	// When at cap, oldest entry by LastEventTime is evicted before adding a new one (SCHEDULER_MEMORY_LEAK_INVESTIGATION).
	maxActivityCacheEntries = 20_000
)

var (
	globalActivityCache ActivityCacheInterface
	activityCacheOnce   sync.Once
)

// activityCacheableJobID reports whether a job ID should be stored in the activity cache.
// Legacy long-id jobs (len > maxSchedulerJobIDLenForCache) are excluded so they are not retained or re-saved.
func activityCacheableJobID(jobID string) bool {
	return len(jobID) <= maxSchedulerJobIDLenForCache
}

// GetGlobalActivityCache returns the global activity cache instance
func GetGlobalActivityCache() ActivityCacheInterface {
	activityCacheOnce.Do(func() {
		globalActivityCache = NewActivityCache()
	})
	return globalActivityCache
}

// GetMetadata returns the cache metadata
func (c *ActivityCache) GetMetadata() *ActivityCacheMetadata {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.metadata == nil {
		return nil
	}
	copied := *c.metadata
	return &copied
}

// Stop stops the activity cache writer goroutine (cleanup on scheduler shutdown).
// Idempotent: safe to call multiple times.
func (c *ActivityCache) Stop() {
	if c.writerCancel != nil {
		c.writerCancel()
	}
	c.writerWg.Wait()
}

// NewActivityCache creates a new activity cache
// NewActivityCache creates a new activity cache
func NewActivityCache() ActivityCacheInterface {
	ctx, cancel := context.WithCancel(context.Background()) // Background: request-or-shutdown derived
	return &ActivityCache{
		entries:      make(map[string]*ActivityCacheEntry),
		metadata:     nil,
		cacheDir:     "",
		saveCh:       make(chan saveRequest, 10), // Small buffer to avoid blocking
		writerCtx:    ctx,
		writerCancel: cancel,
	}
}

// getCacheFilePath returns the path to the cache file
func (c *ActivityCache) getCacheFilePath(projectRoot string) string {
	if c.cacheDir != emptyValue {
		return filepath.Join(c.cacheDir, activityCacheFile)
	}
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	return filepath.Join(cacheDir, activityCacheFile)
}

func (c *ActivityCache) ensureCacheDir(projectRoot string) (string, error) {
	cachePath := c.getCacheFilePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(cachePath)); err != nil {
		return "", errfmt.Newf("failed to create cache directory").Wrap(err)
	}
	return cachePath, nil
}

func (c *ActivityCache) resetMetadataUnderLock(lockName, projectRoot, errMsg string, clearEntries bool) error {
	if err := concurrency.RunInLockWithLogger(
		&c.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			c.metadata = &ActivityCacheMetadata{
				Version:     activityCacheVersion,
				UpdatedAt:   time.Now(),
				ProjectRoot: projectRoot,
			}
			if clearEntries {
				c.entries = make(map[string]*ActivityCacheEntry)
			}
			return nil
		},
	); err != nil {
		return errfmt.Newf("%s", errMsg).Wrap(err)
	}
	return nil
}

// LoadCache loads the cache from disk
func (c *ActivityCache) LoadCache(projectRoot string) error {
	cachePath, err := c.ensureCacheDir(projectRoot)
	if err != nil {
		return err
	}

	// Check if cache file exists
	if _, err := fileutil.Stat(cachePath); fileutil.IsNotExist(err) {
		// Cache doesn't exist yet, start with empty cache
		return c.resetMetadataUnderLock(LockNameActivityCacheInitEmpty, projectRoot, "failed to initialize empty cache", false)
	}

	// Read cache file (NO LOCK HELD)
	data, err := fileutil.ReadFile(cachePath)
	if err != nil {
		return errfmt.Newf("failed to read cache file").Wrap(err)
	}

	var cacheData struct {
		Metadata *ActivityCacheMetadata         `json:"metadata"`
		Entries  map[string]*ActivityCacheEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &cacheData); err != nil {
		// Invalid cache file, start fresh
		return c.resetMetadataUnderLock(LockNameActivityCacheInitInvalid, projectRoot, "failed to initialize cache after unmarshal failure", false)
	}

	// Validate version
	if cacheData.Metadata == nil || cacheData.Metadata.Version != activityCacheVersion {
		// Version mismatch, start fresh
		return c.resetMetadataUnderLock(LockNameActivityCacheInitVersionMismatch, projectRoot, "failed to initialize cache after version mismatch", true)
	}

	// Load entries (re-acquire lock after I/O). Prune legacy long-id job entries so they are not retained or re-saved.
	if err := concurrency.RunInLockWithLogger(
		&c.mu, LockNameActivityCacheLoadEntries, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			c.metadata = cacheData.Metadata
			c.entries = make(map[string]*ActivityCacheEntry)
			if cacheData.Entries != nil {
				for jobID, entry := range cacheData.Entries {
					if activityCacheableJobID(jobID) && entry != nil {
						c.entries[jobID] = entry
					}
				}
			}
			return nil
		},
	); err != nil {
		return errfmt.Newf("failed to load cache entries").Wrap(err)
	}

	return nil
}

// SaveCache saves the cache to disk asynchronously via a single writer goroutine.
// Non-blocking: sends save request to channel; writer does I/O sequentially to avoid thread explosion.
func (c *ActivityCache) SaveCache(projectRoot string) error {
	if err := c.writerCtx.Err(); err != nil {
		logging.LogSwallowedError(err)
		return nil
	}

	// Start writer goroutine on first save (once)
	c.writerOnce.Do(func() {
		b := goroutinelabels.DefaultBudget()
		writerBuilder := goroutinelabels.NewGoroutine("activity_cache_writer", "writing activity cache to disk").
			WithWaitGroup(&c.writerWg)
		if b != nil {
			writerBuilder = writerBuilder.WithBudget(b)
		}
		writerBuilder.StartWithContext(c.writerCtx, func(ctx context.Context) error {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case req := <-c.saveCh:
					if err := c.doSaveCache(req.projectRoot); err != nil {
						SLog(logger).Error("ActivityCache: background save failed", err).Log()
					}
				}
			}
		})
	})

	// Send save request (non-blocking if buffer available)
	select {
	case c.saveCh <- saveRequest{projectRoot: projectRoot}:
		return nil
	default:
		// Buffer full - skip save rather than block worker
		return nil
	}
}

// doSaveCache performs the actual file I/O (called by writer goroutine)
func (c *ActivityCache) doSaveCache(projectRoot string) error {
	cachePath, err := c.ensureCacheDir(projectRoot)
	if err != nil {
		return err
	}

	// Update metadata and prepare cache data
	var cacheData struct {
		Metadata *ActivityCacheMetadata         `json:"metadata"`
		Entries  map[string]*ActivityCacheEntry `json:"entries"`
	}
	if err := concurrency.RunInLockWithLogger(
		&c.mu, LockNameActivityCacheSavePrepare, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			c.metadata = &ActivityCacheMetadata{
				Version:     activityCacheVersion,
				UpdatedAt:   time.Now(),
				ProjectRoot: projectRoot,
			}
			cacheData = struct {
				Metadata *ActivityCacheMetadata         `json:"metadata"`
				Entries  map[string]*ActivityCacheEntry `json:"entries"`
			}{
				Metadata: c.metadata,
				Entries:  make(map[string]*ActivityCacheEntry),
			}
			for jobID, entry := range c.entries {
				if !activityCacheableJobID(jobID) {
					continue
				}
				entryCopy := *entry
				cacheData.Entries[jobID] = &entryCopy
			}
			return nil
		},
	); err != nil {
		return errfmt.Newf("failed to acquire lock for cache save preparation").Wrap(err)
	}

	// Marshal to JSON
	data, err := json.MarshalIndent(cacheData, "", "  ")
	if err != nil {
		return errfmt.Newf("failed to marshal cache").Wrap(err)
	}

	// Add trailing newline
	data = append(data, '\n')

	// Write to file atomically (write to temp file, then rename)
	tempPath := cachePath + ".tmp"
	if err := fileutil.WriteFile(tempPath, data, paths.FilePerm644); err != nil { //nolint:gosec // Cache files - 0600 is acceptable
		return errfmt.Newf("failed to write cache file").Wrap(err)
	}
	if err := fileutil.Rename(tempPath, cachePath); err != nil {
		return errfmt.Newf("failed to rename cache file").Wrap(err)
	}

	return nil
}

// UpdateEvent updates the cache with a new job execution event
func (c *ActivityCache) UpdateEvent(jobID, eventType string, duration time.Duration, err error) {
	if jobID == emptyValue || eventType == emptyValue {
		return
	}
	if !activityCacheableJobID(jobID) {
		return
	}

	now := time.Now()
	durationSeconds := duration.Seconds()
	errorMsg := ""
	if err != nil {
		errorMsg = err.Error()
	}

	if err := concurrency.RunInLockWithLogger(
		&c.mu, LockNameActivityCacheUpdateEvent, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			entry, exists := c.entries[jobID]
			if !exists {
				// Evict oldest by LastEventTime when at cap so cache stays bounded (no unbounded growth).
				if len(c.entries) >= maxActivityCacheEntries {
					var oldestID string
					var oldestTime time.Time
					first := true
					for id, e := range c.entries {
						t := e.LastEventTime
						if t.IsZero() {
							t = e.LastStarted
						}
						if first || t.Before(oldestTime) {
							oldestID = id
							oldestTime = t
							first = false
						}
					}
					if oldestID != emptyValue {
						delete(c.entries, oldestID)
					}
				}
				entry = &ActivityCacheEntry{
					JobID: jobID,
				}
				c.entries[jobID] = entry
			}

			// Update based on event type
			switch eventType {
			case "scheduler_job_started":
				entry.LastStarted = now
				entry.TotalStarted++
				entry.LastEventTime = now
				entry.LastEventType = eventType
			case "scheduler_job_completed":
				entry.LastCompleted = now
				entry.TotalCompleted++
				entry.FailureStreak = 0
				entry.LastDuration = durationSeconds
				entry.LastEventTime = now
				entry.LastEventType = eventType
				entry.LastError = "" // Clear error on success
				entry.LastFailureReasonClass = FailureReasonNone
			case "scheduler_job_failed":
				entry.LastFailed = now
				entry.TotalFailed++
				entry.FailureStreak++
				entry.LastDuration = durationSeconds
				entry.LastError = errorMsg
				reasonClass := ClassifyFailureReason(errorMsg)
				if reasonClass == FailureReasonNone {
					reasonClass = FailureReasonCommandError
				}
				entry.LastFailureReasonClass = reasonClass
				entry.LastEventTime = now
				entry.LastEventType = eventType
			case ActivityEventTriggerRequested:
				entry.LastRequested = now
			}
			return nil
		},
	); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		SLog(logger).Error("ActivityCache: UpdateEvent lock failed", err).Log()
	}
}

// RecordDefinitionRevision stores the definition revision of the job's latest started run.
func (c *ActivityCache) RecordDefinitionRevision(jobID, revision string) {
	if jobID == emptyValue || revision == emptyValue {
		return
	}
	logging.LogSwallowedError(concurrency.RunInLockWithLogger(
		&c.mu, LockNameActivityCacheUpdateEvent, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if entry, ok := c.entries[jobID]; ok && entry != nil {
				entry.LastDefinitionRevision = revision
			}
			return nil
		},
	))
}

type activityDefinitionRevisionRecorder interface {
	RecordDefinitionRevision(jobID, revision string)
}

func recordActivityDefinitionRevision(ctx context.Context, cache ActivityCacheInterface, jobID, eventType string) {
	if eventType != auditEventSchedulerStarted {
		return
	}
	stamp, ok := jobDefinitionFromContext(ctx)
	if !ok {
		return
	}
	if recorder, isRecorder := cache.(activityDefinitionRevisionRecorder); isRecorder {
		recorder.RecordDefinitionRevision(jobID, stamp.Revision)
	}
}

// RecordTriggerRequestedActivity stamps LastRequested for dequeued job triggers so a
// cross-process `scheduler wait` can tell an earlier finished run from the one it waits on.
func RecordTriggerRequestedActivity(projectRoot string, requests []JobTriggerRequest) {
	if projectRoot == emptyValue || len(requests) == 0 {
		return
	}
	cache := GetGlobalActivityCache()
	if cache.GetMetadata() == nil {
		logging.LogSwallowedError(cache.LoadCache(projectRoot))
	}
	recorded := false
	for _, r := range requests {
		if r.IsLifecycleTrigger || r.JobID == emptyValue {
			continue
		}
		if _, known := cache.GetEntry(r.JobID); !known {
			// No earlier run to confuse with the requested one; avoid a zero-run history row.
			continue
		}
		cache.UpdateEvent(r.JobID, ActivityEventTriggerRequested, 0, nil)
		recorded = true
	}
	if recorded {
		logging.LogSwallowedError(cache.SaveCache(projectRoot))
	}
}

// ReadActivityCacheEntry reads one job's entry straight from the on-disk activity cache,
// bypassing the in-process singleton so another process (the daemon) is observed.
func ReadActivityCacheEntry(projectRoot, jobID string) (*ActivityCacheEntry, bool, error) {
	if projectRoot == emptyValue || jobID == emptyValue {
		return nil, false, nil
	}
	cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, activityCacheFile)
	data, err := fileutil.ReadFile(cachePath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, errfmt.Newf("failed to read activity cache").Wrap(err)
	}
	var cacheData struct {
		Entries map[string]*ActivityCacheEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &cacheData); err != nil {
		return nil, false, errfmt.Newf("failed to parse activity cache").Wrap(err)
	}
	entry, ok := cacheData.Entries[jobID]
	return entry, ok && entry != nil, nil
}

// GetEntry retrieves a cache entry for a job
func (c *ActivityCache) GetEntry(jobID string) (*ActivityCacheEntry, bool) {
	var entryCopy *ActivityCacheEntry
	var exists bool
	if err := concurrency.RunInRLockWithLogger(
		&c.mu, LockNameActivityCacheGetEntry, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			entry, found := c.entries[jobID]
			if !found {
				return nil
			}
			// Return a copy to avoid race conditions
			copy := *entry
			entryCopy = &copy
			exists = true
			return nil
		},
	); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		SLog(logger).Error("ActivityCache: GetEntry lock failed", err).Log()
	}
	return entryCopy, exists
}

// GetAllEntries retrieves all cache entries
func (c *ActivityCache) GetAllEntries() map[string]*ActivityCacheEntry {
	var result map[string]*ActivityCacheEntry
	if err := concurrency.RunInRLockWithLogger(
		&c.mu, LockNameActivityCacheGetAllEntries, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			// Return a copy to avoid race conditions
			result = make(map[string]*ActivityCacheEntry, len(c.entries))
			for jobID, entry := range c.entries {
				entryCopy := *entry
				result[jobID] = &entryCopy
			}
			return nil
		},
	); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		SLog(logger).Error("ActivityCache: GetAllEntries lock failed", err).Log()
	}
	return result
}

// GetEntriesForJobs retrieves entries for specific job IDs
func (c *ActivityCache) GetEntriesForJobs(jobIDs []string) map[string]*ActivityCacheEntry {
	var result map[string]*ActivityCacheEntry
	if err := concurrency.RunInRLockWithLogger(
		&c.mu, LockNameActivityCacheGetEntriesForJobs, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			result = make(map[string]*ActivityCacheEntry)
			for _, jobID := range jobIDs {
				if entry, exists := c.entries[jobID]; exists {
					entryCopy := *entry
					result[jobID] = &entryCopy
				}
			}
			return nil
		},
	); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		SLog(logger).Error("ActivityCache: GetEntriesForJobs lock failed", err).Log()
	}
	return result
}
