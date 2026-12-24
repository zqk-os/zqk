package agentclaim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Cadence check-in timer for a held claim.
//
// A claim records who owns a task but says nothing about whether they are still there.
// Nothing else does either: an agent that drops leaves the task in_progress with the
// claim held, `agent recover` only reaps tasks that reached error, and hourglass deadline
// expiry files a risk_blocker without releasing the claim. Two ATKs sat claimed for six
// days against a one-day estimate with no signal of any kind.
//
// The cadence is deliberately not derived from estimated_effort. That field is present on
// every occupiable task and enforced at transition, but its content is prose — "1d",
// "4 hours", "PT1H", bare "2", and t-shirt "S" all appear in live data — and its accuracy
// is unverified: across 76 ATK pairs the median actual was a quarter of the estimate with
// zero underestimates, which indicts the measurement rather than the estimators. A
// deadline computed from that number inherits its error and its unit ambiguity. Whether
// an update arrived before a wall-clock instant needs nobody's arithmetic to be true, and
// the check-ins accumulate the per-step provenance that would let estimate accuracy be
// judged honestly later.
const (
	// TimerTypeCheckin marks a cadence timer. The scheduler's hourglass watcher treats
	// unrecognized types as stuck sync-loop processes and SIGKILLs the recorded pid, so
	// this value must stay in sync with the switch in pkg/scheduler/hourglass.go.
	TimerTypeCheckin = "checkin"

	// DefaultCheckinCadence is how long a claim may stay silent before the timer fires.
	DefaultCheckinCadence = 5 * time.Minute

	checkinFileSuffix = ".checkin.json"
	hourglassDirName  = "hourglass"
)

// CheckinTimer is the on-disk cadence record for one claimed task.
type CheckinTimer struct {
	TaskID         string `json:"task_id"`
	Kind           string `json:"kind,omitempty"`
	Type           string `json:"type"`
	ExpiresAt      string `json:"expires_at"`
	ClaimedBy      string `json:"claimed_by,omitempty"`
	CadenceSeconds int    `json:"cadence_seconds"`
	Misses         int    `json:"misses"`
	ArmedAt        string `json:"armed_at,omitempty"`
	LastCheckinAt  string `json:"last_checkin_at,omitempty"`
	EvictedAt      string `json:"evicted_at,omitempty"`
	EvictionReason string `json:"eviction_reason,omitempty"`
	DegradedMode   bool   `json:"degraded_mode,omitempty"`
}

var walCache sync.Map

// walCacheKey scopes in-memory / fallback WAL entries by project root so parallel
// tests (and multi-root processes) with the same taskID cannot resurrect each
// other's timers after ClearCheckin.
func walCacheKey(projectRoot, taskID string) string {
	return projectRoot + "|" + taskID
}

func fallbackWALPath(projectRoot, taskID string) string {
	// Hash the root so path length stays bounded and taskIDs stay readable.
	sum := sha256.Sum256([]byte(projectRoot))
	return filepath.Join(os.TempDir(), "zqk-agentclaim-wal", hex.EncodeToString(sum[:8]), taskID+".json")
}

// Cadence returns the configured interval, falling back to the default when the record
// carries no usable value so a malformed file cannot produce a zero-length timer that
// fires on every scheduler tick.
func (t *CheckinTimer) Cadence() time.Duration {
	if t == nil || t.CadenceSeconds <= 0 {
		return DefaultCheckinCadence
	}
	return time.Duration(t.CadenceSeconds) * time.Second
}

// CheckinTimerPath returns the timer file for taskID.
//
// The suffix keeps it distinct from the deadline file the CAP orchestrator writes as
// <taskID>.json; sharing that name would make arming a cadence timer silently cancel a
// dispatch deadline.
func CheckinTimerPath(projectRoot, taskID string) string {
	schedulerRoot := paths.ResolvePathFromCacheOrConstant(projectRoot, paths.SchedulerDir,
		filepath.Join(paths.ProjectDataDir, paths.SchedulerDir))
	return filepath.Join(schedulerRoot, hourglassDirName, taskID+checkinFileSuffix)
}

