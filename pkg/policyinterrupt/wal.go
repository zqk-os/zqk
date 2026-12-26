package policyinterrupt

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

const (
	policyInterruptWALFileName      = "policy_interrupts.wal"
	policyInterruptAckWALFileName   = "policy_interrupt_acks.wal"
	policyInterruptWALCheckpointExt = ".checkpoint"
	defaultPolicyProfile            = "pol" + "icy" // logging profile id; not necessarily KindPolicy
	tmpFileSuffix                   = ".tmp"
	walFilePerm                     = paths.FilePerm600

	// maxWALLineSize limits line length when reading (single JSON object per line).
	maxWALLineSize  = 64 * 1024
	seqInitialValue = 1
	ackKeySeparator = "::"
	emptyValue      = ""
)

type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// InterruptRecord is one durable record in the policy interrupt WAL (append-only).
type InterruptRecord struct {
	Seq int64     `json:"seq"`
	Ts  time.Time `json:"ts"`

	// Profile is the queue/profile name. For v1 this is always "policy".
	Profile string `json:"profile"`

	Severity    Severity `json:"severity"`
	AckRequired bool     `json:"ack_required"`

	// DedupeKey identifies the logical interrupt instance. The gate checks ack by (profile, dedupe_key).
	DedupeKey string `json:"dedupe_key"`

	// Phase 14: Neurological Governance Fields
	Confidence     float64 `json:"confidence,omitempty"`      // Confidence interval [0.0, 1.0] of the agent's logic.
	IsStreaming    bool    `json:"is_streaming,omitempty"`    // If true, this is a non-blocking stream; humans can steer.
	DecisionBranch string  `json:"decision_branch,omitempty"` // The isolated context tree identifier this interrupt relates to.

	PolicyID         string `json:"policy_id,omitempty"`
	OriginOperation  string `json:"origin_operation,omitempty"`
	OriginActorID    string `json:"origin_actor_id,omitempty"`
	Message          string `json:"message,omitempty"`
	SuggestedAction  string `json:"suggested_action,omitempty"`
	ExpiresAtRFC3339 string `json:"expires_at,omitempty"`
}

// AckRecord is one durable record in the policy interrupt ack WAL (append-only).
type AckRecord struct {
	Seq int64     `json:"seq"`
	Ts  time.Time `json:"ts"`

	Profile   string `json:"profile"`
	DedupeKey string `json:"dedupe_key"`
	AckedBy   string `json:"acked_by"`

	// Phase 14: Neurological Governance Fields
	SteeringAction string `json:"steering_action,omitempty"` // Real-time course correction passed back to the agent

	Reason           string `json:"reason,omitempty"`
	ExpiresAtRFC3339 string `json:"expires_at,omitempty"`
}

type checkpoint struct {
	LastReplayedSeq  int64 `json:"last_replayed_seq"`
	LastCompactedSeq int64 `json:"last_compacted_seq"`
}

var (
	renameWALFn  = fileutil.Rename
	marshalAckFn = json.Marshal
	replayAckFn  = ReplayFrom[AckRecord]
)

func newWAL[T any](projectRoot, filename string) (*walutil.JSONLineWAL[T], error) {
	return walutil.OpenJSONLineWAL[T](projectRoot, filename, policyInterruptWALCheckpointExt, maxWALLineSize)
}

func withWAL[T any](projectRoot, filename string, fn func(*walutil.JSONLineWAL[T]) error) (err error) {
	w, err := newWAL[T](projectRoot, filename)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := w.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	return fn(w)
}

func defaultProfile(profile string) string {
	if profile == emptyValue {
		return defaultPolicyProfile
	}
	return profile
}

func isExpiredRFC3339(expiresAt string, now time.Time) (time.Time, bool, bool) {
	if expiresAt == emptyValue {
		return time.Time{}, false, false
	}
	t, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return time.Time{}, false, false
	}
	return t, true, now.After(t)
}

func readCheckpoint(path string) checkpoint {
	var ck checkpoint
	if err := walutil.ReadJSONFile(path, &ck); err != nil {
		return checkpoint{}
	}
	return ck
}

func writeCheckpointAtomic(path string, ck checkpoint) error {
	return walutil.WriteJSONFileAtomic(path, ck, walFilePerm)
}

// ReplayFrom reads records from the WAL starting at seqAfter (exclusive).
func ReplayFrom[T any](walPath string, seqAfter int64, parse func([]byte) (*T, error), fn func(*T) error) error {
	return walutil.ReplayFrom[T](
		walPath,
		maxWALLineSize,
		seqAfter,
		parse,
		func(rec *T) int64 { return walutil.ExtractSeqFromAnyJSON(rec) },
		fn,
	)
}

