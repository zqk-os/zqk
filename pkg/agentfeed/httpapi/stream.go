package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/httpheaders"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// StreamReplayDefaultLimit is how many of the newest events GET /v1/feed/stream
	// replays when the client sends no resume cursor (since / Last-Event-ID).
	StreamReplayDefaultLimit = 50
	// StreamReplayMaxLimit caps ?limit and bounds replay after a resume cursor;
	// older events are reported through a gap frame instead of being replayed.
	StreamReplayMaxLimit = 500

	defaultStreamPollInterval      = 250 * time.Millisecond
	defaultStreamKeepaliveInterval = 15 * time.Second
	defaultSSEEventName            = "feed_event"
	sseGapEventName                = "gap"

	gapReasonUnknownID      = "unknown_event_id"
	gapReasonWindowExceeded = "replay_window_exceeded"

	// syntheticEventIDPrefix marks SSE ids derived from a row's byte offset and
	// content hash, used for rows written without an event_id (kernel_change).
	syntheticEventIDPrefix    = "FLN-"
	syntheticEventIDHashBytes = 6
)

type parsedFeedLine struct {
	EventID     string
	EventType   string
	AgentID     string
	ToAgentID   string
	FromAgentID string
	RawJSON     []byte
}

// streamGap is the payload of the SSE gap frame sent when a resume cursor
// cannot be served in full.
type streamGap struct {
	EventType        string `json:"event_type"`
	Reason           string `json:"reason"`
	RequestedID      string `json:"requested_id"`
	OldestServableID string `json:"oldest_servable_id,omitempty"`
	Skipped          int    `json:"skipped,omitempty"`
	ReplayLimit      int    `json:"replay_limit"`
	Message          string `json:"message"`
}

func (s *Server) streamPollInterval() time.Duration {
	if s.cfg.StreamPollInterval > 0 {
		return s.cfg.StreamPollInterval
	}
	return defaultStreamPollInterval
}

func (s *Server) streamKeepaliveInterval() time.Duration {
	if s.cfg.StreamKeepaliveInterval > 0 {
		return s.cfg.StreamKeepaliveInterval
	}
	return defaultStreamKeepaliveInterval
}

func (s *Server) resolveFeedEventsPath() (string, error) {
	root := strings.TrimSpace(s.cfg.ProjectRoot)
	if paths.IsAgentWorktreePath(root) {
		if seated := paths.LoadBrandSettingsProjectRoot(root); seated != "" && !paths.IsAgentWorktreePath(seated) {
			root = seated
		} else {
			return "", errfmt.Errorf("refusing to stream feed from unbonded agent worktree")
		}
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	if err != nil {
		return "", errfmt.Newf("read agent chat channel config").Wrap(err)
	}
	return datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg), nil
}

func (s *Server) handleFeedStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	q := r.URL.Query()
	since := strings.TrimSpace(q.Get("since"))
	if since == "" {
		since = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if err := validateSafeField("since", since); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	limit := StreamReplayDefaultLimit
	limitProvided := false
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "limit must be a non-negative integer")
			return
		}
		if n > StreamReplayMaxLimit {
			n = StreamReplayMaxLimit
		}
		limit = n
		limitProvided = true
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	eventPath, err := s.resolveFeedEventsPath()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	scopeAgentID := ""
	if id, ok := httpAuthIdentity(r); ok && !id.Privileged {
		scopeAgentID = strings.TrimSpace(id.AgentID)
	}

	// Clear per-request write deadline so long-lived SSE streams are not terminated
	// by http.Server.WriteTimeout while non-streaming routes retain timeout bounds.
	rc := http.NewResponseController(w)
	if deadlineErr := rc.SetWriteDeadline(time.Time{}); deadlineErr != nil {
		logging.LogSwallowedError(deadlineErr)
	}

	httpheaders.SetEventStreamHeaders(w.Header())
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	offset, wrote, err := writeStreamReplayScoped(w, eventPath, since, limit, limitProvided, scopeAgentID)
	if err != nil {
		return
	}
	if wrote {
		flusher.Flush()
	}

	pollTicker := time.NewTicker(s.streamPollInterval())
	defer pollTicker.Stop()
	keepaliveTicker := time.NewTicker(s.streamKeepaliveInterval())
	defer keepaliveTicker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-keepaliveTicker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-pollTicker.C:
			var added []parsedFeedLine
			added, offset = readFeedDelta(eventPath, offset)
			added = filterLinesForAgent(added, scopeAgentID)
			if len(added) == 0 {
				continue
			}
			for _, item := range added {
				if err := writeSSEEvent(w, item); err != nil {
					return
				}
			}
			flusher.Flush()
		}
	}
}

