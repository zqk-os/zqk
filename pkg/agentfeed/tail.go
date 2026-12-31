package agentfeed

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultTailLimit is the number of events returned when no limit is requested.
	DefaultTailLimit = 20
	// MaxTailLimit hard-caps the number of events a single tail call may return.
	MaxTailLimit = 500
	// DefaultTailLookback is the lookback window applied when none is requested.
	DefaultTailLookback = 24 * time.Hour
	// MaxTailLookback hard-caps the lookback window a single tail call may request (30 days).
	MaxTailLookback = 30 * 24 * time.Hour
	// TailMessageMaxRunes bounds the message body carried on each tail event.
	TailMessageMaxRunes = 240
)

// ErrTailFilter marks invalid tail filter input (limit, lookback, event types).
var ErrTailFilter = errors.New("invalid feed tail filter")

// TailFilter bounds and filters a tail over the agent chat channel JSONL.
type TailFilter struct {
	// Limit is the maximum number of events returned (1..MaxTailLimit); 0 selects DefaultTailLimit.
	Limit int
	// Since is the lookback window measured from Now (>0, <=MaxTailLookback); 0 selects DefaultTailLookback.
	Since time.Duration
	// EventTypes restricts results to these event types (empty = all). Values are case-insensitive.
	EventTypes []string
	// AgentID restricts results to events sent by this seat (empty = any).
	AgentID string
	// ToAgentID restricts results to events addressed to this seat (empty = any).
	ToAgentID string
	// Now overrides the clock used to compute the lookback cutoff (zero = time.Now).
	Now time.Time
}

// TailEvent is a bounded, redaction-safe projection of one agent_feed event.
type TailEvent struct {
	EventID    string `json:"event_id,omitempty" yaml:"event_id,omitempty"`
	Timestamp  string `json:"timestamp,omitempty" yaml:"timestamp,omitempty"`
	EventType  string `json:"event_type,omitempty" yaml:"event_type,omitempty"`
	AgentID    string `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	ToAgentID  string `json:"to_agent_id,omitempty" yaml:"to_agent_id,omitempty"`
	InReplyTo  string `json:"in_reply_to,omitempty" yaml:"in_reply_to,omitempty"`
	PersonaRef string `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	Message    string `json:"message,omitempty" yaml:"message,omitempty"`
}

// TailResult is the outcome of a bounded feed tail.
type TailResult struct {
	FeedPath     string
	FeedExists   bool
	Cutoff       time.Time
	Limit        int
	Scanned      int // well-formed events read from the feed
	Matched      int // events inside the window that passed every filter
	CorruptLines int // lines skipped because they were not valid JSON objects
	OversizeLine int // lines skipped because they exceeded MaxCorrespondenceLineSize
	Untimed      int // events skipped because their timestamp could not be parsed
	Events       []TailEvent
}

// Truncated reports whether more events matched than were returned.
func (r TailResult) Truncated() bool { return r.Matched > len(r.Events) }

// KnownFeedEventTypes lists the event types the feed writers emit, sorted.
func KnownFeedEventTypes() []string {
	types := []string{
		FeedEventTypeSteering, FeedEventTypeChat, FeedEventTypeMeshStatus,
		FeedEventTypeKernelAck, FeedEventTypePeerAck, FeedEventTypeDeliveryReceipt,
		FeedEventTypeScanTests, FeedEventTypeCheckpoint, FeedEventTypePromote,
		FeedEventTypeWake, FeedEventTypeNodeHop, FeedEventTypeAwaitExpired,
		FeedEventTypeCommandAudit, FeedEventTypeApprovalDecision, FeedEventTypeWaitCleared,
	}
	sort.Strings(types)
	return types
}

// Normalize applies defaults and validates the filter, failing closed on out-of-range input.
func (f TailFilter) Normalize() (TailFilter, error) {
	out := f
	if out.Limit == 0 {
		out.Limit = DefaultTailLimit
	}
	if out.Limit < 1 || out.Limit > MaxTailLimit {
		return out, errfmt.Errorf("%w: limit %d out of range (1..%d)", ErrTailFilter, f.Limit, MaxTailLimit)
	}
	if out.Since == 0 {
		out.Since = DefaultTailLookback
	}
	if out.Since < 0 || out.Since > MaxTailLookback {
		return out, errfmt.Errorf("%w: since %s out of range (>0..%s)", ErrTailFilter, f.Since, MaxTailLookback)
	}

	known := map[string]struct{}{}
	for _, t := range KnownFeedEventTypes() {
		known[t] = struct{}{}
	}
	seen := map[string]struct{}{}
	types := make([]string, 0, len(f.EventTypes))
	for _, raw := range f.EventTypes {
		for _, part := range strings.Split(raw, ",") {
			t := strings.ToLower(strings.TrimSpace(part))
			if t == "" {
				continue
			}
			if _, ok := known[t]; !ok {
				return out, errfmt.Errorf("%w: unknown event type %q (known: %s)", ErrTailFilter, t, strings.Join(KnownFeedEventTypes(), ", "))
			}
			if _, dup := seen[t]; dup {
				continue
			}
			seen[t] = struct{}{}
			types = append(types, t)
		}
	}
	out.EventTypes = types
	out.AgentID = strings.TrimSpace(f.AgentID)
	out.ToAgentID = strings.TrimSpace(f.ToAgentID)
	if out.Now.IsZero() {
		out.Now = time.Now()
	}
	out.Now = out.Now.UTC()
	return out, nil
}