// ArmCheckin opens a cadence window for a freshly claimed task.
func ArmCheckin(projectRoot, taskID, holder, kind string, cadence time.Duration) error {
	if projectRoot == "" || taskID == "" {
		return errfmt.Errorf("project root and task id are required to arm a check-in timer")
	}
	if cadence <= 0 {
		cadence = DefaultCheckinCadence
	}
	now := time.Now().UTC()
	timer := &CheckinTimer{
		TaskID:         taskID,
		Kind:           kind,
		Type:           TimerTypeCheckin,
		ExpiresAt:      now.Add(cadence).Format(time.RFC3339),
		ClaimedBy:      holder,
		CadenceSeconds: int(cadence.Seconds()),
		ArmedAt:        now.Format(time.RFC3339),
	}
	walCache.Store(walCacheKey(projectRoot, taskID), timer)
	persistFallbackWAL(projectRoot, taskID, timer)
	if err := UpsertSeatClaim(projectRoot, holder, taskID); err != nil {
		logging.LogSwallowedError(err)
	}
	return writeCheckin(projectRoot, timer)
}

func persistFallbackWAL(projectRoot, taskID string, timer *CheckinTimer) {
	data, err := json.Marshal(timer)
	if err != nil {
		logging.LogSwallowedError(err)
		return
	}
	walPath := fallbackWALPath(projectRoot, taskID)
	if err := fileutil.MkdirAll(filepath.Dir(walPath), paths.DirPerm755); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if err := fileutil.WriteFile(walPath, data, paths.FilePerm644); err != nil {
		logging.LogSwallowedError(err)
	}
}

func loadFallbackWALTimer(projectRoot, taskID string) *CheckinTimer {
	if cachedRaw, ok := walCache.Load(walCacheKey(projectRoot, taskID)); ok {
		if cached, ok := cachedRaw.(*CheckinTimer); ok {
			return cached
		}
	}
	walData, walErr := fileutil.ReadFile(fallbackWALPath(projectRoot, taskID))
	if walErr != nil {
		return nil
	}
	var wTimer CheckinTimer
	if json.Unmarshal(walData, &wTimer) != nil {
		return nil
	}
	return &wTimer
}

func resolveTimerForRenew(projectRoot, taskID string) (*CheckinTimer, error) {
	timer, err := LoadCheckin(projectRoot, taskID)
	if err == nil {
		if timer != nil {
			timer.DegradedMode = false
		}
		return timer, nil
	}
	// Explicit graceful degradation path: if kernel storage is unresponsive,
	// read from local WAL/cache and flag degraded mode.
	cachedTimer := loadFallbackWALTimer(projectRoot, taskID)
	if cachedTimer == nil {
		return nil, err
	}
	cachedTimer.DegradedMode = true
	return cachedTimer, nil
}

// RenewCheckin records a progress signal and reopens the window.
//
// Absent timer is not an error: renewal is called from progress paths that also run for
// tasks nobody armed (a claim taken before this existed, or work driven without a claim),
// and failing there would turn a missing timer into a failed lifecycle transition.
func RenewCheckin(projectRoot, taskID string) error {
	return updateCheckinTimer(
		func() (*CheckinTimer, error) { return resolveTimerForRenew(projectRoot, taskID) },
		func(timer *CheckinTimer, now time.Time) {
			if timer.DegradedMode {
				backoff := timer.Cadence() * 2
				if backoff > time.Hour {
					backoff = time.Hour
				}
				timer.ExpiresAt = now.Add(backoff).Format(time.RFC3339)
			} else {
				timer.ExpiresAt = now.Add(timer.Cadence()).Format(time.RFC3339)
			}
			timer.LastCheckinAt = now.Format(time.RFC3339)
			timer.Misses = 0
			// Save to WAL cache (memory and disk)
			walCache.Store(walCacheKey(projectRoot, taskID), timer)
			persistFallbackWAL(projectRoot, taskID, timer)
		},
		func(timer *CheckinTimer) error { return writeCheckin(projectRoot, timer) },
	)
}

func rearmTimerExpiry(timer *CheckinTimer, maxBackoff time.Duration) {
	backoff := timer.Cadence() * time.Duration(timer.Misses+1)
	if maxBackoff > 0 && backoff > maxBackoff {
		backoff = maxBackoff
	}
	timer.ExpiresAt = time.Now().UTC().Add(backoff).Format(time.RFC3339)
}

func removeTimerFile(path string) error {
	err := fileutil.Remove(path)
	if err != nil && !fileutil.IsNotExist(err) {
		return err
	}
	return nil
}

func writeTimerJSON(path string, timer *CheckinTimer) error {
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return err
	}
	data, err := json.Marshal(timer)
	if err != nil {
		return err
	}
	return fileutil.WriteFile(path, data, paths.FilePerm644)
}

