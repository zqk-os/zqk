package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tde"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type nonFlusherWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (n *nonFlusherWriter) Header() http.Header {
	if n.header == nil {
		n.header = make(http.Header)
	}
	return n.header
}

func (n *nonFlusherWriter) Write(b []byte) (int, error) {
	return n.body.Write(b)
}

func (n *nonFlusherWriter) WriteHeader(statusCode int) {
	n.code = statusCode
}

func TestEdgeCoverage_EventsAndLifecycleHelpers(t *testing.T) {
	srv, _ := setupTestStudio(t)
	srv.indexer = storage.NewPureGoIndexer()

	if srv.Addr() != "" {
		t.Fatalf("expected empty Addr before Start, got %q", srv.Addr())
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("expected nil Shutdown before Start, got %v", err)
	}
	if _, err := srv.StartWithPortFallback("127.0.0.1", 9001, 9000); err == nil {
		t.Fatalf("expected invalid port range error")
	}

	// Non-flusher ResponseWriter -> 500.
	nf := &nonFlusherWriter{}
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	srv.handleEvents(nf, req)
	if nf.code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for non-flusher, got %d", nf.code)
	}

	// Normal flusher with cancelled context -> sends init event and returns.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	srv.handleEvents(rec, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))
	if !strings.Contains(rec.Body.String(), "event: init") {
		t.Fatalf("expected init SSE event, got %q", rec.Body.String())
	}
}

