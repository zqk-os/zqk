package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

type releaseCoverageAuthHook struct {
	authenticated bool
	err           error
}

func (h releaseCoverageAuthHook) Authenticate(context.Context, *http.Request) (bool, string, []string, error) {
	return h.authenticated, "tester", []string{"callback"}, h.err
}

func postCallback(handler http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestReleaseCoverageExtraCallbackListenerRoutes(t *testing.T) {
	store, err := storagepkg.NewFileObjectStorageForTesting(t, t.TempDir())
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	sched := NewScheduler(store, nil, nil)
	handler := NewCallbackListenerHandler(nil, nil, sched, nil, nil).(*CallbackListenerHandler)
	t.Cleanup(handler.StopNotificationContext)

	job := &ScheduledJob{ID: "SCH-listener", RouteHandlers: map[string]string{"/custom": "unknown_handler", "/custom-complete": "job_complete"}}
	mux := http.NewServeMux()
	handler.registerRoutes(mux, "/callbacks", job)

	health := httptest.NewRecorder()
	mux.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/callbacks/health", nil))
	if health.Code != http.StatusOK || !strings.Contains(health.Body.String(), `"status":"healthy"`) {
		t.Fatalf("health response = %d %s", health.Code, health.Body.String())
	}

	complete := postCallback(mux, "/callbacks/job/complete", `{"job_id":"SCH-done","duration":3,"job_type":"timer","category":"maintenance"}`)
	if complete.Code != http.StatusOK || !strings.Contains(complete.Body.String(), `"job_id":"SCH-done"`) {
		t.Fatalf("completion response = %d %s", complete.Code, complete.Body.String())
	}
	custom := postCallback(mux, "/callbacks/custom-complete", `{"job_id":"SCH-custom"}`)
	if custom.Code != http.StatusOK {
		t.Fatalf("custom completion response = %d %s", custom.Code, custom.Body.String())
	}
	failed := postCallback(mux, "/callbacks/job/error", "{\"job_id\":\"SCH-failed\",\"error\":\"disk full; retry $now\"}")
	if failed.Code != http.StatusOK || !strings.Contains(failed.Body.String(), "Job error callback received") {
		t.Fatalf("error response = %d %s", failed.Code, failed.Body.String())
	}
	status := postCallback(mux, "/callbacks/job/status", `{"job_id":"SCH-running","status":"in_progress"}`)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), "Status update received") {
		t.Fatalf("status response = %d %s", status.Code, status.Body.String())
	}
	if _, ok := handler.activeJobs["SCH-running"]; !ok {
		t.Fatal("status update did not track the active job")
	}

	for _, path := range []string{"/callbacks/job/complete", "/callbacks/job/error", "/callbacks/job/status", "/callbacks/trigger"} {
		rec := postCallback(mux, path, `{"job_id":"../bad"}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s invalid job id status = %d", path, rec.Code)
		}
	}
	if rec := postCallback(mux, "/callbacks/job/complete", `{invalid`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d", rec.Code)
	}
	if rec := postCallback(mux, "/callbacks/custom", `{"job_id":"SCH-1"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Unknown handler type") {
		t.Fatalf("unknown handler response = %d %s", rec.Code, rec.Body.String())
	}

	trigger := postCallback(mux, "/callbacks/trigger", `{"job_id":"SCH-missing"}`)
	if trigger.Code != http.StatusInternalServerError || !strings.Contains(trigger.Body.String(), "Failed to trigger job") {
		t.Fatalf("missing trigger response = %d %s", trigger.Code, trigger.Body.String())
	}
	event := postCallback(mux, "/callbacks/event", `{"event_type":"release.ready","job_id":"SCH-1","status":"ready"}`)
	if event.Code != http.StatusOK || !strings.Contains(event.Body.String(), `"status":"emitted"`) {
		t.Fatalf("event response = %d %s", event.Code, event.Body.String())
	}
	if rec := postCallback(mux, "/callbacks/event", `{"event_type":"bad..event"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid event status = %d", rec.Code)
	}

	health = httptest.NewRecorder()
	mux.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/callbacks/health", nil))
	var healthBody map[string]any
	if err := json.Unmarshal(health.Body.Bytes(), &healthBody); err != nil || healthBody["active_jobs"].(float64) < 1 {
		t.Fatalf("health body = %s, err %v", health.Body.String(), err)
	}

	for _, hook := range []releaseCoverageAuthHook{
		{err: errors.New("auth backend unavailable")},
		{authenticated: false},
		{authenticated: true},
	} {
		authHandler := NewCallbackListenerHandler(nil, nil, sched, hook, nil).(*CallbackListenerHandler)
		t.Cleanup(authHandler.StopNotificationContext)
		authMux := http.NewServeMux()
		authHandler.registerRoutes(authMux, "/callbacks", &ScheduledJob{ID: "SCH-auth"})
		rec := postCallback(authMux, "/callbacks/job/status", `{"job_id":"SCH-auth-target","status":"running"}`)
		switch {
		case hook.err != nil && rec.Code != http.StatusInternalServerError:
			t.Errorf("authentication error status = %d", rec.Code)
		case hook.err == nil && !hook.authenticated && rec.Code != http.StatusUnauthorized:
			t.Errorf("unauthenticated status = %d", rec.Code)
		case hook.authenticated && rec.Code != http.StatusOK:
			t.Errorf("authenticated status = %d %s", rec.Code, rec.Body.String())
		}
	}

	server := handler.BuildHTTPServer("127.0.0.1:0", mux)
	if server.ReadHeaderTimeout != callbackServerReadHeaderTimeout || server.IdleTimeout != callbackServerIdleTimeout {
		t.Fatalf("server timeouts = %s, %s", server.ReadHeaderTimeout, server.IdleTimeout)
	}
	handler.server = server
	handler.shutdownServer()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if handler.monitorIdleShutdown(cancelled, time.Minute, "SCH-listener") {
		t.Fatal("cancelled idle monitor reported shutdown")
	}
}

func TestReleaseCoverageExtraCallbackListenerLifecycle(t *testing.T) {
	handler := NewCallbackListenerHandler(nil, nil, NewScheduler(nil, nil, nil), nil, nil).(*CallbackListenerHandler)
	t.Cleanup(handler.StopNotificationContext)

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port

	err = handler.executeCallbackListenerCore(context.Background(), &ScheduledJob{
		ID: "SCH-listener-bind", ListenerPort: port, ListenerPath: "/hooks", IdleShutdownSeconds: 30,
	})
	if err == nil || !strings.Contains(err.Error(), "server error") {
		t.Fatalf("listener on occupied port error = %v", err)
	}

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := free.Addr().(*net.TCPAddr).Port
	free.Close()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := handler.executeCallbackListenerCore(cancelled, &ScheduledJob{ID: "SCH-listener-cancel", ListenerPort: freePort}); err != nil {
		t.Fatalf("cancelled listener error = %v", err)
	}
	if handler.monitorIdleShutdown(cancelled, time.Minute, "SCH-listener-cancel") {
		t.Fatal("cancelled idle monitor reported an idle shutdown")
	}
}

func TestReleaseCoverageExtraCallbackSanitizers(t *testing.T) {
	if isValidCallbackEventType("") || isValidCallbackEventType("a..b") || isValidCallbackEventType(strings.Repeat("a", 129)) || !isValidCallbackEventType("release:ready") {
		t.Fatal("event type validation is wrong")
	}
	if sanitizeCallbackScalar(3) != "" || sanitizeCallbackScalar("bad value") != "" || sanitizeCallbackScalar("a..b") != "" || sanitizeCallbackScalar(" timer ") != "timer" {
		t.Fatal("scalar sanitization is wrong")
	}
	long := strings.Repeat("x", 300) + "`$;|&\x01"
	if got := sanitizeCallbackErrorText(long); len(got) != 256 || strings.ContainsAny(got, "`$;|&") {
		t.Fatalf("sanitized error length = %d", len(got))
	}
	safe := sanitizeCallbackEventPayload("job_complete", "SCH-listener", nil)
	if safe["source"] != "callback_listener" || safe[objects.FieldKeyEventType] != "job_complete" {
		t.Fatalf("nil payload sanitization = %v", safe)
	}
	safe = sanitizeCallbackEventPayload("emit", "SCH-listener", map[string]any{
		"job_id":               "SCH-1",
		objects.FieldKeyStatus: "ready",
		"operation_type":       "delete",
	})
	if safe["job_id"] != "SCH-1" || safe[objects.FieldKeyStatus] != "ready" {
		t.Fatalf("payload sanitization = %v", safe)
	}
	if _, ok := safe["operation_type"]; ok {
		t.Fatal("privileged field survived sanitization")
	}
	safe = sanitizeCallbackEventPayload("emit", "SCH-listener", map[string]any{"job_id": "../x", objects.FieldKeyStatus: "bad status"})
	if _, ok := safe["job_id"]; ok {
		t.Fatal("invalid job id survived sanitization")
	}
	if _, ok := safe[objects.FieldKeyStatus]; ok {
		t.Fatal("invalid status survived sanitization")
	}
	if _, err := validateCallbackJobID(4); err == nil {
		t.Fatal("non-string job id was accepted")
	}
}

func TestReleaseCoverageExtraRetentionStrategyTolerance(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	strategies := []map[string]any{
		{"id": "BST-disabled", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": false, "applies_to": []any{"audit_event"}},
		{"id": "BST-no-tolerance", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": true, "applies_to": []any{"audit_event"}},
		{"id": "BST-string", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": true, "retention_tolerance": "invalid", "applies_to": []any{"audit_event"}},
		{"id": "BST-no-kinds", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": true, "retention_tolerance": map[string]any{"cleanup_after": "24h"}},
		{
			"id": "BST-enabled", "kind": objects.KindBucketingStrategy, "status": "active", "enabled": true,
			"retention_tolerance": map[string]any{"archive_after": "48h", "cleanup_after": "720h", "max_count": 2},
			"applies_to":          []any{"", "audit_event", "change_journal_entry", 7},
		},
	}
	for _, obj := range strategies {
		if err := store.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("create strategy %v: %v", obj["id"], err)
		}
	}
	old := time.Now().UTC().Add(-400 * 24 * time.Hour).Format(time.RFC3339)
	for i := 1; i <= 4; i++ {
		obj := map[string]any{
			"id":         fmt.Sprintf("AUD-retention-%d", i),
			"kind":       objects.KindAuditEvent,
			"event_type": "object_creation",
			"created_at": old,
			"status":     "completed",
		}
		if err := store.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("create audit event %d: %v", i, err)
		}
	}
	aam := map[string]any{
		objects.FieldKeyID:                     "AAM-retention-coverage",
		objects.FieldKeyKind:                   objects.KindAuditAggregationMetric,
		objects.FieldKeySource:                 storagepkg.AuditAggregationMetricSource,
		objects.FieldKeyAggregationWindowStart: time.Now().UTC().Add(-401 * 24 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyAggregationWindowEnd:   time.Now().UTC().Format(time.RFC3339),
	}
	if err := store.Create(ctx, secCtx, aam); err != nil {
		t.Fatalf("create audit aggregation metric: %v", err)
	}
	if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(root); queue != nil {
		for _, kind := range []string{objects.KindBucketingStrategy, objects.KindAuditEvent, objects.KindAuditAggregationMetric} {
			if err := queue.FlushKind(kind, 5*time.Second); err != nil {
				t.Fatalf("flush %s listing index: %v", kind, err)
			}
		}
	}
	listed, err := store.List(ctx, secCtx, pkgctx.NewStorageContext(), storagepkg.ListFilter{Kind: objects.KindBucketingStrategy})
	if err != nil || len(listed.Objects) != len(strategies) {
		t.Fatalf("listed strategies = %d, err %v", len(listed.Objects), err)
	}

	handler := NewRetentionToleranceHandler(store, root).(*RetentionToleranceHandler)
	var progress []string
	handler.SetProgressFunc(func(msg string) { progress = append(progress, msg) })
	handler.emitProgress("started")
	if len(progress) != 1 {
		t.Fatal("progress callback was not invoked")
	}

	loaderConfig, err := config.NewRetentionToleranceLoader(root).Load()
	if err != nil {
		t.Fatalf("load retention tolerance: %v", err)
	}
	effective := handler.mergeStrategyTolerance(ctx, loaderConfig, "SCH-retention")
	if effective == nil {
		t.Fatal("merged tolerance is nil")
	}
	if tol, ok := effective[objects.KindAuditEvent]; !ok || tol.MaxCount != 2 {
		t.Fatalf("audit event strategy tolerance = %+v, present %v", tol, ok)
	}

	job := &ScheduledJob{
		ID: JobTypeRetentionTolerance + "-coverage",
		EnvironmentVariables: map[string]string{
			EnvKeyKinds:             objects.KindAuditEvent + ",change_journal_entry",
			EnvKeyBatchSize:         "2",
			EnvKeyMaxBatches:        "3",
			EnvKeyBulkDeleteWorkers: "2",
		},
	}
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("retention tolerance execution: %v", err)
	}
	remaining, err := store.Count(ctx, secCtx, storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	listedAudit, listErr := store.List(ctx, secCtx, pkgctx.NewStorageContext(), storagepkg.ListFilter{Kind: objects.KindAuditEvent})
	if listErr != nil {
		t.Fatalf("list audit events: %v", listErr)
	}
	ids := make([]string, 0, len(listedAudit.Objects))
	for _, obj := range listedAudit.Objects {
		ids = append(ids, fmt.Sprintf("%v/%v", obj["id"], obj["status"]))
	}
	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, "Processing kind 1/2: audit_event") || !strings.Contains(joined, "audit_event: Created=") {
		t.Fatalf("retention execution did not process configured kinds: %v", progress)
	}
	if !strings.Contains(joined, "Enforcing max_count audit_event") || !strings.Contains(joined, "Retention tolerance completed.") {
		t.Fatalf("retention execution did not enforce max_count and finish: %v", progress)
	}
	if remaining == 0 && len(ids) != 0 {
		t.Fatalf("audit event count %d disagrees with listed ids %v", remaining, ids)
	}
	if err := handler.Execute(ctx, &ScheduledJob{ID: "SCH-retention-empty-filter", EnvironmentVariables: map[string]string{EnvKeyKinds: "nonexistent_kind"}}); err != nil {
		t.Fatalf("retention with unmatched kind filter: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if archived := handler.archiveOldObjects(cancelled, secCtx, pkgctx.NewStorageContext(), job.ID, objects.KindAuditEvent, time.Now(), 2, 3); archived != 0 {
		t.Fatalf("cancelled archive archived %d objects", archived)
	}
	noStorage := NewRetentionToleranceHandler(nil, root).(*RetentionToleranceHandler)
	if got := noStorage.mergeStrategyTolerance(ctx, loaderConfig, "SCH-retention"); got == nil {
		t.Fatal("tolerance without storage is nil")
	}

	if retentionKindPriority(objects.KindAuditEvent) != 0 || retentionKindPriority(objects.KindMcpSession) != 1 || retentionKindPriority("cpu_metric") != 2 || retentionKindPriority("goal") != 3 {
		t.Fatal("retention kind priority is wrong")
	}
	if !isCatalogKind("goal") || !isCatalogKind("question") || isCatalogKind(objects.KindAuditEvent) {
		t.Fatal("catalog kind classification is wrong")
	}
	batch, batches := getBatchConfig(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyBatchSize: "12", EnvKeyMaxBatches: "-1"}})
	if batch != 12 || batches != retentionToleranceUnlimitedMaxBatches {
		t.Fatalf("batch config = %d, %d", batch, batches)
	}
	if workers := getBulkDeleteWorkers(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyBulkDeleteWorkers: "500"}}); workers != maxBulkDeleteWorkers {
		t.Fatalf("bulk delete workers = %d", workers)
	}
	filter := getKindFilter(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyKinds: " audit_event, ,goal "}})
	if !filter["audit_event"] || !filter["goal"] || len(filter) != 2 {
		t.Fatalf("kind filter = %v", filter)
	}
	if getKindFilter(&ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyKinds: " , "}}) != nil || getKindFilter(nil) != nil {
		t.Fatal("empty kind filter was not nil")
	}
}
