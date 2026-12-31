package agentfeed

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	filelock "github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// First-class waiting state constants.
const (
	WaitConditionMessage = "message"
	WaitConditionJob     = "job"
	WaitConditionDate    = "date"
	WaitConditionPerson  = "person"

	WaitStatusOpen      = "open"
	WaitStatusCleared   = "cleared"
	WaitStatusExpired   = "expired"
	WaitStatusCancelled = "cancelled"

	WaitTargetSeat   = "seat"
	WaitTargetObject = "object"
)

// WaitRecord represents a first-class waiting state on an object or seat with
// an explicit wake condition kind, expiry timestamp, clearer identity, and
// subscribed seats to signal once when the condition clears.
type WaitRecord struct {
	ID             string   `json:"id"`
	TargetKind     string   `json:"target_kind"`
	SeatID         string   `json:"seat_id,omitempty"`
	ObjectID       string   `json:"object_id,omitempty"`
	ConditionKind  string   `json:"condition_kind"`
	ConditionRef   string   `json:"condition_ref,omitempty"`
	ClearedBy      string   `json:"cleared_by"`
	ExpiresAt      string   `json:"expires_at"`
	Status         string   `json:"status"`
	Subscribers    []string `json:"subscribers,omitempty"`
	WakeMessage    string   `json:"wake_message,omitempty"`
	WatcherPID     int      `json:"watcher_pid,omitempty"`
	CreatedAt      string   `json:"created_at"`
	ClearedAt      string   `json:"cleared_at,omitempty"`
	ClearedByActor string   `json:"cleared_by_actor,omitempty"`
	SignalledAt    string   `json:"signalled_at,omitempty"`
}

// WaitInput is the request to register a first-class wait on a seat or object.
type WaitInput struct {
	SeatID        string
	ObjectID      string
	ConditionKind string
	ConditionRef  string
	ClearedBy     string
	ExpiresAt     time.Time
	Subscribers   []string
	WakeMessage   string
	WatcherPID    int
	Now           time.Time
}

// ClearWaitInput is the request to clear an open wait condition.
type ClearWaitInput struct {
	WaitID       string
	Actor        string
	Reason       string
	Now          time.Time
	EventEmitter EventEmitter
	SkipFeed     bool
}

// ClearWaitResult describes the outcome of ClearWait.
type ClearWaitResult struct {
	Wait            WaitRecord `json:"wait"`
	AlreadyClosed   bool       `json:"already_closed,omitempty"`
	Expired         bool       `json:"expired,omitempty"`
	EmittedEventIDs []string   `json:"emitted_event_ids,omitempty"`
}

type waitStoreFile struct {
	Waits []WaitRecord `json:"waits"`
}

var waitStoreMu sync.Mutex

// NormalizeWaitConditionKind validates and normalizes a wait condition kind.
func NormalizeWaitConditionKind(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case WaitConditionMessage:
		return WaitConditionMessage, true
	case WaitConditionJob:
		return WaitConditionJob, true
	case WaitConditionDate:
		return WaitConditionDate, true
	case WaitConditionPerson:
		return WaitConditionPerson, true
	default:
		return "", false
	}
}

var watcherProcessAliveFn = defaultWatcherProcessAlive