func TestEdgeCoverage_GraphObjectsDashboardAndAssets(t *testing.T) {
	srv, _ := setupTestStudio(t)
	idx := storage.NewPureGoIndexer()
	now := time.Now().UTC()
	_ = idx.IndexNode(&storage.IndexedNode{
		ID:        "BLI-EDGE-1",
		Kind:      "backlog_item",
		Status:    "in_progress",
		Title:     "Edge BLI",
		CreatedAt: now,
		UpdatedAt: now,
		References: map[string][]string{
			"workstream_refs": {"WS-1", ""},
			"goal_refs":       {"GOAL-1", "GOAL-1"},
		},
		Attributes: map[string]any{
			"start_date":           "2026-01-01",
			"target_date":          "2026-02-01",
			"due_date":             "2026-02-15",
			"started_at":           now.Format(time.RFC3339),
			"completed_at":         now.Format(time.RFC3339),
			"estimated_effort":     "2h",
			"actual_effort":        "1h",
			"assignee_persona_ref": "PER-ENG",
		},
	})

	srv.indexer = idx

	// handleGraph with rich attributes & deduped edges.
	rec := httptest.NewRecorder()
	srv.handleGraph(rec, httptest.NewRequest(http.MethodGet, "/api/graph", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleGraph status = %d", rec.Code)
	}
	var gp GraphPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &gp); err != nil {
		t.Fatalf("unmarshal graph: %v", err)
	}
	if len(gp.Nodes) != 1 || gp.Nodes[0].Assignee != "PER-ENG" || gp.Nodes[0].EstimatedEffort != "2h" {
		t.Fatalf("unexpected graph node: %+v", gp.Nodes)
	}

	// handleObjects without kind filter and with empty-result kind filter.
	rec = httptest.NewRecorder()
	srv.handleObjects(rec, httptest.NewRequest(http.MethodGet, "/api/objects", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "BLI-EDGE-1") {
		t.Fatalf("handleObjects all failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleObjects(rec, httptest.NewRequest(http.MethodGet, "/api/objects?kind=unknown_kind", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("handleObjects empty kind failed: %d %s", rec.Code, rec.Body.String())
	}

	// handleObjectByID missing ID -> 400, not found -> 404.
	rec = httptest.NewRecorder()
	srv.handleObjectByID(rec, httptest.NewRequest(http.MethodGet, "/api/objects/", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty ID, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleObjectByID(rec, httptest.NewRequest(http.MethodGet, "/api/objects/DOES-NOT-EXIST", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown ID, got %d", rec.Code)
	}

	// handleDashboard 404 and nil-dashboard fallback.
	rec = httptest.NewRecorder()
	srv.handleDashboard(rec, httptest.NewRequest(http.MethodGet, "/other", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /other, got %d", rec.Code)
	}
	srv.dashboard = nil
	rec = httptest.NewRecorder()
	srv.handleDashboard(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for nil dashboard fallback, got %d", rec.Code)
	}

	// handleAsset nil-dashboard fallback and 404.
	rec = httptest.NewRecorder()
	srv.handleAsset(rec, httptest.NewRequest(http.MethodGet, "/assets/unknown.bin", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown asset, got %d", rec.Code)
	}
}

func TestEdgeCoverage_InboxAckAndRespondPaths(t *testing.T) {
	srv, tmpDir := setupTestStudio(t)
	srv.indexer = storage.NewPureGoIndexer()

	// Stage a TDE envelope so handleInbox returns it and handleInboxAck can commit it.
	wal, err := tde.NewStagingWAL(tmpDir)
	if err != nil {
		t.Fatalf("NewStagingWAL: %v", err)
	}
	env := tde.Envelope{
		ID:        "ENV-STUDIO-1",
		Kind:      "backlog_item",
		TargetID:  "BLI-1",
		Operation: "update",
		ExecuteAt: time.Now().UTC().Add(time.Hour),
		CreatedAt: time.Now().UTC(),
		Status:    tde.StatusStaged,
	}
	if err := wal.Stage(env); err != nil {
		t.Fatalf("wal.Stage: %v", err)
	}
	_ = wal.Sync()
	_ = wal.Close()

	// handleInbox non-GET -> 405.
	rec := httptest.NewRecorder()
	srv.handleInbox(rec, httptest.NewRequest(http.MethodPost, "/api/inbox", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}

	// handleInbox GET with limit=10 returns staged envelope.
	rec = httptest.NewRecorder()
	srv.handleInbox(rec, httptest.NewRequest(http.MethodGet, "/api/inbox?limit=10", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ENV-STUDIO-1") {
		t.Fatalf("expected staged envelope in inbox, got %d %s", rec.Code, rec.Body.String())
	}

	// handleInboxAck non-POST -> 405, invalid JSON -> 400, missing fields -> 400.
	rec = httptest.NewRecorder()
	srv.handleInboxAck(rec, httptest.NewRequest(http.MethodGet, "/api/inbox/ack", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxAck(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/ack", strings.NewReader("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxAck(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/ack", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty ack, got %d", rec.Code)
	}

	// handleInboxAck with envelope_id -> 200.
	rec = httptest.NewRecorder()
	srv.handleInboxAck(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/ack", strings.NewReader(`{"envelope_id":"ENV-STUDIO-1"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ENV-STUDIO-1") {
		t.Fatalf("expected 200 for envelope ack, got %d %s", rec.Code, rec.Body.String())
	}

	// handleInboxRespond error cases.
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodGet, "/api/inbox/respond", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", strings.NewReader("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", strings.NewReader(`{"to_agent_id":"peer-1"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing message, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", strings.NewReader(`{"message":"hello"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing to_agent_id, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", strings.NewReader(`{"to_agent_id":"peer-1","message":"hello","await_peer_ack":false}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for hourglass violation, got %d", rec.Code)
	}

	// Valid respond with await_peer_ack=true -> 200, then ack that event -> 200 with awaits_completed.
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", strings.NewReader(`{"to_agent_id":"peer-1","message":"please verify","await_peer_ack":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for respond, got %d %s", rec.Code, rec.Body.String())
	}
	var respBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &respBody); err != nil {
		t.Fatalf("unmarshal respond: %v", err)
	}
	evID, _ := respBody[agentfeed.JSONFieldEventID].(string)
	if evID == "" {
		t.Fatalf("expected event_id in respond body: %v", respBody)
	}

	// Valid respond with in_reply_to and long message (>60 chars) exercises auto-ack + truncateText.
	replyBody, _ := json.Marshal(InboxRespondRequest{
		ToAgentID:    "peer-1",
		Message:      strings.Repeat("verify-long-reply-", 5),
		InReplyTo:    evID,
		AwaitPeerAck: true,
	})
	rec = httptest.NewRecorder()
	srv.handleInboxRespond(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/respond", bytes.NewReader(replyBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), evID) {
		t.Fatalf("expected 200 with in_reply_to, got %d %s", rec.Code, rec.Body.String())
	}

	// writeJSONResponse with unmarshalable payload hits encode error path safely.
	rec = httptest.NewRecorder()
	writeJSONResponse(rec, http.StatusOK, make(chan int))

	// handleInboxAck with invalid projectRoot (file instead of dir) hits staging WAL error path.
	badRootFile := filepath.Join(tmpDir, "not-a-dir")
	_ = fileutil.WriteStandardFile(badRootFile, []byte("x"))
	badSrv := NewServer(badRootFile)
	rec = httptest.NewRecorder()
	badSrv.handleInboxAck(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/ack", strings.NewReader(`{"envelope_id":"ENV-1"}`)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for staging WAL error, got %d", rec.Code)
	}

	ackBody, _ := json.Marshal(InboxAckRequest{
		InReplyTo: evID,
		AgentID:   "peer-1",
	})
	rec = httptest.NewRecorder()
	srv.handleInboxAck(rec, httptest.NewRequest(http.MethodPost, "/api/inbox/ack", bytes.NewReader(ackBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"success"`) {
		t.Fatalf("expected 200 success for inbox ack, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestEdgeCoverage_DashboardBuilderCustomAssetsAndAccessors(t *testing.T) {
	assetsDir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "style.css"), []byte("body{color:red}")); err != nil {
		t.Fatalf("write css: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "app.js"), []byte("console.log('ok')")); err != nil {
		t.Fatalf("write js: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(assetsDir, "dashboard.html"), []byte("<div>custom</div>")); err != nil {
		t.Fatalf("write html: %v", err)
	}

	b := NewDashboardBuilder(t.TempDir()).WithCustomAssetsDir(assetsDir)
	if b.Document() == nil || b.Header() == nil || b.DAGView() == nil || b.GanttView() == nil || b.Sidebar() == nil {
		t.Fatalf("expected non-nil dashboard builder components")
	}

	html := b.RenderHTML()
	if !strings.Contains(html, "<div>custom</div>") || !strings.Contains(html, "body{color:red}") || !strings.Contains(html, "console.log('ok')") {
		t.Fatalf("expected custom assets in rendered HTML")
	}

	srv, _ := setupTestStudio(t)
	srv.dashboard = b
	rec := httptest.NewRecorder()
	srv.handleAsset(rec, httptest.NewRequest(http.MethodGet, "/assets/style.css", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "body{color:red}") {
		t.Fatalf("expected custom style.css, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleAsset(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log('ok')") {
		t.Fatalf("expected custom app.js, got %d %s", rec.Code, rec.Body.String())
	}
}
