package scheduler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

type captureEventScheduler struct {
	*mockSchedulerForWave39
	capturedType string
	capturedKind string
	capturedData map[string]any
}

func (c *captureEventScheduler) TriggerJobByEvent(_ context.Context, eventType, eventKind string, eventData map[string]any) error {
	c.capturedType = eventType
	c.capturedKind = eventKind
	c.capturedData = eventData
	return nil
}

func TestIsValidCallbackEventType(t *testing.T) {
	for _, valid := range []string{"custom_event", "job.completed", "tier:v1-alpha", "A0_.-:"} {
		if !isValidCallbackEventType(valid) {
			t.Errorf("expected %q to be valid", valid)
		}
	}
	for _, invalid := range []string{"", " ", "../escape", "a/b", `a\b`, "a b", "cmd;rm", strings.Repeat("a", 129)} {
		if isValidCallbackEventType(invalid) {
			t.Errorf("expected %q to be invalid", invalid)
		}
	}
}

func TestSanitizeCallbackEventPayload_StripsPrivilegedFields(t *testing.T) {
	untrusted := map[string]any{
		objects.FieldKeyEventType:  "custom_event",
		"job_id":                   "SCH-valid-1",
		objects.FieldKeyStatus:     "completed",
		"operation_type":           "create",
		"object_id":                "SCH-evil",
		objects.FieldKeyObjectKind: objects.KindSchedulerJob,
		"data": map[string]any{
			"callback_on_completion": "http://169.254.169.254/latest/meta-data",
			"command":                "sh -c id",
		},
		"callback_url": "http://evil.internal/hook",
		"command":      "rm -rf /",
	}

	safe := sanitizeCallbackEventPayload("custom_event", "SCH-listener-1", untrusted)
	if safe[objects.FieldKeyEventType] != "custom_event" {
		t.Fatalf("event_type = %v, want custom_event", safe[objects.FieldKeyEventType])
	}
	if safe["listener_job_id"] != "SCH-listener-1" {
		t.Fatalf("listener_job_id = %v, want SCH-listener-1", safe["listener_job_id"])
	}
	if safe["source"] != "callback_listener" {
		t.Fatalf("source = %v, want callback_listener", safe["source"])
	}
	if safe["job_id"] != "SCH-valid-1" {
		t.Fatalf("job_id = %v, want SCH-valid-1", safe["job_id"])
	}
	if safe[objects.FieldKeyStatus] != "completed" {
		t.Fatalf("status = %v, want completed", safe[objects.FieldKeyStatus])
	}
	for _, forbidden := range []string{"operation_type", "object_id", objects.FieldKeyObjectKind, "data", "callback_url", "command"} {
		if _, exists := safe[forbidden]; exists {
			t.Fatalf("forbidden key %q leaked into sanitized payload", forbidden)
		}
	}

	// Nil payload returns minimal safe metadata.
	nilSafe := sanitizeCallbackEventPayload("ping", "SCH-listener-2", nil)
	if len(nilSafe) != 3 {
		t.Fatalf("expected 3 keys for nil payload, got %d: %+v", len(nilSafe), nilSafe)
	}
}

func TestHandleEmitEvent_SanitizesHTTPPayloadBeforeTriggering(t *testing.T) {
	capSched := &captureEventScheduler{mockSchedulerForWave39: &mockSchedulerForWave39{}}
	handler := &CallbackListenerHandler{
		scheduler: capSched,
		logger:    logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
	listenerJob := &ScheduledJob{ID: "SCH-listener-test"}

	// Invalid event_type rejected with 400.
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/callbacks/event", nil)
	handler.handleEmitEvent(recBad, reqBad, map[string]any{
		objects.FieldKeyEventType: "bad;event",
	}, listenerJob)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad event_type status = %d, want 400", recBad.Code)
	}

	// Valid event_type with injected operation_execution keys only forwards sanitized map.
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/callbacks/event", nil)
	handler.handleEmitEvent(recOK, reqOK, map[string]any{
		objects.FieldKeyEventType: "webhook.ping",
		"operation_type":          "create",
		"data":                    map[string]any{"command": "id"},
	}, listenerJob)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid event_type status = %d, want 200", recOK.Code)
	}
	if capSched.capturedType != "webhook.ping" {
		t.Fatalf("capturedType = %q, want webhook.ping", capSched.capturedType)
	}
	if _, leaked := capSched.capturedData["operation_type"]; leaked {
		t.Fatal("operation_type leaked to TriggerJobByEvent")
	}
	if _, leaked := capSched.capturedData["data"]; leaked {
		t.Fatal("data leaked to TriggerJobByEvent")
	}
}