// TailEvents streams the agent chat channel JSONL and returns the most recent events that fall
// inside the lookback window and pass the filters (oldest first). Memory is bounded by the limit;
// a missing feed file yields an empty result rather than an error.
func TailEvents(projectRoot string, filter TailFilter) (TailResult, error) {
	f, err := filter.Normalize()
	if err != nil {
		return TailResult{}, err
	}
	res := TailResult{Limit: f.Limit, Cutoff: f.Now.Add(-f.Since), Events: []TailEvent{}}

	root, err := resolveTailRoot(projectRoot)
	if err != nil {
		return res, err
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	if err != nil {
		return res, errfmt.Errorf("read agent chat channel config: %w", err)
	}
	res.FeedPath = datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)

	typeSet := map[string]struct{}{}
	for _, t := range f.EventTypes {
		typeSet[t] = struct{}{}
	}

	ring := make([]TailEvent, 0, f.Limit)
	next := 0 // overwrite position once the ring is full
	err = fileutil.WithOpenFile(res.FeedPath, func(file *os.File) error {
		res.FeedExists = true
		return scanBoundedLines(file, MaxCorrespondenceLineSize, func(line []byte, oversize bool) {
			if oversize {
				res.OversizeLine++
				return
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				return
			}
			var ev map[string]any
			if jerr := json.Unmarshal(line, &ev); jerr != nil || ev == nil {
				res.CorruptLines++
				return
			}
			res.Scanned++
			te, ok := projectTailEvent(ev, f, typeSet, res.Cutoff, &res)
			if !ok {
				return
			}
			res.Matched++
			if len(ring) < f.Limit {
				ring = append(ring, te)
				return
			}
			ring[next] = te
			next = (next + 1) % f.Limit
		})
	})
	if err != nil {
		if fileutil.IsNotExist(err) {
			res.FeedExists = false
			return res, nil
		}
		return res, errfmt.Newf("read agent feed %s", res.FeedPath).Wrap(err)
	}

	// Unroll the ring into chronological (file) order.
	if len(ring) == f.Limit && next != 0 {
		ordered := make([]TailEvent, 0, f.Limit)
		ordered = append(ordered, ring[next:]...)
		ordered = append(ordered, ring[:next]...)
		ring = ordered
	}
	res.Events = ring
	return res, nil
}

func projectTailEvent(ev map[string]any, f TailFilter, typeSet map[string]struct{}, cutoff time.Time, res *TailResult) (TailEvent, bool) {
	et := eventTypeOf(ev)
	if len(typeSet) > 0 {
		if _, ok := typeSet[et]; !ok {
			return TailEvent{}, false
		}
	}
	te, ok, untimed := projectMatchedTailEvent(ev, et, f.AgentID, f.ToAgentID, cutoff, true)
	if untimed {
		res.Untimed++
	}
	return te, ok
}

func projectMatchedTailEvent(
	ev map[string]any,
	eventType, agentID, toAgentID string,
	cutoff time.Time,
	enforceCutoff bool,
) (TailEvent, bool, bool) {
	from := objects.StringField(ev, JSONFieldAgentID)
	to := objects.StringField(ev, JSONFieldToAgentID)
	if agentID != "" && from != agentID {
		return TailEvent{}, false, false
	}
	if toAgentID != "" && to != toAgentID {
		return TailEvent{}, false, false
	}
	ts := objects.StringField(ev, JSONFieldTimestamp)
	parsed, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(ts))
	if perr != nil {
		return TailEvent{}, false, true
	}
	if enforceCutoff && parsed.Before(cutoff) {
		return TailEvent{}, false, false
	}
	return TailEvent{
		EventID:    objects.StringField(ev, JSONFieldEventID),
		Timestamp:  ts,
		EventType:  eventType,
		AgentID:    from,
		ToAgentID:  to,
		InReplyTo:  objects.StringField(ev, JSONFieldInReplyTo),
		PersonaRef: objects.StringField(ev, objects.FieldKeyPersonaRef),
		Message:    feedSummaryTruncation.Apply(objects.StringField(ev, JSONFieldMessage), TailMessageMaxRunes),
	}, true, false
}

// resolveTailRoot mirrors LoadCorrespondence: agent worktrees must bond to a seated project root.
func resolveTailRoot(projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is required")
	}
	if paths.IsAgentWorktreePath(projectRoot) {
		if seated := paths.LoadBrandSettingsProjectRoot(projectRoot); seated != "" && !paths.IsAgentWorktreePath(seated) {
			return seated, nil
		}
		return "", errfmt.Errorf("refusing to tail feed from unbonded agent worktree: %s", projectRoot)
	}
	return projectRoot, nil
}

// scanBoundedLines invokes fn for each newline-delimited line. Lines longer than maxLine are
// discarded (without buffering them) and reported with oversize=true.
func scanBoundedLines(r io.Reader, maxLine int, fn func(line []byte, oversize bool)) error {
	br := bufio.NewReaderSize(r, DefaultCorrespondenceScanBufferSize)
	var acc []byte
	discarding := false
	for {
		chunk, err := br.ReadSlice('\n')
		switch {
		case err == nil || errors.Is(err, bufio.ErrBufferFull) || errors.Is(err, io.EOF):
			complete := err == nil
			if !discarding {
				if len(acc)+len(chunk) > maxLine {
					discarding = true
					acc = acc[:0]
				} else {
					acc = append(acc, chunk...)
				}
			}
			if complete || errors.Is(err, io.EOF) {
				if discarding {
					fn(nil, true)
				} else if len(acc) > 0 {
					fn(acc, false)
				}
				acc = acc[:0]
				discarding = false
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
		default:
			return err
		}
	}
}
