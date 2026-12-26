package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/telemetry"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

type stubAdapterCoordinator struct {
	mu     sync.Mutex
	events []any
	err    error
}

func (c *stubAdapterCoordinator) Emit(_ context.Context, eventCtx any) error {
	c.mu.Lock()
	c.events = append(c.events, eventCtx)
	c.mu.Unlock()
	return c.err
}

func TestMCPServerAdapter_SyncAsyncAndCoordinator_FinalPush(t *testing.T) {
	srv := NewServer()
	srv.traceWriter = io.Discard
	if err := srv.SetToolProfile(ToolProfileFull); err != nil {
		t.Fatalf("SetToolProfile: %v", err)
	}
	srv.RegisterTool("echo_ok", "ok tool", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return "ok", nil
	})
	srv.RegisterTool("echo_fail", "fail tool", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return nil, errors.New("boom")
	})
	srv.RegisterPrompt("custom_p", "desc", nil)

	coord := &stubAdapterCoordinator{err: errors.New("coord emit failed")}
	adapter := NewMCPServerAdapterWithCoordinator(srv, coord)
	adapter.SetCoordinator(coord)

	ctx := context.Background()
	initParams := &InitializeParams{ProtocolVersion: "2024-11-05"}
	initParams.ClientInfo.Name = "cursor"
	if _, err := adapter.Initialize(ctx, initParams); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if err := adapter.NotifyInitialized(ctx, &InitializedParams{}); err != nil {
		t.Fatalf("NotifyInitialized failed: %v", err)
	}
	if _, err := adapter.ListTools(ctx); err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if _, err := adapter.CallTool(ctx, &ToolCallParams{Name: "echo_ok"}); err != nil {
		t.Fatalf("CallTool ok failed: %v", err)
	}
	if res, err := adapter.CallTool(ctx, &ToolCallParams{Name: "echo_fail"}); err != nil || !res.IsError {
		t.Fatalf("expected IsError tool result from echo_fail, got res=%+v err=%v", res, err)
	}
	if _, err := adapter.CallTool(ctx, &ToolCallParams{Name: "no_such_tool_xyz"}); err == nil {
		t.Fatalf("expected error from unknown tool")
	}
	if _, err := adapter.ListResources(ctx, &ResourcesListParams{}); err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}
	if _, err := adapter.GetResource(ctx, &ResourceGetParams{URI: "file://missing"}); err == nil {
		t.Fatalf("expected missing resource error")
	}
	if _, err := adapter.ListPrompts(ctx); err != nil {
		t.Fatalf("ListPrompts failed: %v", err)
	}
	if _, err := adapter.GetPrompt(ctx, &PromptGetParams{Name: "custom_p"}); err != nil {
		t.Fatalf("GetPrompt failed: %v", err)
	}
	if _, err := adapter.GetPrompt(ctx, &PromptGetParams{Name: "missing_p"}); err == nil {
		t.Fatalf("expected missing prompt error")
	}
	if _, err := adapter.ListRoots(ctx); err != nil {
		t.Fatalf("ListRoots failed: %v", err)
	}
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := adapter.SendLogMessage(cancelledCtx, LogLevelInfo, "cancelled", nil); err == nil {
		t.Fatalf("expected context canceled error")
	}
	_ = adapter.SendLogMessage(ctx, LogLevelInfo, "hello", nil)
	_ = adapter.SendEvent(ctx, &Event{Type: EventTypeToolStarted, Message: "m"})
	_ = adapter.SendMessage(ctx, "msg", "info", "normal")
	_ = adapter.NotifyCancelled(ctx, &CancelledParams{})
	_ = adapter.Shutdown(ctx)
}

func TestMCPServerAdapter_AsyncBatchAndMapToStruct_FinalPush(t *testing.T) {
	srv := NewServer()
	srv.initialized.Store(true)
	srv.traceWriter = io.Discard
	if err := srv.SetToolProfile(ToolProfileFull); err != nil {
		t.Fatalf("SetToolProfile: %v", err)
	}
	srv.RegisterTool("ok_t", "ok", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return "done", nil
	})
	srv.RegisterTool("err_t", "err", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return nil, errors.New("tool err")
	})
	srv.RegisterPrompt("p1", "desc", nil)

	coord := &stubAdapterCoordinator{}
	adapter := NewMCPServerAdapter(srv)
	adapter.SetCoordinator(coord)
	ctx := context.Background()

	res1 := <-adapter.CallToolAsync(ctx, &ToolCallParams{Name: "ok_t"})
	if res1.Error != nil {
		t.Fatalf("CallToolAsync failed: %v", res1.Error)
	}
	if r := <-adapter.ListToolsAsync(ctx); r.Error != nil {
		t.Fatalf("ListToolsAsync failed: %v", r.Error)
	}
	<-adapter.GetResourceAsync(ctx, &ResourceGetParams{URI: "file://none"})
	if r := <-adapter.ListResourcesAsync(ctx, nil); r.Error != nil {
		t.Fatalf("ListResourcesAsync failed: %v", r.Error)
	}
	if r := <-adapter.GetPromptAsync(ctx, &PromptGetParams{Name: "p1"}); r.Error != nil {
		t.Fatalf("GetPromptAsync failed: %v", r.Error)
	}
	if r := <-adapter.ListPromptsAsync(ctx); r.Error != nil {
		t.Fatalf("ListPromptsAsync failed: %v", r.Error)
	}

	batchCh := adapter.CallToolsBatch(ctx, []*ToolCallParams{{Name: "ok_t"}, {Name: "err_t"}, {Name: "no_such_tool_xyz"}})
	count := 0
	for range batchCh {
		count++
	}
	if count != 3 {
		t.Fatalf("expected 3 batch tool results, got %d", count)
	}
	resBatchCh := adapter.GetResourcesBatch(ctx, []*ResourceGetParams{{URI: "file://a"}, {URI: "file://b"}})
	resCount := 0
	for range resBatchCh {
		resCount++
	}
	if resCount != 2 {
		t.Fatalf("expected 2 batch resource results, got %d", resCount)
	}
	_ = adapter.GetMetricsSnapshot()

	if _, err := mapToStruct[ToolCallResult](map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatalf("expected marshal error in mapToStruct")
	}
	if _, err := mapToStruct[ToolCallResult](map[string]any{"isError": "not-a-bool"}); err == nil {
		t.Fatalf("expected unmarshal error in mapToStruct")
	}
}

