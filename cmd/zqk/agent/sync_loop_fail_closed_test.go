package agent

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

func allocateClosedLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func TestSyncLoop_UnreachableLLMEndpointFailsClosed(t *testing.T) {
	t.Setenv("ZQK_SYNC_LOOP_HEARTBEAT", "100ms")

	closedPort := allocateClosedLocalPort(t)
	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", fmt.Sprintf("http://127.0.0.1:%d/v1", closedPort))
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "local-probe-model")

	root, store := setupSyncLoopTestProject(t)

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	// Exact repro from issue #1466: originated agent_task with no task_steps / completeness_validation.
	taskID := "ATK-CLOSED-PORT-1466"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Closed port probe",
		objects.FieldKeyDescription:        "Reply with the word PONG and nothing else.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:      "2.0.0",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaOrchestratorAlpha,
		objects.FieldKeyEstimatedEffort:    "15m",
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, task, objects.ObjectStatusOriginated)

	var outBuf bytes.Buffer
	cmd := NewSyncLoopCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{taskID})

	errChan := make(chan error, 1)
	goroutinelabels.NewGoroutine("sync_loop_fail_closed_test", "runSyncLoop closed port").StartSimple(func() {
		errChan <- cmd.ExecuteContext(context.Background())
	})

	select {
	case loopErr := <-errChan:
		require.Error(t, loopErr, "sync-loop must return a non-zero error when LLM endpoint is unreachable")
		assert.Contains(t, loopErr.Error(), "sync-loop LLM execution failed")
		assert.Contains(t, loopErr.Error(), "connection refused")
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for runSyncLoop to fail closed on closed port")
	}

	writeQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(root)
	if writeQueue != nil {
		_ = writeQueue.FlushAll(1 * time.Second)
	}

	assert.NotContains(t, outBuf.String(), "Task complete, status: implemented")

	bypassCtx := pkgctx.WithBypassCache(context.Background())
	updated, err := store.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusImplemented, updated[objects.FieldKeyStatus], "unreachable LLM must never mark agent_task implemented")
	assert.Equal(t, objects.ObjectStatusFailed, updated[objects.FieldKeyStatus])
}

func TestSyncLoop_HTTPErrorFailsClosed(t *testing.T) {
	t.Setenv("ZQK_SYNC_LOOP_HEARTBEAT", "100ms")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid api key", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "local-probe-model")

	root, store := setupSyncLoopTestProject(t)

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	taskID := "ATK-HTTP-401-1466"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "HTTP 401 probe",
		objects.FieldKeyDescription:        "Test HTTP 401 fail-closed behavior.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:      "2.0.0",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaOrchestratorAlpha,
		objects.FieldKeyEstimatedEffort:    "15m",
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, task, objects.ObjectStatusOriginated)

	var outBuf bytes.Buffer
	cmd := NewSyncLoopCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{taskID})

	errChan := make(chan error, 1)
	goroutinelabels.NewGoroutine("sync_loop_fail_closed_test", "runSyncLoop http 401").StartSimple(func() {
		errChan <- cmd.ExecuteContext(context.Background())
	})

	select {
	case loopErr := <-errChan:
		require.Error(t, loopErr, "sync-loop must return a non-zero error on HTTP 401")
		assert.Contains(t, loopErr.Error(), "status=401")
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for runSyncLoop to fail closed on HTTP 401")
	}

	writeQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(root)
	if writeQueue != nil {
		_ = writeQueue.FlushAll(1 * time.Second)
	}

	assert.NotContains(t, outBuf.String(), "Task complete, status: implemented")

	bypassCtx := pkgctx.WithBypassCache(context.Background())
	updated, err := store.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusImplemented, updated[objects.FieldKeyStatus])
	assert.Equal(t, objects.ObjectStatusFailed, updated[objects.FieldKeyStatus])
}

func TestSyncLoop_MissingProviderFailsClosed(t *testing.T) {
	t.Setenv("ZQK_SYNC_LOOP_HEARTBEAT", "100ms")
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("LLM_CHAT_MODEL", "")
	t.Setenv("ZQK_LLM_PROVIDER", "")
	t.Setenv("ZQK_LLM_BASE_URL", "")
	t.Setenv("ZQK_LLM_API_KEY", "")
	t.Setenv("ZQK_LLM_CHAT_MODEL", "")

	root, store := setupSyncLoopTestProject(t)

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	taskID := "ATK-MISSING-PROVIDER-1466"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Missing provider probe",
		objects.FieldKeyDescription:        "Test missing provider fail-closed behavior.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:      "2.0.0",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaOrchestratorAlpha,
		objects.FieldKeyEstimatedEffort:    "15m",
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, task, objects.ObjectStatusOriginated)

	var outBuf bytes.Buffer
	cmd := NewSyncLoopCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{taskID})

	errChan := make(chan error, 1)
	goroutinelabels.NewGoroutine("sync_loop_fail_closed_test", "runSyncLoop missing provider").StartSimple(func() {
		errChan <- cmd.ExecuteContext(context.Background())
	})

	select {
	case loopErr := <-errChan:
		require.Error(t, loopErr, "sync-loop must fail closed when no LLM provider is configured")
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for runSyncLoop to fail closed with missing provider")
	}

	writeQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(root)
	if writeQueue != nil {
		_ = writeQueue.FlushAll(1 * time.Second)
	}

	assert.NotContains(t, outBuf.String(), "Task complete, status: implemented")

	bypassCtx := pkgctx.WithBypassCache(context.Background())
	updated, err := store.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusImplemented, updated[objects.FieldKeyStatus])
	assert.Equal(t, objects.ObjectStatusFailed, updated[objects.FieldKeyStatus])
}
