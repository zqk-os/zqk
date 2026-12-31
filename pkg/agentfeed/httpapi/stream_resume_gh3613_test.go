package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type sseFrame struct {
	ID    string
	Event string
	Data  string
}

func newGH3613Server(t *testing.T, pollInterval time.Duration) (*Server, string) {
	t.Helper()
	root := setupFeedTestRoot(t, "AGF-gh3613")
	srv, err := New(Config{ProjectRoot: root, Token: "gh3613", AllowArbitraryAgentID: true, SkipMCPProbe: true, StreamPollInterval: pollInterval})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	eventPath, err := srv.resolveFeedEventsPath()
	if err != nil {
		t.Fatalf("resolveFeedEventsPath: %v", err)
	}
	return srv, eventPath
}

func afeRow(id string) string {
	return fmt.Sprintf(`{"event_id":%q,"event_type":"steering","agent_id":"coord","message":"steer %s"}`, id, id)
}

// kernelChangeRow mirrors the id-less row cascade_on_object_change.go appends.
func kernelChangeRow(n int) string {
	return fmt.Sprintf(`{"type":"kernel_change","kernel_name":"p","operation":"update","kind":"backlog_item","object_id":"BLI-%d","timestamp":"2026-12-27T00:00:00Z","message":"[KERNEL_CHANGE] BLI-%d"}`, n, n)
}

func writeGH3613Rows(t *testing.T, path string, rows ...string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(strings.Join(rows, "\n")+"\n")); err != nil {
		t.Fatalf("write rows: %v", err)
	}
}

func appendGH3613Row(t *testing.T, path, row string) {
	t.Helper()
	f, err := fileutil.OpenFile(path, fileutil.O_APPEND|fileutil.O_CREATE|fileutil.O_WRONLY, paths.FilePerm644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.Write([]byte(row + "\n")); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func parseSSEFrames(body string) []sseFrame {
	var out []sseFrame
	for _, block := range strings.Split(body, "\n\n") {
		var f sseFrame
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "id: "):
				f.ID = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				f.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				f.Data = strings.TrimPrefix(line, "data: ")
			}
		}
		if f.Event != "" {
			out = append(out, f)
		}
	}
	return out
}

// replayGH3613 runs the handler with an already-cancelled context so it writes
// the replay frames and returns before tailing live.
func replayGH3613(t *testing.T, srv *Server, query, lastEventID string) []sseFrame {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := newLoopbackRequest(http.MethodGet, pathFeedStream+query, nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer gh3613")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", rr.Code, rr.Body.String())
	}
	return parseSSEFrames(rr.Body.String())
}

func compactGH3613JSON(t *testing.T, row string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(row), &m); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal row: %v", err)
	}
	return string(b)
}

func decodeGap(t *testing.T, f sseFrame) streamGap {
	t.Helper()
	if f.Event != sseGapEventName {
		t.Fatalf("want event %q, got %+v", sseGapEventName, f)
	}
	if f.ID != "" {
		t.Fatalf("gap frame must not move the client cursor, got id %q", f.ID)
	}
	var gap streamGap
	if err := json.Unmarshal([]byte(f.Data), &gap); err != nil {
		t.Fatalf("decode gap: %v (%s)", err, f.Data)
	}
	if gap.EventType != sseGapEventName || gap.Message == "" {
		t.Fatalf("gap payload missing event_type/message: %+v", gap)
	}
	return gap
}

func TestFeedStreamGH3613_EveryEventCarriesResolvableID(t *testing.T) {
	t.Parallel()
	srv, eventPath := newGH3613Server(t, 0)
	rows := []string{afeRow("AFE-1"), kernelChangeRow(1), afeRow("AFE-2")}
	writeGH3613Rows(t, eventPath, rows...)

	frames := replayGH3613(t, srv, "", "")
	if len(frames) != len(rows) {
		t.Fatalf("want %d frames, got %+v", len(rows), frames)
	}
	for i, f := range frames {
		if f.ID == "" {
			t.Fatalf("frame %d has no SSE id: %+v", i, f)
		}
		if want := compactGH3613JSON(t, rows[i]); f.Data != want {
			t.Fatalf("frame %d payload changed:\n got %s\nwant %s", i, f.Data, want)
		}
	}
	if frames[0].ID != "AFE-1" || frames[2].ID != "AFE-2" {
		t.Fatalf("feed event_id must stay the SSE id: %+v", frames)
	}
	if !strings.HasPrefix(frames[1].ID, syntheticEventIDPrefix) {
		t.Fatalf("kernel_change id %q lacks %q prefix", frames[1].ID, syntheticEventIDPrefix)
	}

	resumed := replayGH3613(t, srv, "", frames[1].ID)
	if len(resumed) != 1 || resumed[0].ID != "AFE-2" {
		t.Fatalf("resume after kernel_change id should replay only AFE-2, got %+v", resumed)
	}
}