func TestAsyncHandlerAndOperationTracker_FinalPush(t *testing.T) {
	var nilHandler *AsyncHandler
	if a, tot := nilHandler.GetAsyncHandlerStats(); a != 0 || tot != 0 {
		t.Fatalf("expected 0 stats on nil AsyncHandler")
	}
	if nilHandler.GetActiveOperations() != 0 {
		t.Fatalf("expected 0 active ops on nil AsyncHandler")
	}

	started := make(chan struct{})
	release := make(chan struct{})
	blockH := HandlerFunc(func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		close(started)
		<-release
		return "ok", nil
	})
	ah := NewAsyncHandler(blockH, AsyncHandlerConfig{MaxConcurrent: 1, Timeout: 2 * time.Second})

	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_async_cap", "hold capacity slot").StartSimple(func() {
		_, err := ah.Handle(context.Background(), "m1", nil)
		done <- err
	})
	<-started
	if _, err := ah.Handle(context.Background(), "m2", nil); err == nil || !strings.Contains(err.Error(), "capacity") {
		t.Fatalf("expected capacity error, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first call failed: %v", err)
	}

	panicAH := NewAsyncHandler(HandlerFunc(func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		panic("kaboom")
	}), AsyncHandlerConfig{})
	if _, err := panicAH.Handle(context.Background(), "panic_m", nil); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("expected panic error, got %v", err)
	}

	timeoutAH := NewAsyncHandler(HandlerFunc(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		<-ctx.Done()
		return map[string]any{"stderr": "[MCP_INIT_TRACE] stuck"}, nil
	}), AsyncHandlerConfig{MaxConcurrent: 2, Timeout: 5 * time.Millisecond})
	if _, err := timeoutAH.Handle(context.Background(), "slow_m", nil); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := panicAH.Handle(cancelCtx, "cancel_m", nil); err == nil {
		t.Fatalf("expected cancelled error")
	}

	ot := NewOperationTracker()
	var nilCtx context.Context
	_, cleanup := ot.StartOperation("op-1", "tools/call", nilCtx)
	if len(ot.GetOperations()) != 1 || ot.GetOperationCount() != 1 {
		t.Fatalf("expected 1 tracked op")
	}
	if ot.CancelOperation("missing") {
		t.Fatalf("expected false for missing op")
	}
	if !ot.CancelOperation("op-1") {
		t.Fatalf("expected true for tracked op")
	}
	cleanup()
}

func TestWorkflowToolsAndExtractors_FinalPush(t *testing.T) {
	t.Setenv("ZQK_ENABLE_STUDIO_PACK_TOOLS", "1")
	srv := NewServer()
	RegisterWorkflowTools(srv, pkgctx.NewSystemSecurityContext())
	if !IsStudioPackToolsEnabled(nil) {
		t.Fatalf("expected studio pack tools enabled")
	}

	if workflowFormat(nil) != workflowFormatJSON || workflowFormat(map[string]any{"format": "yaml"}) != "yaml" {
		t.Fatalf("unexpected workflowFormat behavior")
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cctx, ccancel := workflowExecContext(cancelledCtx, srv, 0)
	ccancel()
	if cctx.Err() == nil {
		t.Fatalf("expected cancelled workflowExecContext")
	}
	csCtx := withMCPConnectionState(context.Background(), &mcpConnectionState{})
	ectx, ecancel := workflowExecContext(csCtx, srv, 0)
	ecancel()
	if ectx == nil {
		t.Fatalf("expected non-nil exec context")
	}

	if _, err := HandleGetPriorityPlanItems(context.Background(), srv, map[string]any{}); err == nil {
		t.Fatalf("expected elicitation error for missing priority_plan_id")
	}
	if _, err := HandleGetCurrentPriorityPlan(cancelledCtx, srv, nil); err == nil {
		t.Fatalf("expected error on cancelled context")
	}
	if _, err := HandleGetCurrentBacklogItem(cancelledCtx, srv, nil); err == nil {
		t.Fatalf("expected error on cancelled context")
	}
	if _, err := HandleGetNextBacklogItem(cancelledCtx, srv, nil); err == nil {
		t.Fatalf("expected error on cancelled context")
	}

	for _, tc := range []any{
		map[string]any{"priority_plan": map[string]any{"id": "P1"}},
		map[string]any{"data": map[string]any{"priority_plan": map[string]any{"id": "P2"}}},
		map[string]any{},
		`{"priority_plan":{"id":"P3"}}`,
		`{bad-json`,
		123,
	} {
		_, _, _ = extractWhatsNextLeadPlan(tc)
	}
	for _, tc := range []any{
		map[string]any{"objects": []any{"a"}},
		map[string]any{"objects": []map[string]any{{"id": "1"}}},
		map[string]any{},
		[]any{"a"},
		[]any{},
		[]map[string]any{{"id": "1"}},
		[]map[string]any{},
		`{"objects":[{"id":"1"}]}`,
		`{"objects":[]}`,
		`{bad-json`,
		123,
	} {
		_, _, _ = extractWorkflowResultItem(tc)
	}
}

func TestObserverAndPermFormat_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	srv := NewServer()
	srv.SetProjectRoot(tmp)
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.PermissionOperations = []string{"read", "audit"}
	srv.SetConfig(cfg)

	if ops := srv.getPermissionOperations(); len(ops) != 2 {
		t.Fatalf("expected custom permission ops, got %v", ops)
	}
	if ex := srv.generatePermissionFormatExamples(); !strings.Contains(ex, "audit:*") {
		t.Fatalf("expected audit:* in permission format examples")
	}
	if min(2, 5) != 2 || min(5, 2) != 2 || capitalizeFirst("") != "" || capitalizeFirst("read") != "Read" {
		t.Fatalf("unexpected min/capitalizeFirst result")
	}

	if _, err := HandleObserverSearch(context.Background(), tmp, map[string]any{}); err == nil {
		t.Fatalf("expected error when name and path are empty")
	}
	if observerSearchLimit(map[string]any{"limit": float64(7)}) != 7 || observerSearchLimit(map[string]any{"limit": 9}) != 9 {
		t.Fatalf("unexpected observerSearchLimit")
	}
	if out, err := HandleObserverSearch(context.Background(), tmp, map[string]any{"name": "NoSuchSymbolXYZ"}); err != nil || !strings.Contains(out.(string), "No AST hits") {
		t.Fatalf("expected no AST hits message, got %v %v", out, err)
	}

	if _, err := srv.handleObserverRegisterTool(context.Background(), map[string]any{"account_id": "ACC-1"}); err == nil {
		t.Fatalf("expected permission denied for non-admin")
	}
	adminCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-ADMIN", []string{"admin"}, []string{"*"}))
	if _, err := srv.handleObserverRegisterTool(adminCtx, map[string]any{}); err == nil {
		t.Fatalf("expected account_id required error")
	}
	if out, err := srv.handleObserverRegisterTool(adminCtx, map[string]any{"account_id": "ACC-NEW", "roles": []any{"dev"}}); err != nil || !strings.Contains(out.(string), "ACC-NEW") {
		t.Fatalf("expected register success, got %v %v", out, err)
	}

	if _, err := HandleObserverRequestGuidance(context.Background(), tmp, map[string]any{"query": "help"}); err == nil {
		t.Fatalf("expected auth error for unauthenticated guidance")
	}
	if _, err := handleObserverRequestGuidanceForAgent(context.Background(), tmp, "agent-1", map[string]any{}); err == nil {
		t.Fatalf("expected blank query error")
	}
	guidance, err := handleObserverRequestGuidanceForAgent(context.Background(), tmp, "agent-1", map[string]any{
		"question": "where is the symbol and why permission denied",
		"task_id":  "T-1",
	})
	if err != nil || !strings.Contains(guidance.(string), "Deliverable") || !strings.Contains(guidance.(string), "Permission") || !strings.Contains(guidance.(string), "AST Discovery") {
		t.Fatalf("unexpected guidance output: %v %v", guidance, err)
	}
}

