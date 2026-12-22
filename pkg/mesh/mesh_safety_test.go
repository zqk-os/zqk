package mesh

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestHTTPToolPodCoordinatorSafetyGuards(t *testing.T) {
	c := NewHTTPToolPodCoordinator()
	if c.Client == nil || c.Client.Timeout <= 0 {
		t.Fatalf("expected positive default HTTP timeout, got %#v", c.Client)
	}

	var nilCoord *HTTPToolPodCoordinator
	if err := nilCoord.DispatchFFmpegJob(context.Background(), "http://example.invalid", FFmpegJobRequest{}); err == nil {
		t.Fatalf("expected error on nil coordinator")
	}
	if err := c.DispatchFFmpegJob(context.Background(), "", FFmpegJobRequest{}); err == nil {
		t.Fatalf("expected error on blank endpoint")
	}
	if err := c.DispatchFFmpegJob(context.Background(), "ftp://example.invalid", FFmpegJobRequest{}); err == nil {
		t.Fatalf("expected error on non-http endpoint")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/process" {
			t.Errorf("expected /process, got %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	// Nil Client and nil ctx with trailing slash endpoint must work cleanly.
	zeroCoord := &HTTPToolPodCoordinator{}
	if err := zeroCoord.DispatchFFmpegJob(nilContext, srv.URL+"/", FFmpegJobRequest{JobID: "job-1"}); err != nil {
		t.Fatalf("DispatchFFmpegJob failed: %v", err)
	}
}

func TestTrustVerifierNilAndBlankNodeGuards(t *testing.T) {
	var nilVerifier *TrustVerifier
	if err := nilVerifier.VerifyState(context.Background(), SyncedState{NodeID: "n1"}); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("expected ErrUnknownNode for nil verifier, got %v", err)
	}
	emptyVerifier := NewTrustVerifier(nil)
	if err := emptyVerifier.VerifyState(context.Background(), SyncedState{NodeID: "n1"}); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("expected ErrUnknownNode for nil registry, got %v", err)
	}
	if err := emptyVerifier.VerifyState(nilContext, SyncedState{NodeID: "   "}); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("expected ErrUnknownNode for blank nodeID, got %v", err)
	}
}

func TestWebhookHandlerRejectsBlankJobID(t *testing.T) {
	handler := WebhookHandler(nil)
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewBufferString(`{"job_id":"   ","status":"success"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for blank job_id, got %d", rec.Code)
	}
}