func TestFeedStreamGH3613_SyntheticIDsStableMonotonicAndContentBound(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/events.jsonl"
	writeGH3613Rows(t, path, kernelChangeRow(1))
	initial, off := readInitialFeedLines(path)
	appendGH3613Row(t, path, kernelChangeRow(2))
	live, liveOff := readFeedDelta(path, off)
	full, fullOff := readInitialFeedLines(path)
	if len(initial) != 1 || len(live) != 1 || len(full) != 2 || liveOff != fullOff {
		t.Fatalf("initial=%d live=%d full=%d liveOff=%d fullOff=%d", len(initial), len(live), len(full), liveOff, fullOff)
	}
	if initial[0].EventID != full[0].EventID || live[0].EventID != full[1].EventID {
		t.Fatalf("ids differ between live tail and reconnect read: initial=%s live=%s full=%s,%s",
			initial[0].EventID, live[0].EventID, full[0].EventID, full[1].EventID)
	}
	if full[0].EventID >= full[1].EventID {
		t.Fatalf("synthetic ids not monotonic: %s >= %s", full[0].EventID, full[1].EventID)
	}

	writeGH3613Rows(t, path, kernelChangeRow(9))
	rewritten, rewrittenOff := readInitialFeedLines(path)
	if len(rewritten) != 1 || rewritten[0].EventID == full[0].EventID || rewrittenOff != off {
		t.Fatalf("rewritten row at the same offset must get a new id: %+v off=%d", rewritten, rewrittenOff)
	}
}

func TestFeedStreamGH3613_UnknownCursorEmitsGapThenReplays(t *testing.T) {
	t.Parallel()
	srv, eventPath := newGH3613Server(t, 0)
	writeGH3613Rows(t, eventPath, afeRow("AFE-1"), kernelChangeRow(1), afeRow("AFE-2"))

	frames := replayGH3613(t, srv, "", "AFE-rotated-away")
	if len(frames) != 4 {
		t.Fatalf("want gap + 3 replayed frames, got %+v", frames)
	}
	gap := decodeGap(t, frames[0])
	if gap.Reason != gapReasonUnknownID || gap.RequestedID != "AFE-rotated-away" ||
		gap.OldestServableID != "AFE-1" || gap.ReplayLimit != StreamReplayMaxLimit || gap.Skipped != 0 {
		t.Fatalf("unexpected gap: %+v", gap)
	}
	if frames[1].ID != "AFE-1" || frames[3].ID != "AFE-2" {
		t.Fatalf("replay after gap: %+v", frames[1:])
	}

	liveOnly := replayGH3613(t, srv, "?limit=0", "AFE-rotated-away")
	if len(liveOnly) != 1 {
		t.Fatalf("limit=0 should emit only the gap, got %+v", liveOnly)
	}
	if g := decodeGap(t, liveOnly[0]); g.OldestServableID != "" || g.ReplayLimit != 0 {
		t.Fatalf("limit=0 gap: %+v", g)
	}
}

func TestFeedStreamGH3613_EmptyLogUnknownCursorEmitsGap(t *testing.T) {
	t.Parallel()
	srv, _ := newGH3613Server(t, 0)
	frames := replayGH3613(t, srv, "?since=AFE-any", "")
	if len(frames) != 1 {
		t.Fatalf("want only a gap frame, got %+v", frames)
	}
	if g := decodeGap(t, frames[0]); g.RequestedID != "AFE-any" || g.OldestServableID != "" {
		t.Fatalf("empty-log gap: %+v", g)
	}
}