func TestIdeBridgeRefactorAndReports_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	srv := NewServer()
	srv.SetProjectRoot(tmp)

	if _, err := HandleIdeBridgeRequest(context.Background(), srv, map[string]any{}, tmp); err == nil {
		t.Fatalf("expected missing command error")
	}
	if _, err := HandleIdeBridgeRequest(context.Background(), srv, map[string]any{"command": "zqk.reload", "args": "not-array"}, tmp); err == nil {
		t.Fatalf("expected invalid args error")
	}
	if res, err := HandleIdeBridgeRequest(context.Background(), srv, map[string]any{"command": "zqk.reload", "args": []any{"x"}}, ""); err != nil || res.(map[string]any)["status"] != "queued" {
		t.Fatalf("expected queued ide bridge request, got %v %v", res, err)
	}

	if _, err := HandleRefactorRename(context.Background(), srv, map[string]any{}); err == nil {
		t.Fatalf("expected symbol elicitation error")
	}
	if _, err := HandleRefactorRename(context.Background(), srv, map[string]any{"symbol": "A"}); err == nil {
		t.Fatalf("expected new_name elicitation error")
	}
	if _, err := HandleRefactorMove(context.Background(), srv, map[string]any{}); err == nil {
		t.Fatalf("expected move symbol elicitation error")
	}
	if _, err := HandleRefactorMove(context.Background(), srv, map[string]any{"symbol": "A", "from_file": "a.go"}); err == nil {
		t.Fatalf("expected move files elicitation error")
	}
	if _, err := HandleImpact(context.Background(), srv, map[string]any{}); err == nil {
		t.Fatalf("expected impact symbol elicitation error")
	}
	if _, err := HandleImpact(context.Background(), srv, map[string]any{"symbol": "A", "dir": "../../etc"}); err == nil {
		t.Fatalf("expected path escape error")
	}
	if refactorApplyArg(map[string]any{"apply": true}) != true || refactorApplyArg(map[string]any{"apply": "true"}) != false {
		t.Fatalf("unexpected refactorApplyArg result")
	}
	RegisterReportTools(srv)
}

func TestLoggingChannelHandlersAndNotifications_FinalPush(t *testing.T) {
	srv := NewServer()
	srv.traceWriter = io.Discard
	srv.initialized.Store(true)
	srv.clientInitialized.Store(true)
	srv.transportWriter = bufio.NewWriter(&bytes.Buffer{})
	srv.transportFormat = &MessageFormat{IsRawJSON: true}

	for _, lvl := range []LogLevel{LogLevelError, LogLevelWarn, LogLevelInfo, LogLevelDebug, LogLevel("custom")} {
		_ = logPriorityForLevel(lvl)
	}
	_ = formatTraceLogMessage(LogLevelInfo, "msg", map[string]any{"bad": func() {}})
	if err := srv.SendLogMessage(LogLevelInfo, "bad-marshal", map[string]any{"bad": func() {}}); err == nil {
		t.Fatalf("expected marshal error for unmarshalable field")
	}
	srv.recordQueueFallback(LogLevelWarn, "qfull", map[string]any{"k": "v"}, time.Now(), "prefix", "reason", logErrorTypeQueueFull, true)
	srv.recordQueueFallback(LogLevelDebug, "qunavail", map[string]any{"k": "v"}, time.Now(), "prefix", "reason", logErrorTypeQueueUnavailable, false)

	sCtx, sCancel := context.WithCancel(context.Background())
	srv.shutdownCtx = sCtx
	if srv.isShutdownOrdered() {
		t.Fatalf("expected not shutdown yet")
	}
	sCancel()
	if !srv.isShutdownOrdered() {
		t.Fatalf("expected shutdown ordered after ctx cancel")
	}
	_ = srv.SendLogMessage(LogLevelInfo, "after-shutdown", nil)

	srv2 := NewServer()
	srv2.traceWriter = io.Discard
	srv2.initialized.Store(true)
	srv2.clientID = "client_123"
	srv2.currentSequenceID = "seq_123"
	if _, err := srv2.handleToolsList(context.Background(), "tools/list", nil); err != nil {
		t.Fatalf("handleToolsList failed: %v", err)
	}
	if _, err := srv2.handleResourcesGet(context.Background(), "resources/get", json.RawMessage(`{bad`)); err == nil {
		t.Fatalf("expected invalid params error")
	}
	if _, err := srv2.handlePromptsGet(context.Background(), "prompts/get", json.RawMessage(`{bad`)); err == nil {
		t.Fatalf("expected invalid params error")
	}
	runWithPromptPanicRecovery("test panic", "op", func() { panic("recover me") })
	for _, name := range []string{
		"welcome", "execution_context", "big_picture", "my_role", "getting_started",
		"query_help", "create_object_template", "common_tasks", "object_lifecycle",
		"filter_syntax", "role_based_access", "fallback_custom",
	} {
		_ = srv2.renderBuiltInPrompt(context.Background(), PromptGetParams{Name: name}, Prompt{Name: name, Description: "d"}, []string{"dev"}, nil)
	}

	srv2.SetSecurityContext(pkgctx.NewSecurityContext("ACC-1", []string{"dev"}, []string{"*"}))
	traceCfg := &ServerConfig{}
	traceCfg.MCPServer.Trace.Enabled = true
	srv2.SetConfig(traceCfg)
	_, _ = srv2.handleNotificationInitialized(context.Background(), "notifications/initialized", nil)
	srv2.multiClient.Store(true)
	_, _ = srv2.handleNotificationInitialized(context.Background(), "notifications/initialized", nil)

	srv2.operationTracker = NewOperationTracker()
	_, opCleanup := srv2.operationTracker.StartOperation("req-9", "tools/call", context.Background())
	defer opCleanup()
	_, _ = srv2.handleNotificationCancelled(context.Background(), "notifications/cancelled", json.RawMessage(`{bad`))
	_, _ = srv2.handleNotificationCancelled(context.Background(), "notifications/cancelled", json.RawMessage(`{"requestId":"req-9","reason":"client_shutdown"}`))

	if _, err := srv2.handleEventsSubscribe(context.Background(), "events/subscribe", json.RawMessage(`{bad`)); err == nil {
		t.Fatalf("expected invalid params error")
	}
	_ = expandSubscribeEventTypes([]string{
		string(EventTypeTaskWaker), string(EventTypeTaskWakerDot),
		string(EventTypeLifecycleEvent), string(EventTypeLifecycleEventUnderscore),
	})
	_ = expandSubscribeEventTypes(nil)
	_, _ = srv2.handleEventsSubscribe(context.Background(), "events/subscribe", json.RawMessage(`{"eventTypes":["action.required"],"clientId":"`+ideProxySubscriberClientID+`"}`))
	_, _ = srv2.handleEventsSubscribe(context.Background(), "events/subscribe", json.RawMessage(`{"eventTypes":["action.required"]}`))
}