// Rearm reopens the window after a miss, backing off so one silent task does not wake the
// orchestrator on every scheduler tick while it is being triaged.
func Rearm(projectRoot string, timer *CheckinTimer, maxBackoff time.Duration) error {
	if timer == nil {
		return errfmt.Errorf("nil check-in timer")
	}
	// The thundering herd on disk writes is mitigated by the CheckinWriteQueue reducer pattern.
	rearmTimerExpiry(timer, maxBackoff)
	return writeCheckin(projectRoot, timer)
}

// updateCheckinTimer loads a timer, applies mutate if present, and persists it via write.
// A nil loaded timer is a no-op returning nil.
func updateCheckinTimer(
	load func() (*CheckinTimer, error),
	mutate func(timer *CheckinTimer, now time.Time),
	write func(*CheckinTimer) error,
) error {
	timer, err := load()
	if err != nil {
		return err
	}
	if timer == nil {
		return nil
	}
	mutate(timer, time.Now().UTC())
	return write(timer)
}

// ForceEvict explicitly terminates a check-in timer before its natural timeout,
// recording the reason (e.g. process death, admin override).
func ForceEvict(projectRoot, taskID, reason string) error {
	return updateCheckinTimer(
		func() (*CheckinTimer, error) { return LoadCheckin(projectRoot, taskID) },
		func(timer *CheckinTimer, now time.Time) {
			timer.ExpiresAt = now.Format(time.RFC3339) // Force immediate expiration
			timer.EvictedAt = now.Format(time.RFC3339)
			timer.EvictionReason = reason
		},
		func(timer *CheckinTimer) error { return writeCheckin(projectRoot, timer) },
	)
}

// ClearCheckin removes the timer; used on release and on reaching a terminal status.
func ClearCheckin(projectRoot, taskID string) error {
	if projectRoot == "" || taskID == "" {
		return nil
	}
	path := CheckinTimerPath(projectRoot, taskID)
	claimant := ""
	if timer, err := LoadCheckin(projectRoot, taskID); err == nil && timer != nil {
		claimant = timer.ClaimedBy
	}
	if err := RemoveSeatClaim(projectRoot, claimant, taskID); err != nil {
		logging.LogSwallowedError(err)
	}
	if q := globalQueue; q != nil {
		q.Tombstone(path)
	}

	walCache.Delete(walCacheKey(projectRoot, taskID))
	if err := removeTimerFile(fallbackWALPath(projectRoot, taskID)); err != nil {
		logging.LogSwallowedError(err)
	}

	return removeTimerFile(path)
}

// LoadCheckin reads the timer for taskID, returning (nil, nil) when none is armed.
func LoadCheckin(projectRoot, taskID string) (*CheckinTimer, error) {
	if projectRoot == "" || taskID == "" {
		return nil, nil
	}
	path := CheckinTimerPath(projectRoot, taskID)
	// Check queue first for latest pending write
	if q := globalQueue; q != nil {
		if timer, ok := q.Get(path); ok {
			return timer, nil
		}
	}
	timer, err := LoadCheckinFile(path)
	if err == nil && timer != nil {
		// Queue flush can rewrite the file after ClearCheckin tombstones the path;
		// honor the tombstone so a cleared timer never resurrects mid-race.
		if q := globalQueue; q != nil && q.IsTombstoned(path) {
			return nil, nil
		}
		return timer, nil
	}
	if err != nil {
		return nil, err
	}
	if v, ok := walCache.Load(walCacheKey(projectRoot, taskID)); ok {
		if t, ok := v.(*CheckinTimer); ok {
			cp := *t
			return &cp, nil
		}
	}
	return nil, nil
}

// LoadCheckinFile reads a timer from an explicit path, for callers walking the directory.
func LoadCheckinFile(path string) (*CheckinTimer, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var timer CheckinTimer
	if err := json.Unmarshal(data, &timer); err != nil {
		return nil, errfmt.Newf("parse check-in timer %s", path).Wrap(err)
	}
	return &timer, nil
}

// Expired reports whether the window has closed. An unparseable expires_at counts as
// expired: a timer nobody can read is not evidence that the seat is alive.
func (t *CheckinTimer) Expired(now time.Time) bool {
	if t == nil {
		return false
	}
	if t.EvictedAt != "" {
		return true
	}
	expires, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil {
		return true
	}
	return now.After(expires)
}

func writeCheckin(projectRoot string, timer *CheckinTimer) error {
	GetGlobalCheckinWriteQueue().Enqueue(projectRoot, timer)
	return nil
}
