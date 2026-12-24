package observer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	strutil "github.com/zqk-os/zqk/pkg/stringutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// StreamInterpreterCursorSchema identifies the durable incremental cursor state schema.
	StreamInterpreterCursorSchema = "zqk_stream_interpreter_cursor_v1"
	// StreamRecommendationsSchema identifies the advisory recommendations output schema.
	StreamRecommendationsSchema = "zqk_stream_recommendations_v1"

	// DefaultStreamInterpreterMaxEventsPerRun caps how many new events one interpreter pass scans.
	DefaultStreamInterpreterMaxEventsPerRun = 100
	// DefaultPolicyPromotionThreshold is the acceptance count after which a pattern auto-promotes.
	DefaultPolicyPromotionThreshold = 3
	// DefaultStruggleDetectionThreshold is the minimum matching occurrences to emit an advisory.
	DefaultStruggleDetectionThreshold = 2

	// StreamInterpreterPersonaID is the canonical read-only advisory persona ID.
	StreamInterpreterPersonaID = "PER-SYSTEM-STREAM-INTERPRETER"
	// StreamInterpreterAgentSlug is the exported host agent slug suffix (<brand>-stream-interpreter).
	StreamInterpreterAgentSlug = "stream-interpreter"

	// Canonical struggle detector pattern identifiers.
	PatternBarePromoteLoop         = "bare_promote_loop"
	PatternRepeatedTimeoutRetry    = "repeated_timeout_retry"
	PatternLifecycleGuardBlindLoop = "lifecycle_guard_blind_retry"
	PatternRepeatedCommandFailure  = "repeated_command_failure"

	defaultStreamConsumerID    = "zqk-stream-interpreter"
	streamInterpreterCursorFN  = "stream_interpreter_cursor.json"
	streamRecommendationsFN    = "stream_recommendations.json"
	maxEvidenceSeqsPerPattern  = 20
	maxStreamEventLineBytes    = 1024 * 1024 // 1 MiB safety cap per JSONL line
	maxPreviewEvidenceSeqCount = 5
)

var kernelObjectIDTokenRegex = regexp.MustCompile(`\b(?:BLI|REQ|PRI|TST|CRIT|GOAL|MIL|ATK|TDE|TD|POL|WFL|CVS|ACC|PER|ASK)-[A-Za-z0-9_-]+\b`)

// StreamEventRecord represents one JSONL event emitted by the opt-in stream observer tee.
type StreamEventRecord struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp,omitempty"`
	StreamEventCommon
	HookPhase string `json:"hook_phase,omitempty"`
	Command   string `json:"command,omitempty"`
	Args      string `json:"args,omitempty"`
	Error     string `json:"error,omitempty"`
	Status    string `json:"status,omitempty"`
	ExitCode  int    `json:"exit_code,omitempty"`
	ObjectID  string `json:"object_id,omitempty"`
	TargetID  string `json:"target_id,omitempty"`
}

func normalizeStreamEventRecord(ev StreamEventRecord) StreamEventRecord {
	if strings.TrimSpace(ev.HookPhase) == "" && strings.TrimSpace(ev.Hook) != "" {
		ev.HookPhase = ev.Hook
	}
	if strings.TrimSpace(ev.Command) == "" && strings.TrimSpace(ev.CommandLine) != "" {
		ev.Command = ev.CommandLine
	}
	if strings.TrimSpace(ev.Args) == "" && strings.TrimSpace(ev.TargetPath) != "" {
		ev.Args = ev.TargetPath
	}
	hook := normalizedStreamHook(ev)
	if strings.TrimSpace(ev.Error) == "" &&
		strings.TrimSpace(ev.Reason) != "" &&
		!isLifecycleHook(hook) &&
		!isPreCommandHook(hook) &&
		isFailureOrRejectionDecision(ev.Decision) {
		ev.Error = ev.Reason
	}
	return ev
}