func TestSchemaInitCLIBridgeAndAccessControl_FinalPush(t *testing.T) {
	srv := NewServer()
	srv.traceWriter = io.Discard

	srv.RegisterSchemaHandler("schema://custom/", func(_ *Server, uri string) (any, error) {
		return map[string]any{"uri": uri}, nil
	}, true)
	if res, err := srv.handleSchemaResource("schema://custom/foo"); err != nil || res.(map[string]any)["uri"] != "schema://custom/foo" {
		t.Fatalf("expected prefix schema handler hit, got %v %v", res, err)
	}
	if _, err := srv.handleSchemaResource("schema://cli"); err == nil {
		t.Fatalf("expected error when rootCommand is nil")
	}
	rootCmd := &cobra.Command{Use: "zqk", Short: "root"}
	subCreate := &cobra.Command{
		Use: "create", Short: "create obj", Long: "long create",
		Annotations: map[string]string{"permissions": "write:backlog_item", "roles": "developer"},
		Run:         func(*cobra.Command, []string) {},
	}
	subHidden := &cobra.Command{Use: "secret", Hidden: true, Run: func(*cobra.Command, []string) {}}
	objCmd := &cobra.Command{Use: "object", Short: "obj"}
	objCmd.AddCommand(subCreate, subHidden)
	rootCmd.AddCommand(objCmd)
	srv.SetRootCommand(rootCmd)

	for _, uri := range []string{"schema://registry", "schema://cli", "schema://common_fields", "schema://object/backlog_item"} {
		if _, err := srv.handleSchemaResource(uri); err != nil {
			t.Fatalf("handleSchemaResource(%s) failed: %v", uri, err)
		}
	}
	if _, err := srv.handleSchemaResource("schema://object/nonexistent_kind_xyz"); err == nil {
		t.Fatalf("expected unknown kind error")
	}
	if _, err := srv.handleSchemaResource("schema://unknown"); err == nil {
		t.Fatalf("expected unknown schema URI error")
	}

	cs := &mcpConnectionState{}
	ctx := withMCPConnectionState(context.Background(), cs)
	srv.configureClientCapabilitiesWithContext(ctx, InitializeParams{Capabilities: map[string]any{capabilityAllowedFormats: []any{"json", 123}}})
	srv.configureClientCapabilitiesWithContext(ctx, InitializeParams{Capabilities: map[string]any{capabilityAllowedFormats: "json, yaml"}})
	allowCfg := &ServerConfig{}
	allowCfg.MCPServer.Security.AllowedFormats = []string{"json"}
	allowCfg.MCPServer.Tools.Allowlist = []string{"zqk_echo"}
	srv.SetConfig(allowCfg)
	srv.configureClientCapabilitiesWithContext(ctx, InitializeParams{})
	srv.applyToolFilteringAndVerify(0, 0, 0)
	srv.registerToolsOnly(pkgctx.NewSystemSecurityContext())

	discovered := DiscoverCLICommands(rootCmd)
	if len(discovered) == 0 || GetCLIBridgeStats() == 0 {
		t.Fatalf("expected discovered CLI commands")
	}
	_ = FilterCommandsByPermissions(nil, nil)
	_ = FilterCommandsByPermissions(discovered, pkgctx.NewSecurityContext("u1", []string{"developer"}, []string{"write:*"}))
	_ = ConvertCommandToMCPTool(&DiscoveredCommand{Path: "object update backlog_item", Short: "upd"})
	_ = hasPermission(&DiscoveredCommand{}, nil)
	_ = hasPermission(&DiscoveredCommand{}, pkgctx.NewSecurityContext("u1", []string{"viewer"}, []string{"read:goal"}))
	_ = hasPermission(&DiscoveredCommand{Roles: []string{"admin"}}, pkgctx.NewSecurityContext("u1", []string{"viewer"}, nil))
	_ = hasPermission(&DiscoveredCommand{Permissions: []string{"read:goal"}}, pkgctx.NewSecurityContext("u1", []string{"viewer"}, []string{"*"}))
	_ = matchesPermissionPattern("nocolon", "read:*")
	_ = matchesPermissionPattern("a:b:c", "a:*")
	_ = matchesPermissionPattern("read:goal", "read:goal")
	_ = matchesPermissionPattern("read:goal", "write:goal")
	updateObjectCount(map[string]any{"count": float64(5)}, 2)
	updateObjectCount(map[string]any{"count": 5}, 2)
	_ = applyObjectAccessControl(map[string]any{"id": "1"}, nil, nil)
	_ = RegisterCLIToolsWithRootCommandAndConfig(srv, nil, nil, "", nil)
	logCLIToolRegistration(srv, nil, 1, 1, 1)
}

func TestWakerStream_FinalPush(t *testing.T) {
	srv := NewServer()
	reg := lifecycle.NewJobWakerRegistry()
	tmp := t.TempDir()
	streamer := NewWakerEventStreamer(
		srv,
		WithJobWakerRegistry(reg),
		WithProjectRoot(tmp),
		WithWAL(nil),
		WithPollInterval(50*time.Millisecond),
		WithBufferSize(16),
		WithDedupWindow(2*time.Second),
	)
	if err := streamer.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := streamer.Start(context.Background()); err == nil {
		t.Fatalf("expected already running error")
	}
	if !streamer.IsRunning() {
		t.Fatalf("expected IsRunning true")
	}
	streamer.handleLifecycleEvent(nil)

	staleTime := time.Now().Add(-2 * time.Minute)
	streamer.recentMu.Lock()
	for i := 0; i < 505; i++ {
		streamer.recentEvents[string(rune(i+1000))] = staleTime
	}
	streamer.recentMu.Unlock()

	ev := &lifecycle.LifecycleEvent{
		Kind:        objects.KindBacklogItem,
		ID:          "BLI-1",
		EventType:   lifecycle.EventTypeStatusTransition,
		FromStatus:  "planned",
		ToStatus:    "in_progress",
		CriterionID: "CRIT-1",
		TargetKind:  "goal",
		TargetID:    "GOAL-1",
		FieldName:   "status",
		Scope:       map[string]string{"plan": "s1"},
	}
	streamer.handleLifecycleEvent(ev)
	streamer.handleLifecycleEvent(ev)
	streamed, dropped := streamer.Stats()
	if streamed < 1 || dropped < 1 {
		t.Fatalf("expected streamed>=1 and dropped>=1, got %d/%d", streamed, dropped)
	}
	for _, et := range []lifecycle.EventType{
		lifecycle.EventTypeSchedulerCallback,
		lifecycle.EventTypeCriterionSatisfied,
		lifecycle.EventTypeStatusTransition,
		lifecycle.EventType("other"),
	} {
		if msg := formatWakerMessage(&lifecycle.LifecycleEvent{EventType: et, Kind: "k", ID: "id", CriterionID: "c"}); msg == "" {
			t.Fatalf("expected non-empty waker message")
		}
	}
	streamer.Stop()
	streamer.Stop()
	if AttachZeroIdleWakerStream(nil, tmp) != nil {
		t.Fatalf("expected nil streamer for nil server")
	}
}