func defaultWatcherProcessAlive(pid int) bool {
	if pid <= 0 {
		return true
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// IsLive reports whether the wait is open, has not reached its expiry timestamp,
// and any declared watcher process is still alive.
func (w WaitRecord) IsLive(now time.Time) bool {
	if !strings.EqualFold(strings.TrimSpace(w.Status), WaitStatusOpen) {
		return false
	}
	expStr := strings.TrimSpace(w.ExpiresAt)
	if expStr == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339Nano, expStr)
	if err != nil {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !now.UTC().Before(exp.UTC()) {
		return false
	}
	if w.WatcherPID > 0 && !watcherProcessAliveFn(w.WatcherPID) {
		return false
	}
	return true
}

// ObjectHasLiveWait reports whether a kernel object carries a live wait status
// or wait_state annotation that has not expired at now.
func ObjectHasLiveWait(obj map[string]any, now time.Time) bool {
	if obj == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	if rawWS, ok := obj[objects.FieldKeyWaitState]; ok && rawWS != nil {
		if ws, ok := rawWS.(map[string]any); ok {
			st := strings.TrimSpace(objects.StringField(ws, objects.FieldKeyStatus))
			if st != "" && !strings.EqualFold(st, WaitStatusOpen) {
				return false
			}
			expStr := strings.TrimSpace(objects.StringField(ws, "expires_at"))
			if expStr == "" {
				return false
			}
			exp, err := time.Parse(time.RFC3339Nano, expStr)
			if err != nil {
				return false
			}
			return now.Before(exp.UTC())
		}
	}

	return strings.EqualFold(strings.TrimSpace(objects.StringField(obj, objects.FieldKeyStatus)), objects.ObjectStatusWaiting)
}

func waitStorePath(projectRoot string) string {
	return paths.WaitsPath(projectRoot)
}

func acquireWaitFileLock(projectRoot string) (func(), error) {
	lockPath := waitStorePath(projectRoot) + ".lock"
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		return nil, errfmt.Errorf("create wait lock dir: %w", err)
	}
	handle, err := filelock.NewAutoCleanupStrategy().AcquireLock(lockPath, 30*time.Second)
	if err != nil {
		return nil, errfmt.Errorf("lock waits: %w", err)
	}
	return func() {
		if relErr := handle.Release(); relErr != nil {
			logging.LogSwallowedError(relErr)
		}
	}, nil
}

func withLockedWaitStore(projectRoot string, fn func(*waitStoreFile) error) error {
	if strings.TrimSpace(projectRoot) == "" {
		return errfmt.Errorf("project root is required")
	}
	waitStoreMu.Lock()
	defer waitStoreMu.Unlock()

	unlockFile, err := acquireWaitFileLock(projectRoot)
	if err != nil {
		return err
	}
	defer unlockFile()

	f, err := loadWaitStoreFile(projectRoot)
	if err != nil {
		return err
	}
	return fn(&f)
}

func loadWaitStoreFile(projectRoot string) (waitStoreFile, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return waitStoreFile{}, errfmt.Errorf("project root is required")
	}
	path := waitStorePath(projectRoot)
	b, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return waitStoreFile{}, nil
		}
		return waitStoreFile{}, errfmt.Errorf("read waits: %w", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return waitStoreFile{}, nil
	}
	var f waitStoreFile
	if err := json.Unmarshal(b, &f); err != nil {
		return waitStoreFile{}, errfmt.Errorf("parse waits: %w", err)
	}
	return f, nil
}

func saveWaitStoreFile(projectRoot string, f waitStoreFile) error {
	path := waitStorePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return errfmt.Errorf("create mesh state dir: %w", err)
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return errfmt.Errorf("marshal waits: %w", err)
	}
	if err := fileutil.WriteDurableSecureFile(path, append(b, '\n')); err != nil {
		return errfmt.Errorf("write waits: %w", err)
	}
	return nil
}

func normalizeWaitNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func normalizeWaitSubscribers(subs []string, seatID string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	for _, s := range subs {
		add(s)
	}
	if len(out) == 0 && strings.TrimSpace(seatID) != "" {
		add(seatID)
	}
	return out
}

