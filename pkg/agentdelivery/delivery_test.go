package agentdelivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDeliverer_Names(t *testing.T) {
	t.Parallel()

	if got, want := (HTTPDeliverer{}).Name(), "http"; got != want {
		t.Fatalf("HTTPDeliverer.Name: %q want %q", got, want)
	}
	if got, want := (NoopDeliverer{}).Name(), "noop"; got != want {
		t.Fatalf("NoopDeliverer.Name: %q want %q", got, want)
	}
	if got, want := (Composite{}).Name(), "composite"; got != want {
		t.Fatalf("Composite.Name: %q want %q", got, want)
	}
}

func TestComposite_Deliver(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "a.md")
	c := Composite{Steps: []Deliverer{
		NoopDeliverer{},
		NoopDeliverer{},
	}}
	_, err := c.Deliver(context.Background(), Prompt{Markdown: []byte("x"), DestPath: out})
	if err != nil {
		t.Fatal(err)
	}
}

func TestComposite_NilStep(t *testing.T) {
	t.Parallel()
	c := Composite{Steps: []Deliverer{nil}}
	_, err := c.Deliver(context.Background(), Prompt{Markdown: []byte("x")})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestHTTPDeliverer_Deliver(t *testing.T) {
	t.Parallel()
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type: %q", ct)
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		gotBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d := HTTPDeliverer{URL: srv.URL}
	res, err := d.Deliver(context.Background(), Prompt{
		Markdown:  []byte("# hi"),
		SessionID: "CVS-1",
		Format:    "agent-prompt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.DeliveredTo, "http:") {
		t.Fatalf("DeliveredTo: %q", res.DeliveredTo)
	}
	if res.HTTPStatusCode != http.StatusNoContent {
		t.Fatalf("status: %d", res.HTTPStatusCode)
	}
	var payload struct {
		Markdown             string `json:"markdown"`
		ConvergenceSessionID string `json:"convergence_session_id"`
	}
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Markdown != "# hi" || payload.ConvergenceSessionID != "CVS-1" {
		t.Fatalf("payload: %+v", payload)
	}
}

func assertHTTPDeliverURLError(t *testing.T, rawURL, wantSubstr string) {
	t.Helper()
	_, err := (HTTPDeliverer{URL: rawURL}).Deliver(context.Background(), Prompt{Markdown: []byte("x")})
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("err: %v", err)
	}
}

func TestHTTPDeliverer_EmptyURL(t *testing.T) {
	t.Parallel()
	assertHTTPDeliverURLError(t, "", "empty URL")
}

func TestHTTPDeliverer_WhitespaceOnlyURL(t *testing.T) {
	t.Parallel()
	assertHTTPDeliverURLError(t, "  \t ", "empty URL")
}

func TestHTTPDeliverer_UnsupportedScheme(t *testing.T) {
	t.Parallel()
	assertHTTPDeliverURLError(t, "ftp://example.com/hook", "unsupported scheme")
}

func TestHTTPDeliverer_MissingScheme(t *testing.T) {
	t.Parallel()
	assertHTTPDeliverURLError(t, "example.com/path", "missing scheme")
}

func TestHTTPDeliverer_Non2xxReturnsErrorAndStatus(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		if _, err := w.Write([]byte("no")); err != nil {
			t.Errorf("write body: %v", err)
		}
	}))
	defer srv.Close()

	d := HTTPDeliverer{URL: srv.URL}
	res, err := d.Deliver(context.Background(), Prompt{Markdown: []byte("x"), SessionID: "s"})
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Fatalf("err: %v", err)
	}
	if res.HTTPStatusCode != http.StatusBadGateway {
		t.Fatalf("HTTPStatusCode: %d", res.HTTPStatusCode)
	}
	if res.DeliveredTo == "" {
		t.Fatal("want DeliveredTo set on error path")
	}
}

func newStatusOKTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPDeliverer_CustomClient(t *testing.T) {
	t.Parallel()
	srv := newStatusOKTestServer(t)

	d := HTTPDeliverer{URL: srv.URL, Client: srv.Client()}
	_, err := d.Deliver(context.Background(), Prompt{Markdown: []byte("body"), SessionID: "id", Format: "agent-prompt"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPDeliverer_URLTrimSpace(t *testing.T) {
	t.Parallel()
	srv := newStatusOKTestServer(t)

	d := HTTPDeliverer{URL: "  " + srv.URL + "  "}
	_, err := d.Deliver(context.Background(), Prompt{Markdown: []byte("z")})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPDeliverer_ContextCancel(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer close(block)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	d := HTTPDeliverer{URL: srv.URL}
	_, err := d.Deliver(ctx, Prompt{Markdown: []byte("x")})
	if err == nil {
		t.Fatal("want error from canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestHTTPDeliverer_Bearer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := HTTPDeliverer{URL: srv.URL, BearerToken: "tok"}
	_, err := d.Deliver(context.Background(), Prompt{Markdown: []byte("x"), SessionID: "s"})
	if err != nil {
		t.Fatal(err)
	}
}

func readDeliveryAuditLines(t *testing.T, dir string) []string {
	t.Helper()
	path := AgentPromptDeliveriesJSONLPath(dir)
	b, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func unmarshalDeliveryAuditRecord(t *testing.T, line string) DeliveryAuditRecord {
	t.Helper()
	var got DeliveryAuditRecord
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAppendDeliveryAuditJSONL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rec := &DeliveryAuditRecord{
		ConvergenceSessionID: "CVS-x",
		Format:               "agent-prompt",
		DeliverMode:          "none",
		PrimaryDestination:   "stdout",
		DeliveredTo:          []string{"stdout"},
		MarkdownBytes:        3,
	}
	AppendDeliveryAuditJSONL(dir, rec)
	lines := readDeliveryAuditLines(t, dir)
	if len(lines) != 1 {
		t.Fatalf("want 1 line, got %d", len(lines))
	}
	got := unmarshalDeliveryAuditRecord(t, lines[0])
	if got.EventType != EventTypeAgentPromptDelivery {
		t.Fatalf("EventType: %v", got.EventType)
	}
	if got.ConvergenceSessionID != "CVS-x" {
		t.Fatalf("ConvergenceSessionID: %v", got.ConvergenceSessionID)
	}
	if got.MarkdownBytes != 3 {
		t.Fatalf("MarkdownBytes: %v", got.MarkdownBytes)
	}
}

func TestAppendDeliveryAuditJSONL_NilRecord(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	AppendDeliveryAuditJSONL(dir, nil)
	path := AgentPromptDeliveriesJSONLPath(dir)
	if _, err := fileutil.Stat(path); !fileutil.IsNotExist(err) {
		t.Fatalf("expected no file for nil record, stat err=%v", err)
	}
}

func TestAppendDeliveryAuditJSONL_AppendsSecondLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	AppendDeliveryAuditJSONL(dir, &DeliveryAuditRecord{
		ConvergenceSessionID: "a",
		Format:               "agent-prompt",
		DeliverMode:          "none",
		PrimaryDestination:   "stdout",
		DeliveredTo:          []string{"stdout"},
		MarkdownBytes:        1,
	})
	AppendDeliveryAuditJSONL(dir, &DeliveryAuditRecord{
		ConvergenceSessionID: "b",
		Format:               "agent-prompt",
		DeliverMode:          "none",
		PrimaryDestination:   "stdout",
		DeliveredTo:          []string{"stdout"},
		MarkdownBytes:        2,
	})
	lines := readDeliveryAuditLines(t, dir)
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d: %q", len(lines), strings.Join(lines, "\n"))
	}
	first := unmarshalDeliveryAuditRecord(t, lines[0])
	second := unmarshalDeliveryAuditRecord(t, lines[1])
	if first.ConvergenceSessionID != "a" || second.ConvergenceSessionID != "b" {
		t.Fatalf("ids: %v %v", first.ConvergenceSessionID, second.ConvergenceSessionID)
	}
}

func TestAgentPromptDeliveriesJSONLPath_EmptyRoot(t *testing.T) {
	t.Parallel()
	p := AgentPromptDeliveriesJSONLPath("")
	if !strings.Contains(p, AgentPromptDeliveriesJSONLFile) {
		t.Fatalf("path: %s", p)
	}
}