func TestProxyAndSessionHelpers_FinalPush(t *testing.T) {
	if isConnRefused(nil) {
		t.Fatalf("expected false for nil error")
	}
	if !isConnRefused(&net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}) {
		t.Fatalf("expected true for wrapped ECONNREFUSED")
	}
	if !isConnRefused(&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}) {
		t.Fatalf("expected true for direct ECONNREFUSED")
	}
	if !isConnRefused(errors.New("dial tcp: connection refused")) {
		t.Fatalf("expected true for text connection refused")
	}

	badInit := []byte(`{bad-json`)
	if string(StampIDEInitializeClientInfo(badInit)) != string(badInit) {
		t.Fatalf("invalid json message should be unchanged")
	}
	stamped := StampIDEInitializeClientInfo([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"bot"}}}`))
	if !strings.Contains(string(stamped), ideProxySubscriberClientID) {
		t.Fatalf("expected stamped clientInfo, got %s", string(stamped))
	}

	var nilProxy *ProxyDaemon
	nilProxy.ensureIDEEventSubscription()

	var stdoutBuf bytes.Buffer
	p := NewProxyDaemon("127.0.0.1:0", logging.GetLoggerFromProfile(DefaultLoggingProfile))
	p.stdout = &stdoutBuf
	p.ensureIDEEventSubscription()
	c1, c2 := net.Pipe()
	drainDone := make(chan struct{})
	var drainBytes atomic.Int64
	goroutinelabels.NewGoroutine("test_proxy_drain", "drain pipe").StartSimple(func() {
		defer close(drainDone)
		buf := make([]byte, 512)
		n, _ := c2.Read(buf)
		drainBytes.Add(int64(n))
	})
	p.conn = c1
	p.ensureIDEEventSubscription()
	_ = c1.Close()
	_ = c2.Close()
	<-drainDone
	if !p.ideSubscribed.Load() || drainBytes.Load() == 0 {
		t.Fatalf("expected IDE subscription written to pipe")
	}
	p.ideSubscribed.Store(false)
	p.ensureIDEEventSubscription()

	p.replyDaemonUnavailable([]byte(`{bad`), nil)
	p.replyDaemonUnavailable([]byte(`{"jsonrpc":"2.0","id":null,"method":"ping"}`), nil)
	p.replyDaemonUnavailable([]byte(`{"jsonrpc":"2.0","id":42,"method":"ping"}`), nil)
	if !strings.Contains(stdoutBuf.String(), "MCP daemon unavailable") {
		t.Fatalf("expected daemon unavailable reply, got %s", stdoutBuf.String())
	}
}

func TestClientEventContextTraceAndLoopback_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	dirTarget := filepath.Join(tmp, "trace_dir")
	if err := fileutil.EnsureDir(dirTarget); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	tcfg := &ServerConfig{}
	tcfg.MCPServer.Trace.File = dirTarget
	w, closer := openTraceWriter(tcfg, tmp)
	if w != os.Stderr || closer != nil {
		t.Fatalf("expected stderr fallback when trace path is directory")
	}

	var nilCEC *ClientEventContext
	if nilCEC.GetClientEventContextStats() != 0 {
		t.Fatalf("expected 0 stats on nil ClientEventContext")
	}
	cec := NewClientEventContext(nil)
	if cec.CanRecord() || cec.GetClientID() != "" || cec.GetSequenceID() != "" {
		t.Fatalf("expected nil-server ClientEventContext unable to record")
	}
	t.Setenv("ZQK_MCP_TIMEOUT", "45")
	if mcpResponseTimeout() != 45*time.Second {
		t.Fatalf("expected 45s timeout from integer env")
	}
	t.Setenv("ZQK_MCP_TIMEOUT", "2s")
	if mcpResponseTimeout() != 2*time.Second {
		t.Fatalf("expected 2s timeout from duration env")
	}
	if !IsLoopbackAddr("localhost:8080") || IsLoopbackAddr("0.0.0.0:8080") || IsLoopbackAddr("example.com:8080") {
		t.Fatalf("unexpected IsLoopbackAddr behavior")
	}
	if !SessionLeaseExpired("", time.Minute, time.Now()) || !SessionLeaseExpired("bad-time", time.Minute, time.Now()) || SessionLeaseExpired("bad-time", 0, time.Now()) {
		t.Fatalf("unexpected SessionLeaseExpired behavior")
	}
	var nilSrv *Server
	if !nilSrv.GetSessionLastActivityAt().IsZero() || nilSrv.CurrentSessionLeaseExpired(time.Minute) {
		t.Fatalf("unexpected nil Server session lease behavior")
	}
}

func startMockProxyRPCServer(t *testing.T, replyForMethod func(method string) string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var connsMu sync.Mutex
	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("test_mock_proxy_srv", "serve mock proxy rpc").StartSimple(func() {
		defer wg.Done()
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			connsMu.Lock()
			conns = append(conns, conn)
			connsMu.Unlock()
			wg.Add(1)
			goroutinelabels.NewGoroutine("test_mock_proxy_conn", "handle mock proxy conn").StartSimple(func() {
				defer wg.Done()
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					line, rErr := br.ReadBytes('\n')
					if rErr != nil {
						return
					}
					var req struct {
						Method string `json:"method"`
					}
					_ = json.Unmarshal(line, &req)
					if req.Method == "notifications/event" {
						continue
					}
					resp := replyForMethod(req.Method)
					if resp != "" {
						_, _ = conn.Write([]byte(resp + "\n"))
					}
				}
			})
		}
	})
	return ln.Addr().String(), func() {
		_ = ln.Close()
		connsMu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		connsMu.Unlock()
		wg.Wait()
	}
}

func TestProxyRPCAndProbes_FinalPush(t *testing.T) {
	var nilP *ProxyDaemon
	nilP.SetProjectRoot("/x")
	nilP.SetDaemonToken("t")
	if nilP.WithTLS(ClientTLSOptions{}) != nil || nilP.resolveDaemonToken() != "" {
		t.Fatalf("unexpected nil ProxyDaemon helper behavior")
	}
	if s, f, r := nilP.GetProxyDaemonStats(); s != 0 || f != 0 || r != 0 {
		t.Fatalf("expected zero stats on nil ProxyDaemon")
	}
	if _, err := nilP.dialDaemon(context.Background(), time.Millisecond); err == nil {
		t.Fatalf("expected error dialing nil ProxyDaemon")
	}

	var mode atomic.Int32
	addr, stop := startMockProxyRPCServer(t, func(method string) string {
		if method == "initialize" {
			return `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`
		}
		if method == "system/diagnostics" {
			return `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`
		}
		switch mode.Load() {
		case 0:
			return `{"jsonrpc":"2.0","id":2,"result":{"subscriberCount":3}}`
		case 1:
			return `{"jsonrpc":"2.0","id":2,"result":{}}`
		case 2:
			return `{"jsonrpc":"2.0","id":2,"result":{"subscriberCount":"bad"}}`
		case 3:
			return `{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"rpc fail"}}`
		default:
			return `{not-json`
		}
	})
	defer stop()

	p := NewProxyDaemon(addr, logging.GetLoggerFromProfile(DefaultLoggingProfile))
	p.SetProjectRoot(t.TempDir())
	p.SetDaemonToken("tok-123")
	_ = p.WithTLS(ClientTLSOptions{})
	if !p.ProbeDaemonAndSync(time.Second) || !p.IsDaemonAlive() || p.GetTCPAddr() != addr {
		t.Fatalf("expected live proxy probe")
	}
	if err := p.PublishDaemonEvent(context.Background(), "hi", "a1", "e1"); err != nil {
		t.Fatalf("PublishDaemonEvent failed: %v", err)
	}
	if diag, err := p.QueryDiagnostics(context.Background()); err != nil || diag["ok"] != true {
		t.Fatalf("QueryDiagnostics failed: %v %v", diag, err)
	}
	if n, err := p.QueryEventsSubscriberCount(context.Background()); err != nil || n != 3 {
		t.Fatalf("expected subscriberCount 3, got %d %v", n, err)
	}
	for _, m := range []int32{1, 2, 3, 4} {
		mode.Store(m)
		if _, err := p.QueryEventsSubscriberCount(context.Background()); err == nil {
			t.Fatalf("expected error for mode %d", m)
		}
	}
	tokMsg := attachDaemonTokenToInitializeMsg([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`), "tok-123")
	if !strings.Contains(string(tokMsg), "tok-123") {
		t.Fatalf("expected token attached")
	}
}