// RegisterWait validates and persists a first-class wait on a seat or object.
func RegisterWait(projectRoot string, in WaitInput) (WaitRecord, error) {
	seatID := strings.TrimSpace(in.SeatID)
	objectID := strings.TrimSpace(in.ObjectID)
	if seatID == "" && objectID == "" {
		return WaitRecord{}, errfmt.Errorf("seat_id or object_id is required to register wait")
	}
	condKind, ok := NormalizeWaitConditionKind(in.ConditionKind)
	if !ok {
		return WaitRecord{}, errfmt.Errorf("invalid wait condition_kind %q (expected message, job, date, or person)", in.ConditionKind)
	}
	clearedBy := strings.TrimSpace(in.ClearedBy)
	if clearedBy == "" {
		return WaitRecord{}, errfmt.Errorf("cleared_by is required to register wait")
	}
	now := normalizeWaitNow(in.Now)
	if in.ExpiresAt.IsZero() {
		return WaitRecord{}, errfmt.Errorf("expires_at is required to register wait")
	}
	exp := in.ExpiresAt.UTC()
	if !exp.After(now) {
		return WaitRecord{}, errfmt.Errorf("expires_at (%s) must be in the future", exp.Format(time.RFC3339))
	}

	targetKind := WaitTargetSeat
	if objectID != "" {
		targetKind = WaitTargetObject
	}

	rec := WaitRecord{
		ID:            "WAIT-" + strings.TrimPrefix(NewEventID(), "AFE-"),
		TargetKind:    targetKind,
		SeatID:        seatID,
		ObjectID:      objectID,
		ConditionKind: condKind,
		ConditionRef:  strings.TrimSpace(in.ConditionRef),
		ClearedBy:     clearedBy,
		ExpiresAt:     exp.Format(time.RFC3339Nano),
		Status:        WaitStatusOpen,
		Subscribers:   normalizeWaitSubscribers(in.Subscribers, seatID),
		WakeMessage:   strings.TrimSpace(in.WakeMessage),
		WatcherPID:    in.WatcherPID,
		CreatedAt:     now.Format(time.RFC3339Nano),
	}

	err := withLockedWaitStore(projectRoot, func(f *waitStoreFile) error {
		f.Waits = append(f.Waits, rec)
		return saveWaitStoreFile(projectRoot, *f)
	})
	if err != nil {
		return WaitRecord{}, err
	}
	return rec, nil
}

// ClearWait transitions an open wait to cleared (if authorized and not expired)
// and emits a wait_cleared feed event once for each subscribed seat.
func ClearWait(projectRoot string, in ClearWaitInput) (ClearWaitResult, error) {
	waitID := strings.TrimSpace(in.WaitID)
	if waitID == "" {
		return ClearWaitResult{}, errfmt.Errorf("wait_id is required to clear wait")
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return ClearWaitResult{}, errfmt.Errorf("actor is required to clear wait")
	}
	now := normalizeWaitNow(in.Now)
	nowStr := now.Format(time.RFC3339Nano)

	var (
		res       ClearWaitResult
		shouldSig bool
	)
	err := withLockedWaitStore(projectRoot, func(f *waitStoreFile) error {
		idx := -1
		for i := range f.Waits {
			if f.Waits[i].ID == waitID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return errfmt.Errorf("wait %q not found", waitID)
		}

		cur := &f.Waits[idx]
		if !strings.EqualFold(strings.TrimSpace(cur.Status), WaitStatusOpen) {
			res.Wait = *cur
			res.AlreadyClosed = true
			res.Expired = strings.EqualFold(strings.TrimSpace(cur.Status), WaitStatusExpired)
			return nil
		}
		if !strings.EqualFold(actor, cur.ClearedBy) {
			return errfmt.Errorf("actor %q is not authorized to clear wait %s (expected %q)", actor, waitID, cur.ClearedBy)
		}
		if !cur.IsLive(now) {
			cur.Status = WaitStatusExpired
			cur.ClearedAt = nowStr
			if saveErr := saveWaitStoreFile(projectRoot, *f); saveErr != nil {
				return saveErr
			}
			res.Wait = *cur
			res.Expired = true
			return nil
		}

		cur.Status = WaitStatusCleared
		cur.ClearedAt = nowStr
		cur.ClearedByActor = actor
		if cur.SignalledAt == "" {
			cur.SignalledAt = nowStr
			shouldSig = true
		}
		if saveErr := saveWaitStoreFile(projectRoot, *f); saveErr != nil {
			return saveErr
		}
		res.Wait = *cur
		return nil
	})
	if err != nil {
		return ClearWaitResult{}, err
	}
	if !shouldSig || in.SkipFeed {
		return res, nil
	}

	evIDs, emitErr := emitWaitClearedEvents(projectRoot, res.Wait, actor, strings.TrimSpace(in.Reason), in.EventEmitter)
	if emitErr != nil {
		return res, emitErr
	}
	res.EmittedEventIDs = evIDs
	return res, nil
}