// writeStreamReplay writes the optional gap frame and the bounded replay, and
// returns the byte offset live tailing resumes from.
func writeStreamReplay(w io.Writer, eventPath, since string, limit int, limitProvided bool) (int64, bool, error) {
	return writeStreamReplayScoped(w, eventPath, since, limit, limitProvided, "")
}

func writeStreamReplayScoped(w io.Writer, eventPath, since string, limit int, limitProvided bool, scopeAgentID string) (int64, bool, error) {
	initialLines, offset := readInitialFeedLines(eventPath)
	scopedLines := filterLinesForAgent(initialLines, scopeAgentID)
	backlog, gap := selectBacklogLines(scopedLines, since, limit, limitProvided)
	wrote := false
	if gap != nil {
		if err := writeGapEvent(w, *gap); err != nil {
			return offset, wrote, err
		}
		wrote = true
	}
	for _, item := range backlog {
		if err := writeSSEEvent(w, item); err != nil {
			return offset, wrote, err
		}
		wrote = true
	}
	return offset, wrote, nil
}

func readInitialFeedLines(path string) ([]parsedFeedLine, int64) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, 0
	}
	lines, consumed := parseCompleteFeedLines(data, 0)
	return lines, consumed
}

func readFeedDelta(path string, offset int64) ([]parsedFeedLine, int64) {
	size, ok := fileutil.FileSize(path)
	if !ok {
		return nil, offset
	}
	if size < offset {
		// File was truncated or rotated; restart tailing from beginning.
		offset = 0
	}
	if size == offset {
		return nil, offset
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, offset
	}
	if int64(len(data)) < offset {
		offset = 0
	}
	delta := data[offset:]
	if len(delta) == 0 {
		return nil, offset
	}
	lines, consumed := parseCompleteFeedLines(delta, offset)
	return lines, offset + consumed
}