func TestClientReadLoopAndSandboxPipelines_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := fileutil.EnsureDir(filepath.Join(tmp, ".sandbox")); err != nil {
		t.Fatalf("EnsureDir .sandbox: %v", err)
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	clientTr := NewDefaultTransport()
	srvTr := NewDefaultTransport()
	client := NewClient(s2cR, c2sW, clientTr)
	client.SetTracker(telemetry.NewTracker(logging.GetLoggerFromProfile(DefaultLoggingProfile)))

	srvDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test_client_loop", "respond to client rpc").StartSimple(func() {
		defer close(srvDone)
		br := bufio.NewReader(c2sR)
		bw := bufio.NewWriter(s2cW)
		// Send malformed JSON first to cover readLoop unmarshal continue.
		_ = srvTr.WriteMessage(bw, []byte(`{not-json`), &MessageFormat{IsRawJSON: false})
		for {
			raw, fmtOut, err := srvTr.ReadMessage(br)
			if err != nil {
				return
			}
			var req JSONRPCRequest
			_ = json.Unmarshal(raw, &req)
			var body []byte
			switch req.Method {
			case "initialize":
				body = []byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`)
			case "notifications/initialized":
				continue
			case "tools/list":
				body = []byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`)
			case "tools/call":
				if strings.Contains(string(req.Params), "fail_tool") {
					body = []byte(`{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"bad"}]}}`)
				} else {
					body = []byte(`{"jsonrpc":"2.0","id":4,"result":{"isError":false,"content":[{"type":"text","text":"ok-val"}]}}`)
				}
			}
			if len(body) > 0 {
				_ = srvTr.WriteMessage(bw, body, fmtOut)
			}
		}
	})

	ctx := context.Background()
	if _, err := client.Initialize(ctx, InitializeParams{ProtocolVersion: "2024-11-05"}); err != nil {
		t.Fatalf("Client.Initialize failed: %v", err)
	}
	if err := client.Initialized(ctx); err != nil {
		t.Fatalf("Client.Initialized failed: %v", err)
	}
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("Client.ListTools failed: %v", err)
	}
	if _, err := client.CallTool(ctx, "fail_tool", nil); err == nil {
		t.Fatalf("expected error from fail_tool")
	}
	if out, err := client.CallTool(ctx, "ok_tool", nil); err != nil || string(out) != "ok-val" {
		t.Fatalf("expected ok-val, got %q %v", string(out), err)
	}
	_ = client.Close()
	_ = c2sW.Close()
	_ = s2cR.Close()
	_ = s2cW.Close()
	<-srvDone

	var outBuf, errBuf bytes.Buffer
	_ = runSandboxPipeline(ctx, nil, nil, tmp, &outBuf, &errBuf)
	_ = runSandboxPipeline(ctx, []sandboxCommandSegment{{}}, nil, tmp, &outBuf, &errBuf)
	_ = runSandboxPipeline(ctx, []sandboxCommandSegment{{tokens: []string{"echo", "hi"}}, {}}, nil, tmp, &outBuf, &errBuf)
	_ = runSandboxPipeline(ctx, []sandboxCommandSegment{
		{tokens: []string{"echo", "hi"}},
		{tokens: []string{"nonexistent-sandbox-bin-xyz-999"}},
	}, nil, tmp, &outBuf, &errBuf)
	_ = executeSandboxSegments(ctx, []sandboxCommandSegment{
		{tokens: []string{"nonexistent-sandbox-bin-xyz-999"}, nextOp: opOr},
		{tokens: []string{"echo", "fallback"}, nextOp: opAnd},
		{tokens: []string{"echo", "after"}},
	}, nil, tmp, &outBuf, &errBuf)
}