func TestFeedStreamGH3613_CursorOlderThanWindowEmitsGap(t *testing.T) {
	t.Parallel()
	srv, eventPath := newGH3613Server(t, 0)
	rows := []string{afeRow("AFE-cursor")}
	for i := 0; i < StreamReplayMaxLimit+3; i++ {
		rows = append(rows, kernelChangeRow(i))
	}
	writeGH3613Rows(t, eventPath, rows...)

	frames := replayGH3613(t, srv, "", "AFE-cursor")
	if len(frames) != StreamReplayMaxLimit+1 {
		t.Fatalf("want gap + %d frames, got %d", StreamReplayMaxLimit, len(frames))
	}
	gap := decodeGap(t, frames[0])
	if gap.Reason != gapReasonWindowExceeded || gap.Skipped != 3 ||
		gap.OldestServableID != frames[1].ID || gap.ReplayLimit != StreamReplayMaxLimit {
		t.Fatalf("unexpected gap: %+v (first replayed id %s)", gap, frames[1].ID)
	}
	if !strings.Contains(frames[1].Data, `"object_id":"BLI-3"`) {
		t.Fatalf("first replayed frame should be BLI-3: %s", frames[1].Data)
	}

	limited := replayGH3613(t, srv, "?limit=2", "AFE-cursor")
	if len(limited) != 3 {
		t.Fatalf("limit=2: want gap + 2 frames, got %d", len(limited))
	}
	if g := decodeGap(t, limited[0]); g.Skipped != StreamReplayMaxLimit+1 || g.ReplayLimit != 2 {
		t.Fatalf("limit=2 gap: %+v", g)
	}

	if explicit := replayGH3613(t, srv, "?limit=0", "AFE-cursor"); len(explicit) != 0 {
		t.Fatalf("limit=0 on a known cursor opts out of replay without a gap, got %+v", explicit)
	}
}

func TestFeedStreamGH3613_ReplayStopsOnWriteError(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/events.jsonl"
	writeGH3613Rows(t, path, kernelChangeRow(1))
	if _, wrote, err := writeStreamReplay(errWriter{}, path, "AFE-missing", 10, true); err == nil || wrote {
		t.Fatalf("gap write error: wrote=%v err=%v", wrote, err)
	}
	if _, wrote, err := writeStreamReplay(errWriter{}, path, "", 10, true); err == nil || wrote {
		t.Fatalf("replay write error: wrote=%v err=%v", wrote, err)
	}
	off, wrote, err := writeStreamReplay(io.Discard, path, "", 10, true)
	if err != nil || !wrote || off != int64(len(kernelChangeRow(1))+1) {
		t.Fatalf("replay: off=%d wrote=%v err=%v", off, wrote, err)
	}
}

func TestFeedStreamGH3613_GapThenLiveKernelChangeHasID(t *testing.T) {
	t.Parallel()
	srv, eventPath := newGH3613Server(t, 10*time.Millisecond)
	writeGH3613Rows(t, eventPath, afeRow("AFE-1"))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resp, linesCh, doneRead := openSSEStream(t, ctx, ts.Client(), ts.URL+pathFeedStream+"?since=AFE-gone&limit=0", "gh3613")
	defer resp.Body.Close()

	var sawGap bool
	var lastID string
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line := <-linesCh:
			switch {
			case line == "event: "+sseGapEventName:
				sawGap = true
				appendGH3613Row(t, eventPath, kernelChangeRow(77))
			case strings.HasPrefix(line, "id: "):
				lastID = strings.TrimPrefix(line, "id: ")
			case strings.Contains(line, `"object_id":"BLI-77"`):
				if !sawGap || !strings.HasPrefix(lastID, syntheticEventIDPrefix) {
					t.Fatalf("live kernel_change: sawGap=%v id=%q", sawGap, lastID)
				}
				cancel()
				select {
				case <-doneRead:
				case <-time.After(2 * time.Second):
					t.Fatal("SSE reader did not exit after cancellation")
				}
				return
			}
		case <-deadline:
			t.Fatalf("timed out (sawGap=%v lastID=%q)", sawGap, lastID)
		}
	}
}