func parseInterrupt(line []byte) (*InterruptRecord, error) {
	var rec InterruptRecord
	if err := json.Unmarshal(line, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func parseAck(line []byte) (*AckRecord, error) {
	var rec AckRecord
	if err := json.Unmarshal(line, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// AckState is the latest ack per (profile, dedupe_key).
type AckState struct {
	AckedAt   time.Time
	AckedBy   string
	ExpiresAt time.Time
	HasExpiry bool
}

func ackKey(profile, dedupeKey string) string {
	return strings.TrimSpace(profile) + ackKeySeparator + strings.TrimSpace(dedupeKey)
}

func applyAckRecord(state map[string]AckState, rec *AckRecord, now time.Time) {
	k := ackKey(rec.Profile, rec.DedupeKey)
	st := AckState{AckedAt: rec.Ts, AckedBy: rec.AckedBy}
	if t, ok, expired := isExpiredRFC3339(rec.ExpiresAtRFC3339, now); ok {
		if expired {
			delete(state, k)
			return
		}
		st.ExpiresAt = t
		st.HasExpiry = true
	}
	state[k] = st
}

func collectLatestLiveAck(latest map[string]AckRecord, rec *AckRecord, now time.Time) {
	if _, _, expired := isExpiredRFC3339(rec.ExpiresAtRFC3339, now); expired {
		return
	}
	k := ackKey(rec.Profile, rec.DedupeKey)
	if prev, ok := latest[k]; !ok || rec.Seq > prev.Seq {
		latest[k] = *rec
	}
}

// LoadAcksIncremental loads ack state by replaying the ack WAL from the checkpoint.
// It returns the in-memory map plus the updated checkpoint it wrote.
func LoadAcksIncremental(projectRoot string) (map[string]AckState, error) {
	state := make(map[string]AckState)
	err := withWAL[AckRecord](projectRoot, policyInterruptAckWALFileName, func(aw *walutil.JSONLineWAL[AckRecord]) error {
		ck := readCheckpoint(aw.CheckpointPath())
		maxSeq := ck.LastReplayedSeq
		now := time.Now().UTC()
		if err := replayAckFn(aw.Path(), 0, parseAck, func(rec *AckRecord) error {
			if rec.Seq > maxSeq {
				maxSeq = rec.Seq
			}
			applyAckRecord(state, rec, now)
			return nil
		}); err != nil {
			return err
		}
		if maxSeq > ck.LastReplayedSeq {
			ck.LastReplayedSeq = max(maxSeq, ck.LastCompactedSeq)
			return writeCheckpointAtomic(aw.CheckpointPath(), ck)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

func writeCompactedAckRecords(bw *bufio.Writer, latest map[string]AckRecord) error {
	keys := make([]string, 0, len(latest))
	for k := range latest {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Important: renumber seq in the compacted WAL so checkpoint-based replay works.
	// The checkpoint tracks the last replayed seq, so if we preserve large historical seqs and
	// also advance the checkpoint to that historical max, a subsequent replay would skip all records.
	var newSeq int64 = seqInitialValue
	for _, k := range keys {
		rec := latest[k]
		rec.Seq = newSeq
		newSeq++
		line, err := marshalAckFn(rec)
		if err != nil {
			return err
		}
		if _, err := bw.Write(line); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
	}
	return nil
}

func writeCompactedAckWAL(walPath string, latest map[string]AckRecord) (err error) {
	tmp := walPath + tmpFileSuffix
	f, err := fileutil.OpenFile(tmp, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_TRUNC, walFilePerm)
	if err != nil {
		return err
	}
	closed := false
	renamed := false
	defer func() {
		if !closed {
			if closeErr := f.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
		}
		if !renamed {
			if removeErr := fileutil.Remove(tmp); removeErr != nil && !fileutil.IsNotExist(removeErr) && err == nil {
				err = removeErr
			}
		}
	}()
	bw := bufio.NewWriter(f)
	if err := writeCompactedAckRecords(bw, latest); err != nil {
		return err
	}
	closed = true
	if err := walutil.CloseAfterFlush(bw, f); err != nil {
		return err
	}
	if err := renameWALFn(tmp, walPath); err != nil {
		return err
	}
	renamed = true
	return nil
}

// CompactAckWAL compacts the ack WAL by rewriting it to one record per live (profile,dedupe_key).
// Expired records are dropped.
func CompactAckWAL(projectRoot string) error {
	var (
		ck      checkpoint
		maxSeq  int64
		walPath string
		ckPath  string
	)
	latest := make(map[string]AckRecord)
	// Capture paths and close the WAL handle before renaming over walPath
	// so open descriptors do not block atomic replacement on Windows or flush stale buffers.
	if err := withWAL[AckRecord](projectRoot, policyInterruptAckWALFileName, func(aw *walutil.JSONLineWAL[AckRecord]) error {
		ck = readCheckpoint(aw.CheckpointPath())
		walPath = aw.Path()
		ckPath = aw.CheckpointPath()
		now := time.Now().UTC()
		return replayAckFn(walPath, 0, parseAck, func(rec *AckRecord) error {
			if rec.Seq > maxSeq {
				maxSeq = rec.Seq
			}
			collectLatestLiveAck(latest, rec, now)
			return nil
		})
	}); err != nil {
		return err
	}

	if err := writeCompactedAckWAL(walPath, latest); err != nil {
		return err
	}

	if maxSeq > 0 {
		ck.LastCompactedSeq = maxSeq
		// Reset replay checkpoint to 0 so next LoadAcksIncremental replays the compacted WAL.
		// LoadAcksIncremental will then advance LastReplayedSeq to the new (small) max seq.
		ck.LastReplayedSeq = 0
		return writeCheckpointAtomic(ckPath, ck)
	}
	return nil
}

func appendWALRecord[T any](projectRoot, filename string, assign func(seq int64, ts time.Time) T) error {
	return withWAL[T](projectRoot, filename, func(w *walutil.JSONLineWAL[T]) error {
		if err := w.Append(assign, maxWALLineSize); err != nil {
			return err
		}
		return w.Sync()
	})
}

// AppendInterrupt appends a policy interrupt record and syncs it to disk.
func AppendInterrupt(projectRoot string, rec InterruptRecord) error {
	return appendWALRecord(projectRoot, policyInterruptWALFileName, func(seq int64, ts time.Time) InterruptRecord {
		rec.Seq, rec.Ts, rec.Profile = seq, ts, defaultProfile(rec.Profile)
		return rec
	})
}

// AppendAck appends an ack record and syncs it to disk.
func AppendAck(projectRoot string, rec AckRecord) error {
	return appendWALRecord(projectRoot, policyInterruptAckWALFileName, func(seq int64, ts time.Time) AckRecord {
		rec.Seq, rec.Ts, rec.Profile = seq, ts, defaultProfile(rec.Profile)
		return rec
	})
}

func isCriticalUnackedEligible(rec *InterruptRecord, acks map[string]AckState, now time.Time) bool {
	rec.Profile = defaultProfile(rec.Profile)
	if rec.Severity != SeverityCritical || !rec.AckRequired || rec.DedupeKey == emptyValue {
		return false
	}
	if _, _, expired := isExpiredRFC3339(rec.ExpiresAtRFC3339, now); expired {
		return false
	}
	if _, ok := acks[ackKey(rec.Profile, rec.DedupeKey)]; ok {
		return false
	}
	return true
}

func replayPolicyInterruptWAL(projectRoot string, fn func(rec *InterruptRecord, now time.Time) error) error {
	return withWAL[InterruptRecord](projectRoot, policyInterruptWALFileName, func(iw *walutil.JSONLineWAL[InterruptRecord]) error {
		now := time.Now().UTC()
		return ReplayFrom[InterruptRecord](iw.Path(), 0, parseInterrupt, func(rec *InterruptRecord) error {
			return fn(rec, now)
		})
	})
}

// LoadLatestCriticalUnacked returns the most recent critical, ack_required interrupt that is not acked.
func LoadLatestCriticalUnacked(projectRoot string, acks map[string]AckState) (*InterruptRecord, error) {
	var latest *InterruptRecord
	err := replayPolicyInterruptWAL(projectRoot, func(rec *InterruptRecord, now time.Time) error {
		if !isCriticalUnackedEligible(rec, acks, now) {
			return nil
		}
		if latest == nil || rec.Seq > latest.Seq {
			cp := *rec
			latest = &cp
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return latest, nil
}

// HasPendingCriticalInterrupt reports whether an unacknowledged, non-expired
// critical interrupt exists for (profile, dedupeKey) without creating WAL files
// when none exist on disk.
func HasPendingCriticalInterrupt(projectRoot, profile, dedupeKey string) (bool, error) {
	root := strings.TrimSpace(projectRoot)
	key := strings.TrimSpace(dedupeKey)
	if root == emptyValue || key == emptyValue {
		return false, nil
	}
	walDir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
	interruptWALPath := filepath.Join(walDir, policyInterruptWALFileName)
	if _, err := fileutil.Stat(interruptWALPath); err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	now := time.Now().UTC()
	targetProfile := defaultProfile(strings.TrimSpace(profile))
	acks := make(map[string]AckState)
	ackWALPath := filepath.Join(walDir, policyInterruptAckWALFileName)
	if _, err := fileutil.Stat(ackWALPath); err == nil {
		if err := replayAckFn(ackWALPath, 0, parseAck, func(rec *AckRecord) error {
			applyAckRecord(acks, rec, now)
			return nil
		}); err != nil {
			return false, err
		}
	} else if !fileutil.IsNotExist(err) {
		return false, err
	}

	pending := false
	if err := ReplayFrom[InterruptRecord](interruptWALPath, 0, parseInterrupt, func(rec *InterruptRecord) error {
		if !isCriticalUnackedEligible(rec, acks, now) {
			return nil
		}
		if rec.Profile == targetProfile && rec.DedupeKey == key {
			pending = true
		}
		return nil
	}); err != nil {
		return false, err
	}
	return pending, nil
}

// LoadCriticalUnacked returns critical, ack-required interrupts that are not yet acknowledged.
// Results are sorted by sequence descending (most recent first). If limit > 0, returns up to limit items.
func LoadCriticalUnacked(projectRoot string, acks map[string]AckState, limit int) ([]InterruptRecord, error) {
	out := make([]InterruptRecord, 0, 16)
	err := replayPolicyInterruptWAL(projectRoot, func(rec *InterruptRecord, now time.Time) error {
		if !isCriticalUnackedEligible(rec, acks, now) {
			return nil
		}
		out = append(out, *rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