func emitWaitClearedEvents(projectRoot string, w WaitRecord, actor, reason string, emitter EventEmitter) ([]string, error) {
	msg := strings.TrimSpace(w.WakeMessage)
	if msg == "" {
		msg = "WAIT_CLEARED — " + w.ID + " (" + w.ConditionKind + ")"
		if w.ObjectID != "" {
			msg += " on " + w.ObjectID
		}
		if reason != "" {
			msg += ": " + reason
		}
	}
	meta := map[string]any{
		"wait_id":        w.ID,
		"condition_kind": w.ConditionKind,
		"cleared_by":     actor,
	}
	if w.ConditionRef != "" {
		meta["condition_ref"] = w.ConditionRef
	}
	if w.ObjectID != "" {
		meta["object_id"] = w.ObjectID
	}
	if w.SeatID != "" {
		meta["seat_id"] = w.SeatID
	}

	targets := w.Subscribers
	if len(targets) == 0 {
		targets = []string{""}
	}
	var eventIDs []string
	for _, sub := range targets {
		appended, err := AppendEvent(AppendEventInput{
			ProjectRoot:      projectRoot,
			Message:          msg,
			AgentID:          actor,
			ToAgentID:        strings.TrimSpace(sub),
			Sender:           FeedSenderCoordinator,
			EventType:        FeedEventTypeWaitCleared,
			SelfACK:          false,
			SkipEnabledCheck: true,
			EventEmitter:     emitter,
			Metadata:         meta,
		})
		if err != nil {
			return eventIDs, errfmt.Newf("emit wait_cleared event for %s", w.ID).Wrap(err)
		}
		eventIDs = append(eventIDs, appended.EventID)
	}
	return eventIDs, nil
}

// ListWaits returns all persisted wait records for projectRoot.
func ListWaits(projectRoot string) ([]WaitRecord, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	f, err := loadWaitStoreFile(projectRoot)
	if err != nil {
		return nil, err
	}
	return f.Waits, nil
}

// ListLiveWaits returns all non-expired open wait records at now.
func ListLiveWaits(projectRoot string, now time.Time) ([]WaitRecord, error) {
	waits, err := ListWaits(projectRoot)
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var live []WaitRecord
	for _, w := range waits {
		if w.IsLive(now) {
			live = append(live, w)
		}
	}
	return live, nil
}

// HasLiveSeatWait reports whether seatID currently has a live wait.
func HasLiveSeatWait(projectRoot, seatID string, now time.Time) bool {
	seat := strings.TrimSpace(seatID)
	if seat == "" || strings.TrimSpace(projectRoot) == "" {
		return false
	}
	live, err := ListLiveWaits(projectRoot, now)
	if err != nil {
		return false
	}
	for _, w := range live {
		if strings.EqualFold(strings.TrimSpace(w.SeatID), seat) {
			return true
		}
	}
	return false
}

// LiveWaitObjectIDs returns a map of object_id -> WaitRecord for all live object waits.
func LiveWaitObjectIDs(projectRoot string, now time.Time) map[string]WaitRecord {
	out := map[string]WaitRecord{}
	if strings.TrimSpace(projectRoot) == "" {
		return out
	}
	live, err := ListLiveWaits(projectRoot, now)
	if err != nil {
		return out
	}
	for _, w := range live {
		if oid := strings.TrimSpace(w.ObjectID); oid != "" {
			out[oid] = w
		}
	}
	return out
}

// ExpireWaits transitions any open waits whose expires_at <= now to expired.
func ExpireWaits(projectRoot string, now time.Time) ([]WaitRecord, error) {
	now = normalizeWaitNow(now)
	nowStr := now.Format(time.RFC3339Nano)

	var expired []WaitRecord
	err := withLockedWaitStore(projectRoot, func(f *waitStoreFile) error {
		changed := false
		for i := range f.Waits {
			w := &f.Waits[i]
			if !strings.EqualFold(strings.TrimSpace(w.Status), WaitStatusOpen) {
				continue
			}
			if w.IsLive(now) {
				continue
			}
			w.Status = WaitStatusExpired
			w.ClearedAt = nowStr
			expired = append(expired, *w)
			changed = true
		}
		if !changed {
			return nil
		}
		return saveWaitStoreFile(projectRoot, *f)
	})
	return expired, err
}