func TestInstallObserverChatAndWakerEdges_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)

	// Directory at .cursor/mcp.json triggers InstallToIDE error branch in InstallProjectForVendors.
	if err := fileutil.EnsureDir(filepath.Join(tmp, ".cursor", "mcp.json")); err != nil {
		t.Fatalf("mkdir mcp.json dir: %v", err)
	}
	if res, err := InstallProjectForVendors(tmp, []string{"cursor"}, false, logger); err != nil || len(res.Targets) == 0 {
		t.Fatalf("expected failed target record, got %+v %v", res, err)
	}

	// Valid install with a stable binary candidate exercises install.go:187-193 & 496-498.
	tmp2 := t.TempDir()
	cands := paths.StableBinaryCandidates(tmp2)
	if len(cands) > 0 {
		if err := fileutil.EnsureDir(filepath.Dir(cands[0])); err != nil {
			t.Fatalf("mkdir stable cand dir: %v", err)
		}
		if err := fileutil.WriteExecutableFile(cands[0], []byte("#!/bin/sh\necho ok\n")); err != nil {
			t.Fatalf("write stable cand: %v", err)
		}
	}
	if _, err := InstallProjectForVendors(tmp2, []string{"cursor"}, false, logger); err != nil {
		t.Fatalf("InstallProjectForVendors tmp2 failed: %v", err)
	}

	// Observer cached tips path (tools_observer.go:292-298).
	tipsPath := paths.ObserverTipsPath(tmp)
	if err := fileutil.EnsureDir(filepath.Dir(tipsPath)); err != nil {
		t.Fatalf("mkdir tips dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(tipsPath, []byte(`["tip alpha","tip beta"]`)); err != nil {
		t.Fatalf("write tips: %v", err)
	}
	out, err := handleObserverRequestGuidanceForAgent(context.Background(), tmp, "agent-1", map[string]any{"query": "help"})
	if err != nil || !strings.Contains(out.(string), "tip alpha") {
		t.Fatalf("expected cached tips in guidance, got %v %v", out, err)
	}

	// Empty projectRoot fallback via Getwd in HandleIdeBridgeRequest & HandleChatInject.
	if _, err := HandleIdeBridgeRequest(context.Background(), nil, map[string]any{"command": "zqk.reload"}, ""); err != nil {
		t.Fatalf("HandleIdeBridgeRequest cwd fallback failed: %v", err)
	}
	if _, err := HandleChatInject(context.Background(), nil, map[string]any{"message": "hi"}, ""); err == nil {
		t.Fatalf("expected auth error after cwd resolution in HandleChatInject")
	}

	// WakerEventStreamer edge branches.
	srv := NewServer()
	s := NewWakerEventStreamer(srv, WithJobWakerRegistry(nil), WithPollInterval(0))
	if s.resolveWAL() != nil {
		t.Fatalf("expected nil WAL when no project root or WAL configured")
	}
	var nilParentCtx context.Context
	if err := s.Start(nilParentCtx); err != nil {
		t.Fatalf("Start(nil) failed: %v", err)
	}
	s.runWALPoller(nil, walutil.ReplayCursor{})
	s.Stop()
	if sanitizeUsername("!!!   @@@") != "" || sanitizeUsername("Alice_1-2!") != "Alice_1-2" {
		t.Fatalf("unexpected sanitizeUsername behavior")
	}
}

func TestSessionQueueMetricsConfigAndInitEdges_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	srv := NewServer()
	srv.traceWriter = io.Discard
	srv.SetCurrentSessionID("MCP-SESS-FAIL")
	runnerCalled := make(chan struct{}, 2)
	srv.SetInProcessCLIRunner(func(context.Context, string, []string) (any, error) {
		runnerCalled <- struct{}{}
		return nil, errors.New("cli fail")
	})
	TouchSessionLastActivity(srv)
	<-runnerCalled
	MarkSessionDisconnected(srv)
	<-runnerCalled

	shm := NewShutdownHookManager()
	_ = shm.OrderShutdown()
	_ = shm.OrderShutdown()

	sub := NewMCPEventSubscriber("s1", []EventType{EventTypeToolStarted}, func([]byte) error { return nil }, time.Minute)
	if sub.SendEvent(&Event{Type: EventTypeToolStarted, Fields: map[string]any{"bad": make(chan int)}}) {
		t.Fatalf("expected false on unmarshalable event")
	}

	dh := NewDurationHistogram(2)
	for i := 0; i < 4; i++ {
		dh.RecordDuration(time.Duration(i+1) * time.Millisecond)
	}

	if _, err := resolveAccountEnforcementPermissions("ACC-1", tmp, []string{"no_such_role_xyz"}, nil); err == nil {
		t.Fatalf("expected error when role has no permissions")
	}
	if expandEnvVars("{$UNSET_VAR_XYZ}") != "{$UNSET_VAR_XYZ}" {
		t.Fatalf("unexpected expandEnvVars result")
	}

	var qBuf bytes.Buffer
	q := NewMessageQueue(bufio.NewWriter(&qBuf), &MessageFormat{IsRawJSON: true}, DefaultQueueConfig())
	q.SetCoordinator(&stubAdapterCoordinator{}, context.Background())
	q.updateMetrics()
	q.UpdateWriter(nil, nil)
	if err := q.writeMessage(&QueuedMessage{Data: []byte(`{}`), Format: &MessageFormat{IsRawJSON: true}}); err == nil {
		t.Fatalf("expected writer released error")
	}
	if q.isWriteErrorFatal(errors.New("writer released")) {
		t.Fatalf("writer released should not be fatal")
	}
	q.Stop()
}

func TestConfigSecurityPromptsAndBootstrapEdges_FinalPush(t *testing.T) {
	tmp := t.TempDir()
	srvCEC := NewServer()
	srvCEC.currentSequenceID = "seq-refresh"
	cec := NewClientEventContext(srvCEC)
	cec.Compute()
	srvCEC.clientID = "cli-refresh"
	cec.RecordEvent("test_ev", nil)

	roCfg := &ServerConfig{}
	roCfg.MCPServer.ExposedCommands = []string{"object create"}
	roCfg.MCPServer.Security.RequireWritePermission = true
	if passesConfigAndWritePolicy("object create", roCfg, pkgctx.NewSecurityContext("u", []string{"viewer"}, []string{"read:*"})) {
		t.Fatalf("expected write policy denial")
	}

	// Onboarding prompts storage spec with invalid empty prompt name hits prompts.go:55-58.
	srvP := NewServer()
	srvP.traceWriter = io.Discard
	srvP.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *mcpQueryStorageContext, any) (any, error) {
			return map[string]any{
				"objects": []map[string]any{
					{
						"id":     "SPEC-1",
						"name":   "onboarding_prompts",
						"status": "active",
						"prompts": []any{
							map[string]any{"name": ""},
						},
					},
				},
			}, nil
		},
	}
	RegisterOnboardingPrompts(srvP)

	// runParallelToolAndResourceBootstrap with nil secCtx and rootCmd triggers bootstrapCLITools error log (server_init_helpers.go:843-849).
	srvBoot := NewServer()
	srvBoot.traceWriter = io.Discard
	srvBoot.SetProjectRoot(tmp)
	srvBoot.SetRootCommand(&cobra.Command{Use: "zqk"})
	srvBoot.runParallelToolAndResourceBootstrap(nil)
}

