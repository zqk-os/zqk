package httpapi

import (
	"bytes"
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
	defaultStreamLimit             = 50
	maxStreamLimit                 = 500
	defaultStreamPollInterval      = 250 * time.Millisecond
	defaultStreamKeepaliveInterval = 15 * time.Second
	defaultSSEEventName            = "feed_event"
)

type parsedFeedLine struct {
	EventID   string
	EventType string
	RawJSON   []byte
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
			return "", errfmt.Errorf("refusing to stream feed from unbonded agent worktree: %s", root)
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

	limit := defaultStreamLimit
	limitProvided := false
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "limit must be a non-negative integer")
			return
		}
		if n > maxStreamLimit {
			n = maxStreamLimit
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

	initialLines, offset := readInitialFeedLines(eventPath)
	backlog := selectBacklogLines(initialLines, since, limit, limitProvided)
	for _, item := range backlog {
		if err := writeSSEEvent(w, item); err != nil {
			return
		}
	}
	if len(backlog) > 0 {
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

func readInitialFeedLines(path string) ([]parsedFeedLine, int64) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, 0
	}
	lines, consumed := parseCompleteFeedLines(data)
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
	lines, consumed := parseCompleteFeedLines(delta)
	return lines, offset + consumed
}

// parseCompleteFeedLines parses complete newline-terminated JSONL rows from data
// and returns the parsed events alongside the exact byte count consumed.
func parseCompleteFeedLines(data []byte) ([]parsedFeedLine, int64) {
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
		consumed += int64(idx + 1)
		rem = rem[idx+1:]
		if len(rawLine) == 0 {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal(rawLine, &ev); err != nil {
			continue
		}
		compact, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		out = append(out, parsedFeedLine{
			EventID:   sanitizeSSEField(objects.StringField(ev, agentfeed.JSONFieldEventID)),
			EventType: sanitizeSSEField(objects.StringField(ev, objects.FieldKeyEventType)),
			RawJSON:   compact,
		})
	}
	return out, consumed
}

func selectBacklogLines(lines []parsedFeedLine, since string, limit int, limitProvided bool) []parsedFeedLine {
	if len(lines) == 0 {
		return nil
	}
	if since != "" {
		found := -1
		for i, item := range lines {
			if item.EventID == since {
				found = i
			}
		}
		if found < 0 {
			return nil
		}
		after := lines[found+1:]
		if len(after) == 0 {
			return nil
		}
		capLimit := maxStreamLimit
		if limitProvided {
			if limit == 0 {
				return nil
			}
			capLimit = limit
		}
		if len(after) > capLimit {
			return after[len(after)-capLimit:]
		}
		return after
	}
	if limit == 0 {
		return nil
	}
	if len(lines) > limit {
		return lines[len(lines)-limit:]
	}
	return lines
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