// StreamRecommendation is a single advisory-only recommendation produced by a struggle detector.
type StreamRecommendation struct {
	PatternID          string  `json:"pattern_id" yaml:"pattern_id"`
	Detector           string  `json:"detector,omitempty" yaml:"detector,omitempty"`
	RecommendedCommand string  `json:"recommended_command" yaml:"recommended_command"`
	Why                string  `json:"why" yaml:"why"`
	EvidenceSeqs       []int64 `json:"evidence_seqs" yaml:"evidence_seqs"`
	Occurrences        int     `json:"occurrences" yaml:"occurrences"`
	Accepted           bool    `json:"accepted" yaml:"accepted"`
	AcceptedCount      int     `json:"accepted_count,omitempty" yaml:"accepted_count,omitempty"`
	PolicyCovered      bool    `json:"policy_covered" yaml:"policy_covered"`
	PolicyID           string  `json:"policy_id,omitempty" yaml:"policy_id,omitempty"`
	TargetID           string  `json:"target_id,omitempty" yaml:"target_id,omitempty"`
	UpdatedAt          string  `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
}

// PromotedPolicy records that a recurring struggle pattern has graduated to policy/guard coverage.
type PromotedPolicy struct {
	PatternID   string `json:"pattern_id" yaml:"pattern_id"`
	PolicyID    string `json:"policy_id,omitempty" yaml:"policy_id,omitempty"`
	Rationale   string `json:"rationale,omitempty" yaml:"rationale,omitempty"`
	PromotedAt  string `json:"promoted_at" yaml:"promoted_at"`
	Occurrences int    `json:"occurrences" yaml:"occurrences"`
	Accepted    int    `json:"accepted" yaml:"accepted"`
}

// PatternCounter stores compact rolling per-pattern stats inside the durable cursor.
type PatternCounter struct {
	Occurrences   int     `json:"occurrences"`
	AcceptedCount int     `json:"accepted_count,omitempty"`
	LastSeq       int64   `json:"last_seq"`
	LastSeenAt    string  `json:"last_seen_at,omitempty"`
	LastTarget    string  `json:"last_target,omitempty"`
	EvidenceSeqs  []int64 `json:"evidence_seqs,omitempty"`
}

// StreamInterpreterCursor persists the monotonic incremental position and rolling counters.
type StreamInterpreterCursor struct {
	Schema           string                     `json:"schema"`
	ConsumerID       string                     `json:"consumer_id"`
	LastSeq          int64                      `json:"last_seq"`
	LastOffset       int64                      `json:"last_offset"`
	TotalProcessed   int64                      `json:"total_processed"`
	TotalRuns        int64                      `json:"total_runs"`
	LastRunAt        string                     `json:"last_run_at,omitempty"`
	PatternStats     map[string]*PatternCounter `json:"pattern_stats,omitempty"`
	PromotedPolicies map[string]PromotedPolicy  `json:"promoted_policies,omitempty"`
}

// StreamRecommendationsState is the persisted advisory output document (.zqk/state/stream_recommendations.json).
type StreamRecommendationsState struct {
	Schema           string                    `json:"schema"`
	UpdatedAt        string                    `json:"updated_at"`
	LastSeq          int64                     `json:"last_seq"`
	Recommendations  []StreamRecommendation    `json:"recommendations"`
	PromotedPolicies map[string]PromotedPolicy `json:"promoted_policies,omitempty"`
}

// DetectorMatch captures a single detector hit for an observed event.
type DetectorMatch struct {
	RecommendedCommand string
	Why                string
	TargetID           string
	Threshold          int
}

// StreamDetector evaluates an observed stream event against a rolling pattern counter.
type StreamDetector interface {
	PatternID() string
	Detect(ev StreamEventRecord, counter *PatternCounter) *DetectorMatch
}

// StreamInterpreterOptions configures a single bounded interpreter pass.
type StreamInterpreterOptions struct {
	ConsumerID      string
	MaxEventsPerRun int
	Detectors       []StreamDetector
	Now             func() time.Time
	EventsPath      string
}

// StreamInterpretResult summarizes one incremental cursor interpreter pass.
type StreamInterpretResult struct {
	Cursor                 StreamInterpreterCursor   `json:"cursor"`
	EventsScanned          int                       `json:"events_scanned"`
	EventsSkippedBySeq     int                       `json:"events_skipped_by_seq"`
	ActiveDetectors        int                       `json:"active_detectors"`
	SuppressedDetectors    int                       `json:"suppressed_detectors"`
	DetectorChecksExecuted int                       `json:"detector_checks_executed"`
	BudgetCapped           bool                      `json:"budget_capped"`
	Recommendations        []StreamRecommendation    `json:"recommendations,omitempty"`
	ActiveRecommendations  []StreamRecommendation    `json:"active_recommendations,omitempty"`
	PromotedPolicies       map[string]PromotedPolicy `json:"promoted_policies,omitempty"`
}

// StreamObserverEventsPath returns the opt-in JSONL stream path (.zqk/streams/observer/events.jsonl).
func StreamObserverEventsPath(projectRoot string) string {
	return paths.ObserverStreamEventsPath(projectRoot)
}

// StreamInterpreterCursorPath returns the cursor state file path (.zqk/state/stream_interpreter_cursor.json).
func StreamInterpreterCursorPath(projectRoot string) string {
	return filepath.Join(paths.StateDirPath(projectRoot), streamInterpreterCursorFN)
}

// StreamRecommendationsPath returns the advisory output file path (.zqk/state/stream_recommendations.json).
func StreamRecommendationsPath(projectRoot string) string {
	return filepath.Join(paths.StateDirPath(projectRoot), streamRecommendationsFN)
}

// DefaultStreamDetectors returns the built-in pluggable struggle detectors.
func DefaultStreamDetectors() []StreamDetector {
	return []StreamDetector{
		barePromoteLoopDetector{},
		repeatedTimeoutRetryDetector{},
		lifecycleGuardBlindRetryDetector{},
		repeatedCommandFailureDetector{},
	}
}

// InterpretStream advances the incremental cursor over newly appended observer stream events,
// evaluates active (non-policy-covered) detectors within max_events_per_run, and persists
// advisory-only recommendations with 0600 permissions.
func InterpretStream(ctx context.Context, projectRoot string, opts StreamInterpreterOptions) (*StreamInterpretResult, error) {
	eventsPath := strings.TrimSpace(opts.EventsPath)
	if eventsPath == "" {
		eventsPath = StreamObserverEventsPath(projectRoot)
	}
	unlock, lockErr := lockObserverStreamFiles(observerProjectStreamPath(projectRoot), eventsPath)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlock()
	return interpretStreamLocked(ctx, projectRoot, opts)
}

func interpretStreamLocked(ctx context.Context, projectRoot string, opts StreamInterpreterOptions) (*StreamInterpretResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if err := strutil.ErrorOnBlank(projectRoot, "stream interpreter: projectRoot cannot be blank"); err != nil {
		return nil, err
	}

	consumerID := strings.TrimSpace(opts.ConsumerID)
	if consumerID == "" {
		consumerID = defaultStreamConsumerID
	}
	maxEvents := opts.MaxEventsPerRun
	if maxEvents <= 0 {
		maxEvents = DefaultStreamInterpreterMaxEventsPerRun
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	nowRFC3339 := nowFn().UTC().Format(time.RFC3339)

	cursor, recState, err := loadStreamInterpreterState(projectRoot, consumerID)
	if err != nil {
		return nil, err
	}
	detectors := opts.Detectors
	if len(detectors) == 0 {
		detectors = DefaultStreamDetectors()
	}
	activeDetectors, suppressedCount := resolveActiveStreamDetectors(detectors, cursor.PromotedPolicies)

	result := &StreamInterpretResult{
		Cursor:              *cursor,
		ActiveDetectors:     len(activeDetectors),
		SuppressedDetectors: suppressedCount,
		PromotedPolicies:    clonePromotedPolicies(cursor.PromotedPolicies),
	}

	eventsPath := strings.TrimSpace(opts.EventsPath)
	if eventsPath == "" {
		eventsPath = StreamObserverEventsPath(projectRoot)
	}
	info, statErr := fileutil.Lstat(eventsPath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			result.Recommendations = cloneRecommendations(recState.Recommendations)
			result.ActiveRecommendations = filterActiveRecommendations(recState.Recommendations)
			return result, nil
		}
		return nil, fmt.Errorf("stream interpreter: stat events stream: %w", statErr)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("stream interpreter: refusing non-regular stream file %s", eventsPath)
	}

	readRes, err := readIncrementalStreamEvents(ctx, eventsPath, info.Size(), cursor.LastSeq, cursor.LastOffset, maxEvents)
	if err != nil {
		return nil, err
	}

	recByPattern := indexRecommendationsByPattern(recState.Recommendations)
	result.DetectorChecksExecuted = applyStreamDetectorsToEvents(readRes.Events, activeDetectors, cursor, recByPattern, nowRFC3339)

	cursor.LastOffset = readRes.NextOffset
	cursor.TotalRuns++
	cursor.LastRunAt = nowRFC3339

	recs := flattenSortedRecommendations(recByPattern, cursor.PromotedPolicies)
	recState.Schema = StreamRecommendationsSchema
	recState.UpdatedAt = nowRFC3339
	recState.LastSeq = cursor.LastSeq
	recState.Recommendations = recs
	recState.PromotedPolicies = clonePromotedPolicies(cursor.PromotedPolicies)

	if err := saveStreamInterpreterCursor(projectRoot, cursor); err != nil {
		return nil, err
	}
	if err := saveStreamRecommendationsState(projectRoot, recState); err != nil {
		return nil, err
	}

	result.Cursor = *cursor
	result.EventsScanned = len(readRes.Events)
	result.EventsSkippedBySeq = readRes.SkippedBySeq
	result.BudgetCapped = readRes.BudgetCapped
	result.Recommendations = cloneRecommendations(recs)
	result.ActiveRecommendations = filterActiveRecommendations(recs)
	result.PromotedPolicies = clonePromotedPolicies(cursor.PromotedPolicies)
	return result, nil
}

func loadStreamInterpreterState(projectRoot, consumerID string) (*StreamInterpreterCursor, *StreamRecommendationsState, error) {
	cursor, err := LoadStreamInterpreterCursor(projectRoot, consumerID)
	if err != nil {
		return nil, nil, err
	}
	recState, err := LoadStreamRecommendationsState(projectRoot)
	if err != nil {
		return nil, nil, err
	}
	if recState == nil {
		recState = &StreamRecommendationsState{
			Schema:           StreamRecommendationsSchema,
			PromotedPolicies: map[string]PromotedPolicy{},
		}
	}
	if recState.PromotedPolicies == nil {
		recState.PromotedPolicies = map[string]PromotedPolicy{}
	}
	for pid, pol := range recState.PromotedPolicies {
		if _, exists := cursor.PromotedPolicies[pid]; !exists {
			cursor.PromotedPolicies[pid] = pol
		}
	}
	return cursor, recState, nil
}

func resolveActiveStreamDetectors(detectors []StreamDetector, promoted map[string]PromotedPolicy) ([]StreamDetector, int) {
	active := make([]StreamDetector, 0, len(detectors))
	suppressed := 0
	for _, d := range detectors {
		if d == nil {
			continue
		}
		if _, covered := promoted[d.PatternID()]; covered {
			suppressed++
			continue
		}
		active = append(active, d)
	}
	return active, suppressed
}

func applyStreamDetectorsToEvents(
	events []StreamEventRecord,
	activeDetectors []StreamDetector,
	cursor *StreamInterpreterCursor,
	recByPattern map[string]StreamRecommendation,
	nowRFC3339 string,
) int {
	checks := 0
	for _, ev := range events {
		if ev.Seq > cursor.LastSeq {
			cursor.LastSeq = ev.Seq
		}
		cursor.TotalProcessed++
		for _, d := range activeDetectors {
			checks++
			pid := d.PatternID()
			candidate := nextPatternCandidate(cursor.PatternStats[pid], ev, nowRFC3339)
			match := d.Detect(ev, candidate)
			if match == nil {
				continue
			}
			recordStreamDetectorMatch(pid, match, candidate, cursor, recByPattern, nowRFC3339)
		}
	}
	return checks
}

func nextPatternCandidate(existing *PatternCounter, ev StreamEventRecord, nowRFC3339 string) *PatternCounter {
	candidate := clonePatternCounter(existing)
	candidate.Occurrences++
	candidate.LastSeq = ev.Seq
	if strings.TrimSpace(ev.Timestamp) != "" {
		candidate.LastSeenAt = ev.Timestamp
	} else {
		candidate.LastSeenAt = nowRFC3339
	}
	candidate.EvidenceSeqs = appendCappedSeq(candidate.EvidenceSeqs, ev.Seq, maxEvidenceSeqsPerPattern)
	return candidate
}

func recordStreamDetectorMatch(
	pid string,
	match *DetectorMatch,
	candidate *PatternCounter,
	cursor *StreamInterpreterCursor,
	recByPattern map[string]StreamRecommendation,
	nowRFC3339 string,
) {
	if match.TargetID != "" {
		candidate.LastTarget = sanitizeRecommendationText(match.TargetID)
	}
	cursor.PatternStats[pid] = candidate

	threshold := match.Threshold
	if threshold <= 0 {
		threshold = DefaultStruggleDetectionThreshold
	}
	if candidate.Occurrences < threshold {
		return
	}

	existing, hasExisting := recByPattern[pid]
	if !hasExisting {
		existing = StreamRecommendation{
			PatternID: pid,
			Detector:  pid,
		}
	}
	existing.RecommendedCommand = sanitizeRecommendationText(match.RecommendedCommand)
	existing.Why = sanitizeRecommendationText(match.Why)
	existing.Occurrences = candidate.Occurrences
	existing.EvidenceSeqs = append([]int64(nil), candidate.EvidenceSeqs...)
	existing.TargetID = candidate.LastTarget
	existing.UpdatedAt = nowRFC3339
	if candidate.AcceptedCount > existing.AcceptedCount {
		existing.AcceptedCount = candidate.AcceptedCount
	}
	if existing.AcceptedCount > 0 {
		existing.Accepted = true
	}
	if pol, covered := cursor.PromotedPolicies[pid]; covered {
		existing.PolicyCovered = true
		existing.PolicyID = pol.PolicyID
	}
	recByPattern[pid] = existing
}

// MarkRecommendationAccepted increments acceptance telemetry for patternID and promotes it to
// policy coverage once accepted_count reaches promoteThreshold (defaults to DefaultPolicyPromotionThreshold).
func MarkRecommendationAccepted(projectRoot, patternID string, promoteThreshold int) (*StreamRecommendation, bool, error) {
	unlock, lockErr := lockObserverStreamFiles(observerProjectStreamPath(projectRoot))
	if lockErr != nil {
		return nil, false, lockErr
	}
	defer unlock()
	return markRecommendationAcceptedLocked(projectRoot, patternID, promoteThreshold)
}

func markRecommendationAcceptedLocked(projectRoot, patternID string, promoteThreshold int) (*StreamRecommendation, bool, error) {
	if err := strutil.ErrorOnBlank(projectRoot, "stream interpreter: projectRoot cannot be blank"); err != nil {
		return nil, false, err
	}
	if err := strutil.ErrorOnBlank(patternID, "stream interpreter: patternID cannot be blank"); err != nil {
		return nil, false, err
	}
	if promoteThreshold <= 0 {
		promoteThreshold = DefaultPolicyPromotionThreshold
	}

	pid := strings.TrimSpace(patternID)
	cursor, err := LoadStreamInterpreterCursor(projectRoot, defaultStreamConsumerID)
	if err != nil {
		return nil, false, err
	}
	state, err := LoadStreamRecommendationsState(projectRoot)
	if err != nil {
		return nil, false, err
	}
	if state == nil {
		return nil, false, fmt.Errorf("stream interpreter: recommendation %q not found (no recommendations persisted)", pid)
	}

	nowRFC3339 := time.Now().UTC().Format(time.RFC3339)
	foundIdx := -1
	for i := range state.Recommendations {
		if state.Recommendations[i].PatternID == pid {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		return nil, false, fmt.Errorf("stream interpreter: recommendation %q not found", pid)
	}

	rec := &state.Recommendations[foundIdx]
	rec.Accepted = true
	rec.AcceptedCount++
	rec.UpdatedAt = nowRFC3339

	counter := cursor.PatternStats[pid]
	if counter == nil {
		counter = &PatternCounter{
			Occurrences:  rec.Occurrences,
			LastSeq:      rec.EvidenceSeqsLast(),
			EvidenceSeqs: append([]int64(nil), rec.EvidenceSeqs...),
		}
		cursor.PatternStats[pid] = counter
	}
	counter.AcceptedCount = rec.AcceptedCount

	promoted := false
	if rec.AcceptedCount >= promoteThreshold && !rec.PolicyCovered {
		polID := defaultPromotedPolicyID(pid)
		pol := PromotedPolicy{
			PatternID:   pid,
			PolicyID:    polID,
			Rationale:   fmt.Sprintf("Auto-promoted after %d accepted advisories (%d total occurrences)", rec.AcceptedCount, rec.Occurrences),
			PromotedAt:  nowRFC3339,
			Occurrences: rec.Occurrences,
			Accepted:    rec.AcceptedCount,
		}
		cursor.PromotedPolicies[pid] = pol
		if state.PromotedPolicies == nil {
			state.PromotedPolicies = map[string]PromotedPolicy{}
		}
		state.PromotedPolicies[pid] = pol
		rec.PolicyCovered = true
		rec.PolicyID = polID
		promoted = true
	}

	state.UpdatedAt = nowRFC3339
	if err := saveStreamInterpreterCursor(projectRoot, cursor); err != nil {
		return nil, false, err
	}
	if err := saveStreamRecommendationsState(projectRoot, state); err != nil {
		return nil, false, err
	}

	copyRec := *rec
	copyRec.EvidenceSeqs = append([]int64(nil), rec.EvidenceSeqs...)
	return &copyRec, promoted, nil
}

// PromotePatternToPolicy marks patternID as covered by a durable policy/guard so future
// interpreter runs suppress scanning for that pattern and reduce advisor workload.
func PromotePatternToPolicy(projectRoot, patternID, policyID, rationale string) (*PromotedPolicy, error) {
	unlock, lockErr := lockObserverStreamFiles(observerProjectStreamPath(projectRoot))
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlock()
	return promotePatternToPolicyLocked(projectRoot, patternID, policyID, rationale)
}

func promotePatternToPolicyLocked(projectRoot, patternID, policyID, rationale string) (*PromotedPolicy, error) {
	if err := strutil.ErrorOnBlank(projectRoot, "stream interpreter: projectRoot cannot be blank"); err != nil {
		return nil, err
	}
	if err := strutil.ErrorOnBlank(patternID, "stream interpreter: patternID cannot be blank"); err != nil {
		return nil, err
	}

	pid := strings.TrimSpace(patternID)
	polID := strings.TrimSpace(policyID)
	if polID == "" {
		polID = defaultPromotedPolicyID(pid)
	}
	cleanRationale := sanitizeRecommendationText(strings.TrimSpace(rationale))

	cursor, err := LoadStreamInterpreterCursor(projectRoot, defaultStreamConsumerID)
	if err != nil {
		return nil, err
	}
	state, err := LoadStreamRecommendationsState(projectRoot)
	if err != nil {
		return nil, err
	}
	if state == nil {
		state = &StreamRecommendationsState{
			Schema:           StreamRecommendationsSchema,
			LastSeq:          cursor.LastSeq,
			PromotedPolicies: map[string]PromotedPolicy{},
		}
	}
	if state.PromotedPolicies == nil {
		state.PromotedPolicies = map[string]PromotedPolicy{}
	}

	nowRFC3339 := time.Now().UTC().Format(time.RFC3339)
	occ := 0
	acc := 0
	if c := cursor.PatternStats[pid]; c != nil {
		occ = c.Occurrences
		acc = c.AcceptedCount
	}
	for i := range state.Recommendations {
		if state.Recommendations[i].PatternID == pid {
			if state.Recommendations[i].Occurrences > occ {
				occ = state.Recommendations[i].Occurrences
			}
			if state.Recommendations[i].AcceptedCount > acc {
				acc = state.Recommendations[i].AcceptedCount
			}
			state.Recommendations[i].Accepted = true
			state.Recommendations[i].PolicyCovered = true
			state.Recommendations[i].PolicyID = polID
			state.Recommendations[i].UpdatedAt = nowRFC3339
		}
	}

	pol := PromotedPolicy{
		PatternID:   pid,
		PolicyID:    polID,
		Rationale:   cleanRationale,
		PromotedAt:  nowRFC3339,
		Occurrences: occ,
		Accepted:    acc,
	}
	cursor.PromotedPolicies[pid] = pol
	state.PromotedPolicies[pid] = pol
	state.UpdatedAt = nowRFC3339

	if err := saveStreamInterpreterCursor(projectRoot, cursor); err != nil {
		return nil, err
	}
	if err := saveStreamRecommendationsState(projectRoot, state); err != nil {
		return nil, err
	}
	return &pol, nil
}

// LoadStreamInterpreterCursor loads the persisted cursor state or returns a fresh cursor.
func LoadStreamInterpreterCursor(projectRoot, consumerID string) (*StreamInterpreterCursor, error) {
	if err := strutil.ErrorOnBlank(projectRoot, "stream interpreter: projectRoot cannot be blank"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(consumerID) == "" {
		consumerID = defaultStreamConsumerID
	}

	cursor := &StreamInterpreterCursor{
		Schema:           StreamInterpreterCursorSchema,
		ConsumerID:       consumerID,
		PatternStats:     map[string]*PatternCounter{},
		PromotedPolicies: map[string]PromotedPolicy{},
	}

	cursorPath := StreamInterpreterCursorPath(projectRoot)
	info, err := fileutil.Lstat(cursorPath)
	if err != nil {
		if os.IsNotExist(err) {
			return cursor, nil
		}
		return nil, fmt.Errorf("stream interpreter: stat cursor: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("stream interpreter: refusing non-regular cursor file %s", cursorPath)
	}

	raw, err := fileutil.ReadFile(cursorPath)
	if err != nil {
		return nil, fmt.Errorf("stream interpreter: read cursor: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return cursor, nil
	}
	if err := json.Unmarshal(raw, cursor); err != nil {
		return nil, fmt.Errorf("stream interpreter: decode cursor: %w", err)
	}
	if cursor.Schema == "" {
		cursor.Schema = StreamInterpreterCursorSchema
	}
	if strings.TrimSpace(cursor.ConsumerID) == "" {
		cursor.ConsumerID = consumerID
	}
	if cursor.PatternStats == nil {
		cursor.PatternStats = map[string]*PatternCounter{}
	}
	if cursor.PromotedPolicies == nil {
		cursor.PromotedPolicies = map[string]PromotedPolicy{}
	}
	return cursor, nil
}

// LoadStreamRecommendationsState loads the persisted advisory file, returning (nil, nil) if absent.
func LoadStreamRecommendationsState(projectRoot string) (*StreamRecommendationsState, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	recPath := StreamRecommendationsPath(projectRoot)
	info, err := fileutil.Lstat(recPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("stream interpreter: stat recommendations: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("stream interpreter: refusing non-regular recommendations file %s", recPath)
	}
	raw, err := fileutil.ReadFile(recPath)
	if err != nil {
		return nil, fmt.Errorf("stream interpreter: read recommendations: %w", err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	var state StreamRecommendationsState
	if err := json.Unmarshal([]byte(trimmed), &state); err != nil {
		return nil, fmt.Errorf("stream interpreter: decode recommendations: %w", err)
	}
	if state.Schema == "" {
		state.Schema = StreamRecommendationsSchema
	}
	if state.PromotedPolicies == nil {
		state.PromotedPolicies = map[string]PromotedPolicy{}
	}
	return &state, nil
}

// LoadActiveStreamRecommendations returns active (not yet policy-covered) recommendations
// safely for non-blocking whats-next advisory projection. Absent or malformed files return nil.
func LoadActiveStreamRecommendations(projectRoot string) []StreamRecommendation {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	state, err := LoadStreamRecommendationsState(projectRoot)
	if err != nil || state == nil {
		return nil
	}
	return filterActiveRecommendations(state.Recommendations)
}

func (r StreamRecommendation) EvidenceSeqsLast() int64 {
	if len(r.EvidenceSeqs) == 0 {
		return 0
	}
	return r.EvidenceSeqs[len(r.EvidenceSeqs)-1]
}

type incrementalReadResult struct {
	Events       []StreamEventRecord
	SkippedBySeq int
	NextOffset   int64
	BudgetCapped bool
}

// streamOffsetMatchesCursor checks that lastOffset is on a line boundary and that
// the line ending there is the record identified by lastSeq. Compaction rewrites
// the stream and can leave a stale offset inside a different record.
func streamOffsetMatchesCursor(f *fileutil.File, lastOffset, lastSeq int64) bool {
	var prev [1]byte
	if _, err := f.ReadAt(prev[:], lastOffset-1); err != nil || prev[0] != '\n' {
		return false
	}
	if lastSeq <= 0 {
		return true
	}
	buf, ok := fileutil.ReadPrecedingLine(f, lastOffset)
	if !ok {
		return false
	}
	var ev StreamEventRecord
	if err := json.Unmarshal(bytes.TrimSpace(buf), &ev); err != nil || ev.Seq <= 0 {
		return true
	}
	return ev.Seq == lastSeq
}

func readIncrementalStreamEvents(
	ctx context.Context,
	eventsPath string,
	fileSize int64,
	lastSeq int64,
	lastOffset int64,
	maxEvents int,
) (res *incrementalReadResult, err error) {
	f, err := fileutil.OpenFile(eventsPath, fileutil.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("stream interpreter: open events stream: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("stream interpreter: close events stream: %w", cerr)
		}
	}()

	startOffset, err := seekIncrementalStreamStart(f, fileSize, lastOffset, lastSeq)
	if err != nil {
		return nil, err
	}

	res = &incrementalReadResult{NextOffset: startOffset}
	reader := bufio.NewReaderSize(f, maxStreamEventLineBytes)
	curOffset := startOffset

	for {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
		}
		if len(res.Events) >= maxEvents {
			if curOffset < fileSize {
				res.BudgetCapped = true
			}
			break
		}

		lineBytes, readErr := reader.ReadBytes('\n')
		if len(lineBytes) > 0 && processIncrementalStreamLine(lineBytes, readErr, lastSeq, &curOffset, res) {
			break
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("stream interpreter: read events stream: %w", readErr)
		}
	}

	return res, nil
}

func seekIncrementalStreamStart(f *os.File, fileSize, lastOffset, lastSeq int64) (int64, error) {
	if lastOffset <= 0 || fileSize < lastOffset || !streamOffsetMatchesCursor(f, lastOffset, lastSeq) {
		return 0, nil
	}
	if _, serr := f.Seek(lastOffset, io.SeekStart); serr == nil {
		return lastOffset, nil
	}
	if _, rerr := f.Seek(0, io.SeekStart); rerr != nil {
		return 0, fmt.Errorf("stream interpreter: rewind events stream: %w", rerr)
	}
	return 0, nil
}

func processIncrementalStreamLine(
	lineBytes []byte,
	readErr error,
	lastSeq int64,
	curOffset *int64,
	res *incrementalReadResult,
) bool {
	isEOF := errors.Is(readErr, io.EOF)
	if len(lineBytes) > maxStreamEventLineBytes {
		*curOffset += int64(len(lineBytes))
		res.NextOffset = *curOffset
		return isEOF
	}

	trimmed := strings.TrimSpace(string(lineBytes))
	hasNewline := lineBytes[len(lineBytes)-1] == '\n'
	if trimmed == "" {
		*curOffset += int64(len(lineBytes))
		res.NextOffset = *curOffset
		return isEOF
	}

	var ev StreamEventRecord
	if unmarshalErr := json.Unmarshal([]byte(trimmed), &ev); unmarshalErr != nil {
		// Do not advance past a trailing partial line without newline.
		if isEOF && !hasNewline {
			return true
		}
		*curOffset += int64(len(lineBytes))
		res.NextOffset = *curOffset
		return isEOF
	}

	*curOffset += int64(len(lineBytes))
	res.NextOffset = *curOffset

	if ev.Seq <= 0 {
		return isEOF
	}
	if ev.Seq <= lastSeq {
		res.SkippedBySeq++
		return isEOF
	}
	res.Events = append(res.Events, normalizeStreamEventRecord(ev))
	return false
}

func saveStreamInterpreterCursor(projectRoot string, cursor *StreamInterpreterCursor) error {
	return writeStreamStateJSON(projectRoot, StreamInterpreterCursorPath(projectRoot), "cursor", cursor)
}

func saveStreamRecommendationsState(projectRoot string, state *StreamRecommendationsState) error {
	return writeStreamStateJSON(projectRoot, StreamRecommendationsPath(projectRoot), "recommendations", state)
}

func writeStreamStateJSON(projectRoot, target, label string, payload any) error {
	stateDir := paths.StateDirPath(projectRoot)
	if err := fileutil.EnsureDir(stateDir); err != nil {
		return fmt.Errorf("stream interpreter: ensure state dir: %w", err)
	}
	if info, lerr := fileutil.Lstat(target); lerr == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("stream interpreter: refusing non-regular %s target %s", label, target)
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("stream interpreter: marshal %s: %w", label, err)
	}
	if err := fileutil.WriteFileAtomic(target, append(raw, '\n'), paths.FilePerm600); err != nil {
		return fmt.Errorf("stream interpreter: write %s: %w", label, err)
	}
	return nil
}

// --- Built-in Struggle Detectors ---

type barePromoteLoopDetector struct{}

func (barePromoteLoopDetector) PatternID() string { return PatternBarePromoteLoop }

func (barePromoteLoopDetector) Detect(ev StreamEventRecord, counter *PatternCounter) *DetectorMatch {
	joined := strings.ToLower(strings.TrimSpace(ev.Command + " " + ev.Args + " " + ev.ToolName))
	if !strings.Contains(joined, "promote") {
		return nil
	}
	if !strings.Contains(joined, "object promote") && !strings.Contains(strings.ToLower(ev.Command), "promote") {
		return nil
	}
	if hasExplicitToFlag(joined) {
		return nil
	}
	target := extractTargetObjectID(ev)
	if target == "" {
		target = "<id>"
	}
	promoteCmd := paths.CLIInvocation("object promote " + target + " --to <status>")
	reqCmd := paths.CLIInvocation("object requirements " + target)
	return &DetectorMatch{
		RecommendedCommand: promoteCmd,
		Why: fmt.Sprintf(
			"Detected %d bare promote calls without --to <status> (seqs %s); explicit --to prevents unintended multi-hop transitions. Inspect preconditions with %s.",
			counter.Occurrences,
			formatEvidenceSeqPreview(counter.EvidenceSeqs),
			reqCmd,
		),
		TargetID:  target,
		Threshold: DefaultStruggleDetectionThreshold,
	}
}

type repeatedTimeoutRetryDetector struct{}

func (repeatedTimeoutRetryDetector) PatternID() string { return PatternRepeatedTimeoutRetry }

func (repeatedTimeoutRetryDetector) Detect(ev StreamEventRecord, counter *PatternCounter) *DetectorMatch {
	if !isTimeoutEvent(ev) {
		return nil
	}
	return &DetectorMatch{
		RecommendedCommand: paths.RewriteCanonicalCLIInvocations("Inspect config/command_timeouts.yaml or re-run with an explicit --timeout budget"),
		Why: fmt.Sprintf(
			"Detected %d timeout failures (seqs %s); repeating the same command without tuning config/command_timeouts.yaml or --timeout is unlikely to converge.",
			counter.Occurrences,
			formatEvidenceSeqPreview(counter.EvidenceSeqs),
		),
		TargetID:  extractTargetObjectID(ev),
		Threshold: DefaultStruggleDetectionThreshold,
	}
}

type lifecycleGuardBlindRetryDetector struct{}

func (lifecycleGuardBlindRetryDetector) PatternID() string { return PatternLifecycleGuardBlindLoop }

func (lifecycleGuardBlindRetryDetector) Detect(ev StreamEventRecord, counter *PatternCounter) *DetectorMatch {
	cmdCombined := strings.ToLower(ev.Command + " " + ev.Args)
	if strings.Contains(cmdCombined, "object requirements") {
		return nil
	}
	if !isLifecycleGuardRejection(ev) {
		return nil
	}
	target := extractTargetObjectID(ev)
	if target == "" {
		target = "<id>"
	}
	reqCmd := paths.CLIInvocation("object requirements " + target)
	return &DetectorMatch{
		RecommendedCommand: reqCmd,
		Why: fmt.Sprintf(
			"Detected %d lifecycle/precondition guard rejections (seqs %s) without checking required fields or status transitions first.",
			counter.Occurrences,
			formatEvidenceSeqPreview(counter.EvidenceSeqs),
		),
		TargetID:  target,
		Threshold: DefaultStruggleDetectionThreshold,
	}
}

type repeatedCommandFailureDetector struct{}

func (repeatedCommandFailureDetector) PatternID() string { return PatternRepeatedCommandFailure }

func (repeatedCommandFailureDetector) Detect(ev StreamEventRecord, counter *PatternCounter) *DetectorMatch {
	if !isGeneralCommandFailure(ev) || isTimeoutEvent(ev) || isLifecycleGuardRejection(ev) {
		return nil
	}
	checkCmd := paths.CLIInvocation("system check")
	hook := normalizedStreamHook(ev)
	why := fmt.Sprintf(
		"Detected %d repeated command failures (seqs %s); prefer --dry-run or %s before issuing another retry.",
		counter.Occurrences,
		formatEvidenceSeqPreview(counter.EvidenceSeqs),
		checkCmd,
	)
	if hook != "" {
		why = fmt.Sprintf(
			"Detected %d repeated command failures on hook %q (seqs %s); prefer --dry-run or %s before issuing another retry.",
			counter.Occurrences,
			hook,
			formatEvidenceSeqPreview(counter.EvidenceSeqs),
			checkCmd,
		)
	}
	return &DetectorMatch{
		RecommendedCommand: paths.RewriteCanonicalCLIInvocations("Re-run with --dry-run or --format json diagnostics before retrying mutations"),
		Why:                why,
		TargetID:           extractTargetObjectID(ev),
		Threshold:          DefaultStruggleDetectionThreshold,
	}
}

func normalizedStreamHook(ev StreamEventRecord) string {
	hook := strings.TrimSpace(ev.HookPhase)
	if hook == "" {
		hook = strings.TrimSpace(ev.Hook)
	}
	return strings.ToLower(hook)
}

func isLifecycleHook(hook string) bool {
	switch strings.ToLower(strings.TrimSpace(hook)) {
	case StreamHookContinuation,
		StreamHookSessionStart,
		StreamHookPreEdit,
		"session_end",
		"stop",
		"pre_subagent",
		"pre_compact",
		"context_refresh":
		return true
	default:
		return false
	}
}

func isPreCommandHook(hook string) bool {
	return strings.ToLower(strings.TrimSpace(hook)) == StreamHookPreCommand
}

func isFailureStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "error", "failed", "errored", "failure":
		return true
	default:
		return false
	}
}

func isFailureOrRejectionDecision(decision string) bool {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "error", "failed", "failure", "deny", "block", "blocked", "reject", "rejected":
		return true
	default:
		return false
	}
}

func isPolicyDecisionOnly(ev StreamEventRecord) bool {
	switch strings.ToLower(strings.TrimSpace(ev.Decision)) {
	case "deny", "block", "blocked", "reject", "rejected":
		errTrim := strings.TrimSpace(ev.Error)
		return errTrim == "" || errTrim == strings.TrimSpace(ev.Reason)
	default:
		return false
	}
}

func hasExplicitToFlag(lowerCmd string) bool {
	return strings.Contains(lowerCmd, "--to ") ||
		strings.Contains(lowerCmd, "--to=") ||
		strings.HasSuffix(strings.TrimSpace(lowerCmd), "--to")
}

func isTimeoutEvent(ev StreamEventRecord) bool {
	if isLifecycleHook(normalizedStreamHook(ev)) {
		return false
	}
	if ev.ExitCode == 124 {
		return true
	}
	status := strings.ToLower(strings.TrimSpace(ev.Status))
	if status == "timeout" || status == "timed_out" {
		return true
	}
	errText := ev.Error + " " + ev.Decision
	if isFailureOrRejectionDecision(ev.Decision) {
		errText += " " + ev.Reason
	}
	errLower := strings.ToLower(errText)
	return strings.Contains(errLower, "timeout") ||
		strings.Contains(errLower, "timed out") ||
		strings.Contains(errLower, "deadline exceeded")
}

func isLifecycleGuardRejection(ev StreamEventRecord) bool {
	if isLifecycleHook(normalizedStreamHook(ev)) {
		return false
	}
	errText := ev.Error + " " + ev.Decision + " " + ev.Status
	if isFailureOrRejectionDecision(ev.Decision) {
		errText += " " + ev.Reason
	}
	errLower := strings.ToLower(errText)
	if strings.TrimSpace(errLower) == "" {
		return false
	}
	guardTokens := []string{
		"lifecycle",
		"precondition",
		"invalid transition",
		"transition not allowed",
		"cannot promote",
		"guard",
		"missing required",
	}
	for _, tok := range guardTokens {
		if strings.Contains(errLower, tok) {
			return true
		}
	}
	return false
}

func isGeneralCommandFailure(ev StreamEventRecord) bool {
	hook := normalizedStreamHook(ev)
	if isLifecycleHook(hook) {
		return false
	}
	if ev.ExitCode != 0 || isFailureStatus(ev.Status) {
		return true
	}
	if isPreCommandHook(hook) || isPolicyDecisionOnly(ev) {
		return false
	}
	return strings.TrimSpace(ev.Error) != ""
}

func extractTargetObjectID(ev StreamEventRecord) string {
	for _, cand := range []string{ev.TargetID, ev.ObjectID} {
		if m := kernelObjectIDTokenRegex.FindString(cand); m != "" {
			return m
		}
	}
	for _, cand := range []string{ev.Command, ev.Args} {
		if m := kernelObjectIDTokenRegex.FindString(cand); m != "" {
			return m
		}
	}
	return ""
}

func sanitizeRecommendationText(raw string) string {
	if raw == "" {
		return ""
	}
	out := raw
	for _, secret := range secretpatterns.Detect(out) {
		out = strings.ReplaceAll(out, secret, secretpatterns.Redact(secret))
	}
	return out
}

func formatEvidenceSeqPreview(seqs []int64) string {
	if len(seqs) == 0 {
		return "none"
	}
	start := 0
	if len(seqs) > maxPreviewEvidenceSeqCount {
		start = len(seqs) - maxPreviewEvidenceSeqCount
	}
	parts := make([]string, 0, len(seqs)-start)
	for _, s := range seqs[start:] {
		parts = append(parts, strconv.FormatInt(s, 10))
	}
	return strings.Join(parts, ",")
}

func defaultPromotedPolicyID(patternID string) string {
	norm := strings.ToUpper(strings.TrimSpace(patternID))
	norm = strings.NewReplacer("-", "_", " ", "_").Replace(norm)
	if norm == "" {
		norm = "STREAM_PATTERN"
	}
	return "POL-STREAM-" + norm
}

func appendCappedSeq(seqs []int64, seq int64, capLimit int) []int64 {
	if len(seqs) > 0 && seqs[len(seqs)-1] == seq {
		return seqs
	}
	out := append(seqs, seq)
	if capLimit > 0 && len(out) > capLimit {
		out = append([]int64(nil), out[len(out)-capLimit:]...)
	}
	return out
}

func clonePatternCounter(c *PatternCounter) *PatternCounter {
	if c == nil {
		return &PatternCounter{}
	}
	cp := *c
	if len(c.EvidenceSeqs) > 0 {
		cp.EvidenceSeqs = append([]int64(nil), c.EvidenceSeqs...)
	}
	return &cp
}

func clonePromotedPolicies(in map[string]PromotedPolicy) map[string]PromotedPolicy {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]PromotedPolicy, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneRecommendations(in []StreamRecommendation) []StreamRecommendation {
	if len(in) == 0 {
		return nil
	}
	out := make([]StreamRecommendation, len(in))
	for i, rec := range in {
		out[i] = rec
		if len(rec.EvidenceSeqs) > 0 {
			out[i].EvidenceSeqs = append([]int64(nil), rec.EvidenceSeqs...)
		}
	}
	return out
}

func indexRecommendationsByPattern(recs []StreamRecommendation) map[string]StreamRecommendation {
	out := make(map[string]StreamRecommendation, len(recs))
	for _, r := range recs {
		if r.PatternID != "" {
			out[r.PatternID] = r
		}
	}
	return out
}

func flattenSortedRecommendations(byPattern map[string]StreamRecommendation, promoted map[string]PromotedPolicy) []StreamRecommendation {
	if len(byPattern) == 0 {
		return []StreamRecommendation{}
	}
	keys := make([]string, 0, len(byPattern))
	for k := range byPattern {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]StreamRecommendation, 0, len(keys))
	for _, k := range keys {
		rec := byPattern[k]
		if pol, ok := promoted[k]; ok {
			rec.PolicyCovered = true
			if rec.PolicyID == "" {
				rec.PolicyID = pol.PolicyID
			}
		}
		out = append(out, rec)
	}
	return out
}

func filterActiveRecommendations(recs []StreamRecommendation) []StreamRecommendation {
	var active []StreamRecommendation
	for _, rec := range recs {
		if !rec.PolicyCovered {
			cp := rec
			if len(rec.EvidenceSeqs) > 0 {
				cp.EvidenceSeqs = append([]int64(nil), rec.EvidenceSeqs...)
			}
			active = append(active, cp)
		}
	}
	return active
}
