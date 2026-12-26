package agentfeed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	filelock "github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Peer-ack await registry: register on steer, fire wake callback on feed ack
// (same “register then notify” shape as agent next --on-validation-failure wake).

const (
	AwaitActionWake      = "wake"
	AwaitStatusOpen      = "open"
	AwaitStatusCompleted = "completed"
	AwaitStatusCancelled = "cancelled"
	AwaitStatusExpired   = "expired"
)

// PeerAckAwait is one registered “ring me when peer_acks this event_id” callback.
type PeerAckAwait struct {
	ID          string `json:"id"`
	EventID     string `json:"event_id"`
	FromAgentID string `json:"from_agent_id"`
	ToAgentID   string `json:"to_agent_id,omitempty"`
	Action      string `json:"action"`
	WakeMessage string `json:"wake_message,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	CompletedAt string `json:"completed_at,omitempty"`
	ProjectRoot string `json:"project_root,omitempty"`
}

// PeerAckAwaitInput is the register request.
type PeerAckAwaitInput struct {
	EventID     string
	FromAgentID string
	ToAgentID   string
	Action      string
	WakeMessage string
}

type peerAckAwaitFile struct {
	Awaits []PeerAckAwait `json:"awaits"`
}

// PeerAckAwaitFireFunc is the callback invoked when a peer-ack await completes.
type PeerAckAwaitFireFunc func(PeerAckAwait) error

var (
	peerAckAwaitMu     sync.Mutex
	peerAckAwaitFireMu sync.RWMutex
	peerAckAwaitFireFn PeerAckAwaitFireFunc = defaultPeerAckAwaitFire
)

// SetPeerAckAwaitFire replaces the peer-ack await callback safely across goroutines
// and returns the previous callback. Passing nil disables firing callbacks.
func SetPeerAckAwaitFire(fn PeerAckAwaitFireFunc) PeerAckAwaitFireFunc {
	peerAckAwaitFireMu.Lock()
	prev := peerAckAwaitFireFn
	peerAckAwaitFireFn = fn
	peerAckAwaitFireMu.Unlock()
	return prev
}

// CurrentPeerAckAwaitFire returns the active peer-ack await callback (may be nil when disabled).
func CurrentPeerAckAwaitFire() PeerAckAwaitFireFunc {
	peerAckAwaitFireMu.RLock()
	fn := peerAckAwaitFireFn
	peerAckAwaitFireMu.RUnlock()
	return fn
}

// PeerAckAwaitFire invokes the active peer-ack await callback safely across goroutines.
// Use SetPeerAckAwaitFire to override or disable it.
func PeerAckAwaitFire(a PeerAckAwait) error {
	fn := CurrentPeerAckAwaitFire()
	if fn == nil {
		return nil
	}
	return fn(a)
}

func peerAckAwaitStorePath(projectRoot string) string {
	return paths.PeerAckAwaitsPath(projectRoot)
}

func acquirePeerAckAwaitFileLock(projectRoot string) (func(), error) {
	lockPath := peerAckAwaitStorePath(projectRoot) + ".lock"
	handle, err := filelock.NewAutoCleanupStrategy().AcquireLock(lockPath, 30*time.Second)
	if err != nil {
		return nil, errfmt.Errorf("lock peer_ack awaits: %w", err)
	}
	return func() {
		if relErr := handle.Release(); relErr != nil {
			logging.LogSwallowedError(relErr)
		}
	}, nil
}

func loadLockedPeerAckAwaitFile(projectRoot string) (peerAckAwaitFile, func(), error) {
	peerAckAwaitMu.Lock()
	unlockFile, err := acquirePeerAckAwaitFileLock(projectRoot)
	if err != nil {
		peerAckAwaitMu.Unlock()
		return peerAckAwaitFile{}, nil, err
	}
	unlock := func() {
		unlockFile()
		peerAckAwaitMu.Unlock()
	}
	f, err := loadPeerAckAwaitFile(projectRoot)
	if err != nil {
		unlock()
		return peerAckAwaitFile{}, nil, err
	}
	return f, unlock, nil
}

// RegisterPeerAckAwait records an open await for event_id (caller will be woken on peer_ack).
func RegisterPeerAckAwait(projectRoot string, in PeerAckAwaitInput) (PeerAckAwait, error) {
	eventID := strings.TrimSpace(in.EventID)
	from := strings.TrimSpace(in.FromAgentID)
	if eventID == "" {
		return PeerAckAwait{}, errfmt.Errorf("event_id is required to register peer-ack await")
	}
	if from == "" {
		return PeerAckAwait{}, errfmt.Errorf("from_agent_id is required to register peer-ack await")
	}
	action := strings.TrimSpace(in.Action)
	if action == "" {
		action = AwaitActionWake
	}
	msg := strings.TrimSpace(in.WakeMessage)
	if msg == "" {
		msg = PeerAckPasteStub(eventID)
	}
	a := PeerAckAwait{
		ID:          "AWAIT-" + strings.TrimPrefix(NewEventID(), "AFE-"),
		EventID:     eventID,
		FromAgentID: from,
		ToAgentID:   strings.TrimSpace(in.ToAgentID),
		Action:      action,
		WakeMessage: msg,
		Status:      AwaitStatusOpen,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		ProjectRoot: projectRoot,
	}

	f, unlock, err := loadLockedPeerAckAwaitFile(projectRoot)
	if err != nil {
		return PeerAckAwait{}, err
	}
	defer unlock()
	f.Awaits = append(f.Awaits, a)
	if err := savePeerAckAwaitFile(projectRoot, f); err != nil {
		return PeerAckAwait{}, err
	}
	return a, nil
}

// CompletePeerAckAwaits marks open awaits for eventID completed and fires callbacks.
// ackingAgentID must match await.ToAgentID when set (seat-bound; blocks impersonation).
func CompletePeerAckAwaits(projectRoot, eventID, ackingAgentID string) ([]PeerAckAwait, error) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return nil, errfmt.Errorf("event_id is required to complete peer-ack awaits")
	}
	acking := strings.TrimSpace(ackingAgentID)
	f, unlock, err := loadLockedPeerAckAwaitFile(projectRoot)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var done []PeerAckAwait
	for i := range f.Awaits {
		a := &f.Awaits[i]
		if a.Status != AwaitStatusOpen || a.EventID != eventID {
			continue
		}
		if to := strings.TrimSpace(a.ToAgentID); to != "" && acking != "" {
			if !seatMatchesAgent(Seat{AgentID: to}, acking) {
				continue
			}
		}
		a.Status = AwaitStatusCompleted
		a.CompletedAt = now
		done = append(done, *a)
	}
	if len(done) == 0 {
		unlock()
		return nil, nil
	}
	if err := savePeerAckAwaitFile(projectRoot, f); err != nil {
		unlock()
		return nil, err
	}
	unlock()

	for _, a := range done {
		if err := PeerAckAwaitFire(a); err != nil {
			return done, errfmt.Newf("peer-ack await fired with error for %s", a.ID).Wrap(err)
		}
	}
	return done, nil
}

func withLockedPeerAckAwaitFile(projectRoot string, fn func(f *peerAckAwaitFile) error) error {
	f, unlock, err := loadLockedPeerAckAwaitFile(projectRoot)
	if err != nil {
		return err
	}
	defer unlock()
	return fn(&f)
}

// ListOpenPeerAckAwaits returns open awaits owned by fromAgentID (empty agent = all open).
func ListOpenPeerAckAwaits(projectRoot, fromAgentID string) ([]PeerAckAwait, error) {
	from := strings.TrimSpace(fromAgentID)
	var out []PeerAckAwait
	err := withLockedPeerAckAwaitFile(projectRoot, func(f *peerAckAwaitFile) error {
		for _, a := range f.Awaits {
			if a.Status != AwaitStatusOpen {
				continue
			}
			if from != "" && !strings.EqualFold(a.FromAgentID, from) {
				continue
			}
			out = append(out, a)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExpirePeerAckAwaits marks open awaits expired if older than maxAge.
// PeerAckAwaitRelievesOutbox reports whether eventID should stop blocking
// outbox_awaiting_peer_ack. Terminal await statuses (expired / cancelled /
// completed) relieve. Missing await records also relieve: correspondence scans
// the full JSONL for directed steers, so pre-registry or drained events with no
// peer_ack_awaits row must not strand PROCESS-ADMIN on await_peer_ack_keep_working
// forever after SCH-PEER-ACK-TIMEOUT (open count 0) — observed CAP outbox with
// Nov-era AFEs while awaits file had only completed/expired rows.
// Open awaits do not relieve (hourglass still live).
func PeerAckAwaitRelievesOutbox(projectRoot, eventID string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" || strings.TrimSpace(projectRoot) == "" {
		return false
	}
	f, unlock, err := loadLockedPeerAckAwaitFile(projectRoot)
	if err != nil {
		return false
	}
	defer unlock()
	for i := range f.Awaits {
		a := f.Awaits[i]
		if a.EventID != eventID {
			continue
		}
		switch a.Status {
		case AwaitStatusExpired, AwaitStatusCancelled, AwaitStatusCompleted:
			return true
		case AwaitStatusOpen:
			return false
		}
		// Unknown status: fail closed (keep hourglass) rather than stranding CAP.
		return false
	}
	// No await row for this event → not an active hourglass; do not clog outbox.
	// TRACK: CAP outbox Nov-era AFEs with open awaits=0 after SCH-PEER-ACK-TIMEOUT.
	return true
}

// ExpireStaleAwaitsResult summarizes stale peer-ack await expiry and its audit events.
type ExpireStaleAwaitsResult struct {
	Expired      []PeerAckAwait `json:"expired,omitempty"`
	ExpiredCount int            `json:"expired_count"`
	EventIDs     []string       `json:"event_ids,omitempty"`
	Threshold    string         `json:"threshold"`
	DryRun       bool           `json:"dry_run,omitempty"`
}

func awaitExpiredEventID(awaitID string) string {
	id := strings.TrimSpace(awaitID)
	if id == "" {
		return NewEventID()
	}
	return "AFE-EXPIRED-" + id
}

func expireOpenPeerAckAwaitsLocked(f *peerAckAwaitFile, now time.Time, maxAge time.Duration, dryRun bool) ([]PeerAckAwait, bool) {
	var expired []PeerAckAwait
	changed := false
	completedAt := now.Format(time.RFC3339)
	for i := range f.Awaits {
		a := &f.Awaits[i]
		if a.Status != AwaitStatusOpen {
			continue
		}
		t, parseErr := time.Parse(time.RFC3339, a.CreatedAt)
		if parseErr != nil {
			continue
		}
		if now.Sub(t) > maxAge {
			candidate := *a
			candidate.Status = AwaitStatusExpired
			candidate.CompletedAt = completedAt
			expired = append(expired, candidate)
			if !dryRun {
				a.Status = AwaitStatusExpired
				a.CompletedAt = completedAt
				changed = true
			}
		}
	}
	return expired, changed
}

// ExpireStalePeerAckAwaits marks open awaits older than maxAge as expired and appends
// deterministic await_expired audit events to the append-only feed JSONL so feed_health
// recovers without losing auditability. When dryRun is true, no state or feed files are mutated.
func ExpireStalePeerAckAwaits(projectRoot string, maxAge time.Duration, dryRun bool) (ExpireStaleAwaitsResult, error) {
	if maxAge <= 0 {
		maxAge = DefaultStaleAwaitThreshold
	}
	res := ExpireStaleAwaitsResult{
		Threshold: maxAge.String(),
		DryRun:    dryRun,
	}

	now := time.Now().UTC()
	var expired []PeerAckAwait
	err := withLockedPeerAckAwaitFile(projectRoot, func(f *peerAckAwaitFile) error {
		var changed bool
		expired, changed = expireOpenPeerAckAwaitsLocked(f, now, maxAge, dryRun)
		if dryRun || !changed {
			return nil
		}
		return savePeerAckAwaitFile(projectRoot, *f)
	})
	if err != nil {
		return res, err
	}

	res.Expired = expired
	res.ExpiredCount = len(expired)
	if dryRun || len(expired) == 0 {
		return res, nil
	}

	for _, a := range expired {
		evID := awaitExpiredEventID(a.ID)
		msg := "AWAIT_EXPIRED — await " + a.ID + " for event " + a.EventID + " (from=" + a.FromAgentID
		if to := strings.TrimSpace(a.ToAgentID); to != "" {
			msg += " to=" + to
		}
		msg += ") auto-expired after exceeding " + maxAge.String() + " threshold"
		appended, appendErr := AppendEvent(AppendEventInput{
			ProjectRoot:      projectRoot,
			EventID:          evID,
			Message:          msg,
			AgentID:          FeedKernelAgentID,
			Sender:           FeedSenderCoordinator,
			EventType:        FeedEventTypeAwaitExpired,
			InReplyTo:        a.EventID,
			SelfACK:          false,
			SkipEnabledCheck: true,
		})
		if appendErr != nil {
			return res, errfmt.Newf("append await_expired audit event for %s", a.ID).Wrap(appendErr)
		}
		res.EventIDs = append(res.EventIDs, appended.EventID)
	}
	return res, nil
}

func ExpirePeerAckAwaits(projectRoot string, maxAge time.Duration) ([]PeerAckAwait, error) {
	now := time.Now().UTC()
	var expired []PeerAckAwait
	changed := false
	err := withLockedPeerAckAwaitFile(projectRoot, func(f *peerAckAwaitFile) error {
		expired, changed = expireOpenPeerAckAwaitsLocked(f, now, maxAge, false)
		if !changed {
			return nil
		}
		return savePeerAckAwaitFile(projectRoot, *f)
	})
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, nil
	}
	return expired, nil
}

func loadPeerAckAwaitFile(projectRoot string) (peerAckAwaitFile, error) {
	path := peerAckAwaitStorePath(projectRoot)
	b, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return peerAckAwaitFile{}, nil
		}
		return peerAckAwaitFile{}, errfmt.Errorf("read peer_ack awaits: %w", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return peerAckAwaitFile{}, nil
	}
	var f peerAckAwaitFile
	if err := json.Unmarshal(b, &f); err != nil {
		return peerAckAwaitFile{}, errfmt.Errorf("parse peer_ack awaits: %w", err)
	}
	return f, nil
}

func savePeerAckAwaitFile(projectRoot string, f peerAckAwaitFile) error {
	path := peerAckAwaitStorePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return errfmt.Errorf("create mesh state dir: %w", err)
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return errfmt.Errorf("marshal peer_ack awaits: %w", err)
	}
	if err := fileutil.WriteDurableSecureFile(path, append(b, '\n')); err != nil {
		return errfmt.Errorf("write peer_ack awaits: %w", err)
	}
	return nil
}

func defaultPeerAckAwaitFire(a PeerAckAwait) error {
	if a.Action != AwaitActionWake && a.Action != "" {
		return nil // unknown actions: recorded only
	}
	root := strings.TrimSpace(a.ProjectRoot)
	if root == "" {
		// resolve from cwd when firing from CLI without a stored project
		if testRoot := zqkenv.TestRoot().Get(); testRoot != "" {
			root = testRoot
		} else if wd, err := fileutil.Getwd(); err == nil {
			root = wd
		}
	}
	if near := paths.FindNearestProjectRoot(root); near != "" {
		root = near
	}
	msg := strings.TrimSpace(a.WakeMessage)
	if msg == "" {
		msg = PeerAckPasteStub(a.EventID)
	}
	to := strings.TrimSpace(a.FromAgentID)
	if to == "" {
		to = "peer-tpm-02"
	}
	res := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot:  root,
		Message:      msg,
		ToAgentID:    to,
		DeliveryMode: "notify",
	})
	if res.Skipped == "wake_script_missing" {
		if _, appendErr := AppendEvent(AppendEventInput{
			ProjectRoot:      root,
			Message:          msg,
			AgentID:          "peer-ack-callback",
			Sender:           FeedSenderMeshStatus,
			EventType:        FeedEventTypeMeshStatus,
			SelfACK:          false,
			SkipEnabledCheck: true,
		}); appendErr != nil {
			logging.LogSwallowedError(appendErr)
		}
		return nil
	}
	if res.Error != "" {
		return errfmt.Errorf("peer wake adapter: %s", res.Error)
	}
	return nil
}