func TestCLIBridgeSchemaAndExecEdges_Over95(t *testing.T) {
	tmp := t.TempDir()
	cmd := &cobra.Command{Use: "cmd <req_arg> [opt_arg]", Short: "short"}
	cmd.Flags().Bool("flag-bool", true, "bool flag")
	cmd.Flags().Int("flag-int", 3, "int flag")
	cmd.Flags().String("flag-str", "abc", "str flag")
	cmd.Flags().StringSlice("flag-slice", nil, "slice flag")
	cmd.Flags().Duration("flag-dur", time.Second, "dur flag")
	cmd.Flags().String("flag-hidden", "", "hidden")
	_ = cmd.Flags().MarkHidden("flag-hidden")
	tool := ConvertCommandToMCPTool(&DiscoveredCommand{Path: "object create", Short: "s", Command: cmd})
	if tool.Name == "" {
		t.Fatalf("expected non-empty tool name")
	}

	if sanitizeToolName("cmd <a,b> [--opt] | sub") != "cmd_sub" {
		t.Fatalf("unexpected sanitizeToolName basic output")
	}
	longMulti := sanitizeToolName("group_alpha_bravo_charlie_delta_echo_foxtrot_golf_hotel_india")
	if len(longMulti) > 53 {
		t.Fatalf("expected multi-part tool name <= 53, got %d", len(longMulti))
	}
	longSingle := sanitizeToolName(strings.Repeat("x", 65))
	if len(longSingle) != 53 {
		t.Fatalf("expected single-part tool name == 53, got %d", len(longSingle))
	}

	srv := NewServer()
	srv.traceWriter = io.Discard
	secCtx := pkgctx.NewSystemSecurityContext()
	if err := RegisterCLITools(srv, secCtx, tmp); err == nil {
		t.Fatalf("expected nil root command error from RegisterCLITools")
	}
	if _, err := executeCLICommandWithContext(context.Background(), map[string]any{}, nil, tmp, nil); err == nil {
		t.Fatalf("expected nil security context error")
	}
	srv.SetInProcessCLIRunner(func(context.Context, string, []string) (any, error) {
		return map[string]any{"id": "OBJ-1"}, nil
	})
	pc := NewPermissionCache(nil)
	res, err := executeCLICommandWithContextForServer(context.Background(), map[string]any{"_command_path": "system status"}, secCtx, tmp, pc, srv)
	if err != nil || res == nil {
		t.Fatalf("expected in-process runner success, got %v %v", res, err)
	}
	if err := bootstrapCLIToolsForServerWithConfig(srv, nil, secCtx, tmp, nil); err == nil {
		t.Fatalf("expected nil root command error")
	}
	if err := bootstrapCLIToolsForServerWithConfig(srv, cmd, nil, tmp, nil); err == nil {
		t.Fatalf("expected nil secCtx error")
	}
	if err := RegisterCLIToolsWithRootCommand(srv, cmd, secCtx, tmp); err != nil {
		t.Fatalf("RegisterCLIToolsWithRootCommand failed: %v", err)
	}
	logMCPCLIDiagnostic("bin/zqk", tmp, []string{"status"}, 2*time.Second, strings.Repeat("e", 600), errors.New("boom"))
}

func TestProxyTLSInitAndStartLoop_Over95(t *testing.T) {
	logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)
	p := NewProxyDaemon("127.0.0.1:0", logger)
	p.ensureTransports()
	if err := p.writeDaemonJSONRPC(bufio.NewWriter(io.Discard), map[string]any{"bad": make(chan int)}, "op"); err == nil {
		t.Fatalf("expected marshal error")
	}
	if err := p.writeDaemonJSONRPC(bufio.NewWriter(failingWriteCloser{err: errors.New("wfail")}), map[string]any{"a": 1}, "op"); err == nil {
		t.Fatalf("expected write error")
	}

	tlsOpts := ClientTLSOptions{CAFile: "ca.pem"}
	for _, line := range []string{"{bad-json\n", `{"jsonrpc":"2.0","id":1,"error":{"message":"tls fail"}}` + "\n"} {
		if err := p.initializeRPCConn(bufio.NewReader(strings.NewReader(line)), bufio.NewWriter(io.Discard), tlsOpts); err == nil {
			t.Fatalf("expected initializeRPCConn error for %q", line)
		}
	}
	if err := p.initializeRPCConn(bufio.NewReader(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{}}`+"\n")), bufio.NewWriter(io.Discard), tlsOpts); err != nil {
		t.Fatalf("expected initializeRPCConn success, got %v", err)
	}

	c1, c2 := net.Pipe()
	p.conn = c1
	if err := p.tryConnectOnce(false); err != nil {
		t.Fatalf("expected nil when already connected: %v", err)
	}
	_ = c1.Close()
	_ = c2.Close()

	cancCtx, canc := context.WithCancel(context.Background())
	canc()
	if err := p.Start(cancCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled error from Start, got %v", err)
	}

	addr, stop := startMockProxyRPCServer(t, func(method string) string {
		if method == "initialize" {
			return `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`
		}
		return `{"jsonrpc":"2.0","id":2,"result":{}}`
	})
	defer stop()

	stdioInput := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"clientInfo\":{\"name\":\"bot\"}}}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\",\"params\":{}}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"ping\",\"params\":{}}\n"
	pRun := NewProxyDaemon(addr, logger)
	pRun.stdin = strings.NewReader(stdioInput)
	pRun.stdout = io.Discard
	pRun.SetDaemonToken("tok-abc")
	runCtx, runCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer runCancel()
	if err := pRun.Start(runCtx); err != nil {
		t.Fatalf("Start loop failed: %v", err)
	}
	runCancel()
	pRun.mu.Lock()
	if pRun.conn != nil {
		_ = pRun.conn.Close()
	}
	pRun.mu.Unlock()
}

func TestVerificationToolPGMAndTruncate_Over95(t *testing.T) {
	tmpBin := t.TempDir()
	fakeGo := filepath.Join(tmpBin, "go")
	script := "#!/bin/sh\n" +
		"case \"$2\" in\n" +
		"  truncate) printf '%4100s' '' ; exit 0 ;;\n" +
		"  fail) echo failed ; exit 1 ;;\n" +
		"  killme) exec sleep 30 ;;\n" +
		"esac\n"
	if err := fileutil.WriteExecutableFile(fakeGo, []byte(script)); err != nil {
		t.Fatalf("write fake go: %v", err)
	}
	t.Setenv("PATH", tmpBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	waitIdle := func(pgm *ProcessGroupManager, wantSubprocs bool) {
		t.Helper()
		tk := time.NewTicker(5 * time.Millisecond)
		defer tk.Stop()
		dl := time.NewTimer(3 * time.Second)
		defer dl.Stop()
		for {
			st := pgm.GetStatus()
			if wantSubprocs && st.SubprocessCount > 0 {
				return
			}
			if !wantSubprocs && st.GoroutineCount == 0 && st.SubprocessCount == 0 {
				return
			}
			select {
			case <-tk.C:
			case <-dl.C:
				t.Fatalf("timed out waiting for pgm state (wantSubprocs=%v, status=%+v)", wantSubprocs, st)
			}
		}
	}

	srv := NewServer()
	srv.SetProjectRoot(tmpBin)
	pgm := srv.GetProcessGroupManager()
	for _, target := range []string{"truncate", "fail"} {
		if _, err := srv.handleAgentTriggerVerificationTool(context.Background(), map[string]any{objects.FieldKeyTarget: target}); err != nil {
			t.Fatalf("trigger(%s): %v", target, err)
		}
		waitIdle(pgm, false)
	}

	if _, err := srv.handleAgentTriggerVerificationTool(context.Background(), map[string]any{objects.FieldKeyTarget: "killme"}); err != nil {
		t.Fatalf("trigger(killme): %v", err)
	}
	waitIdle(pgm, true)
	_ = pgm.Shutdown("test_verification_kill")
}