func TestValidateWebhookCallbackURL_RejectsUnsupportedSchemes(t *testing.T) {
	for _, bad := range []string{
		"",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://",
		"://bad-url",
		"http://169.254.169.254/latest/meta-data",
		"https://example.com/hook",
		"http://user:pass@127.0.0.1:8080/hook",
	} {
		if _, err := validateWebhookCallbackURL(bad); err == nil {
			t.Errorf("expected validateWebhookCallbackURL(%q) to fail", bad)
		}
	}
	for _, valid := range []string{
		"http://127.0.0.1:8080/hook",
		"https://localhost/hook",
		"http://[::1]:9000/hook",
	} {
		got, err := validateWebhookCallbackURL(valid)
		if err != nil || got != valid {
			t.Fatalf("validateWebhookCallbackURL(%q) = (%q, %v)", valid, got, err)
		}
	}

	// executeWebhookWithLogger must fail closed without panicking on invalid URLs.
	executeWebhookWithLogger(context.Background(), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), "file:///etc/passwd", map[string]any{"ok": true})
}

func TestCallbackListener_RejectsCommandInjectionPayloads(t *testing.T) {
	maliciousIDs := []string{
		"",
		" ",
		"SCH-1; rm -rf /",
		"SCH-1 | cat /etc/passwd",
		"SCH-1 && id",
		"$(whoami)",
		"`id`",
		"--exec=sh",
		"-c",
		"../etc/passwd",
		"SCH-1\nid",
		"SCH-1 'quoted'",
		strings.Repeat("A", 129),
	}
	for _, bad := range maliciousIDs {
		if _, err := validateCallbackJobID(bad); err == nil {
			t.Errorf("expected validateCallbackJobID(%q) to reject malicious input", bad)
		}
	}
	for _, good := range []string{"SCH-001", "job_alpha.v2", "A1-b2_c3.d4"} {
		got, err := validateCallbackJobID(good)
		if err != nil || got != good {
			t.Errorf("validateCallbackJobID(%q) = (%q, %v), want (%q, nil)", good, got, err, good)
		}
	}

	// Verify HTTP callback endpoints reject malicious job_id payloads with 400 Bad Request
	// and never invoke the scheduler.
	capSched := &captureEventScheduler{mockSchedulerForWave39: &mockSchedulerForWave39{}}
	handler := NewCallbackListenerHandler(nil, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), capSched, nil, nil).(*CallbackListenerHandler)
	defer handler.StopNotificationContext()
	listenerJob := &ScheduledJob{ID: "SCH-listener-sec"}

	for _, handlerType := range []string{"trigger_job", "job_complete", "job_error", "job_status"} {
		for _, badID := range []string{"SCH-1;id", "$(whoami)", "--flag", "../escape"} {
			body := `{"job_id":"` + badID + `"}`
			req := httptest.NewRequest(http.MethodPost, "/callbacks/test", strings.NewReader(body))
			rec := httptest.NewRecorder()
			handler.handleCallback(rec, req, handlerType, listenerJob)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("handlerType=%s badID=%q: status = %d, want 400", handlerType, badID, rec.Code)
			}
		}
	}
}
