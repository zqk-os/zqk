package community

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPipelineNotificationDispatcherNilGuards(t *testing.T) {
	var nilDispatcher *PipelineNotificationDispatcher
	if err := nilDispatcher.Dispatch(context.Background(), PipelineStatusPayload{}); err == nil {
		t.Fatalf("expected error on nil PipelineNotificationDispatcher.Dispatch")
	}
}

func TestWebhookDispatcherDispatchCanceledContextRaceFree(t *testing.T) {
	blocker := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-blocker:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		close(blocker)
		srv.Close()
	}()

	d := NewWebhookDispatcher(nil)
	if err := d.RegisterSubscription(WebhookSubscription{
		ID:         "sub-race",
		URL:        srv.URL,
		Events:     []string{"test.event"},
		Active:     true,
		RetryLimit: 1,
		Timeout:    2 * time.Second,
	}); err != nil {
		t.Fatalf("RegisterSubscription: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	// Must exit cleanly on ctx cancellation without data race on results slice.
	_ = d.Dispatch(ctx, WebhookEvent{
		ID:   "evt-1",
		Type: "test.event",
	})
}

func TestChaosHarnessNilOpGuard(t *testing.T) {
	h, err := NewChaosHarness(ChaosPolicy{DelayDuration: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewChaosHarness: %v", err)
	}
	if err := h.Execute(context.Background(), nil); err == nil {
		t.Fatalf("expected error on nil op")
	}
}