// parseCompleteFeedLines parses complete newline-terminated JSONL rows from data,
// which starts at byte offset base of the feed log, and returns the parsed events
// alongside the exact byte count consumed. Rows without an event_id get a
// synthetic id so every SSE frame carries a resumable cursor.
func parseCompleteFeedLines(data []byte, base int64) ([]parsedFeedLine, int64) {
	var out []parsedFeedLine
	var consumed int64
	rem := data
	for len(rem) > 0 {
		idx := bytes.IndexByte(rem, '\n')
		if idx < 0 {
			// Wait for writer to complete trailing newline before consuming.
			break
		}
		rawLine := bytes.TrimSpace(rem[:idx])
		lineOffset := base + consumed
		consumed += int64(idx + 1)
		rem = rem[idx+1:]
		if len(rawLine) == 0 {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal(rawLine, &ev); err != nil {
			continue
		}
		delete(ev, agentfeed.JSONFieldEventPath)
		delete(ev, "project_root")
		compact, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		eventID := sanitizeSSEField(objects.StringField(ev, agentfeed.JSONFieldEventID))
		if eventID == "" {
			eventID = syntheticEventID(lineOffset, rawLine)
		}
		out = append(out, parsedFeedLine{
			EventID:     eventID,
			EventType:   sanitizeSSEField(objects.StringField(ev, objects.FieldKeyEventType)),
			AgentID:     strings.TrimSpace(objects.StringField(ev, agentfeed.JSONFieldAgentID)),
			ToAgentID:   strings.TrimSpace(objects.StringField(ev, agentfeed.JSONFieldToAgentID)),
			FromAgentID: strings.TrimSpace(objects.StringField(ev, agentfeed.JSONFieldFromAgentID)),
			RawJSON:     compact,
		})
	}
	return out, consumed
}

func filterLinesForAgent(lines []parsedFeedLine, scopeAgentID string) []parsedFeedLine {
	scope := strings.TrimSpace(scopeAgentID)
	if scope == "" || len(lines) == 0 {
		return lines
	}
	out := make([]parsedFeedLine, 0, len(lines))
	for _, item := range lines {
		if strings.EqualFold(item.AgentID, scope) ||
			strings.EqualFold(item.ToAgentID, scope) ||
			strings.EqualFold(item.FromAgentID, scope) {
			out = append(out, item)
		}
	}
	return out
}

// syntheticEventID derives a stable SSE id for a feed row that has no event_id.
// The zero-padded offset keeps ids monotonic in log order; the content hash
// keeps an id from resolving to a different row after the log is rewritten.
func syntheticEventID(offset int64, rawLine []byte) string {
	sum := sha256.Sum256(rawLine)
	return fmt.Sprintf("%s%012d-%s", syntheticEventIDPrefix, offset, hex.EncodeToString(sum[:syntheticEventIDHashBytes]))
}

// selectBacklogLines returns the events to replay and, when a resume cursor
// cannot be served in full, the gap to report before them. Without a cursor
// the newest limit events replay. With a known cursor the events after it
// replay, bounded by limit (when provided) or StreamReplayMaxLimit. An unknown
// cursor replays the newest events within that same bound.
func selectBacklogLines(lines []parsedFeedLine, since string, limit int, limitProvided bool) ([]parsedFeedLine, *streamGap) {
	if since == "" {
		return newestLines(lines, limit), nil
	}
	replayLimit := StreamReplayMaxLimit
	if limitProvided {
		replayLimit = limit
	}
	found := -1
	for i, item := range lines {
		if item.EventID == since {
			found = i
		}
	}
	if found < 0 {
		window := newestLines(lines, replayLimit)
		return window, newStreamGap(gapReasonUnknownID, since, window, 0, replayLimit)
	}
	after := lines[found+1:]
	window := newestLines(after, replayLimit)
	if replayLimit == 0 || len(window) == len(after) {
		return window, nil
	}
	return window, newStreamGap(gapReasonWindowExceeded, since, window, len(after)-len(window), replayLimit)
}

func newestLines(lines []parsedFeedLine, n int) []parsedFeedLine {
	if n <= 0 || len(lines) == 0 {
		return nil
	}
	if len(lines) > n {
		return lines[len(lines)-n:]
	}
	return lines
}

func newStreamGap(reason, requestedID string, window []parsedFeedLine, skipped, replayLimit int) *streamGap {
	gap := &streamGap{
		EventType:   sseGapEventName,
		Reason:      reason,
		RequestedID: requestedID,
		Skipped:     skipped,
		ReplayLimit: replayLimit,
	}
	if len(window) > 0 {
		gap.OldestServableID = window[0].EventID
	}
	if reason == gapReasonUnknownID {
		gap.Message = fmt.Sprintf("resume cursor %s is not in the retained feed log; events after it may have been missed", requestedID)
	} else {
		gap.Message = fmt.Sprintf("%d events after resume cursor %s exceed the replay limit of %d and were skipped", skipped, requestedID, replayLimit)
	}
	return gap
}

// writeGapEvent writes the gap frame without an SSE id so the client's
// Last-Event-ID stays on its last real event.
func writeGapEvent(w io.Writer, gap streamGap) error {
	data, err := json.Marshal(gap)
	if err != nil {
		return errfmt.Newf("marshal stream gap").Wrap(err)
	}
	return writeSSEEvent(w, parsedFeedLine{EventType: sseGapEventName, RawJSON: data})
}

func sanitizeSSEField(v string) string {
	v = strings.TrimSpace(v)
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return v
}

func writeSSEEvent(w io.Writer, item parsedFeedLine) error {
	if item.EventID != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", item.EventID); err != nil {
			return err
		}
	}
	evName := item.EventType
	if evName == "" {
		evName = defaultSSEEventName
	}
	if _, err := fmt.Fprintf(w, "event: %s\n", evName); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", item.RawJSON); err != nil {
		return err
	}
	return nil
}
