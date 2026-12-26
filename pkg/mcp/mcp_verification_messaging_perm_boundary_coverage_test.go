package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type captureEventSubscriber struct {
	id   string
	mu   sync.Mutex
	msgs []string
}

func (c *captureEventSubscriber) ID() string { return c.id }
func (c *captureEventSubscriber) EventTypes() []EventType {
	return []EventType{EventTypeActionRequired}
}
func (c *captureEventSubscriber) IsActive() bool { return true }
func (c *captureEventSubscriber) SendEvent(ev *Event) bool {
	c.mu.Lock()
	c.msgs = append(c.msgs, ev.Message)
	c.mu.Unlock()
	return true
}
func (c *captureEventSubscriber) contains(substr string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.msgs {
		if strings.Contains(m, substr) {
			return true
		}
	}
	return false
}

func TestToolsVerification_CovBoundary(t *testing.T) {
	// 1. pgm == nil + empty PATH triggers cmd.Start() failure and no-PGM goroutine branch.
	t.Setenv("PATH", t.TempDir())
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())
	srv.processGroupManager = nil
	sub1 := &captureEventSubscriber{id: "sub-verify-1"}
	srv.GetEventEmitter().Subscribe(sub1)
	defer srv.GetEventEmitter().Unsubscribe(sub1.ID())

	if _, err := srv.handleAgentTriggerVerificationTool(context.Background(), map[string]any{
		objects.FieldKeyTarget: "./pkg/example",
	}); err != nil {
		t.Fatalf("handleAgentTriggerVerificationTool: %v", err)
	}
	testkit.Eventually(t, 5*time.Second, 10*time.Millisecond, func() bool {
		return sub1.contains("FAILED to start")
	})

	// 2. Fake `go` script outputting >4000 bytes exercises truncation branch.
	binDir := t.TempDir()
	longScript := "#!/bin/sh\nawk 'BEGIN{for(i=0;i<5000;i++) printf \"x\"}'\n"
	if err := fileutil.WriteExecutableFile(filepath.Join(binDir, "go"), []byte(longScript)); err != nil {
		t.Fatalf("write fake go: %v", err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")
	srv2 := NewServer()
	srv2.SetProjectRoot(t.TempDir())
	sub2 := &captureEventSubscriber{id: "sub-verify-2"}
	srv2.GetEventEmitter().Subscribe(sub2)
	defer srv2.GetEventEmitter().Unsubscribe(sub2.ID())

	if _, err := srv2.handleAgentTriggerVerificationTool(context.Background(), map[string]any{
		objects.FieldKeyTarget: "./pkg/example",
	}); err != nil {
		t.Fatalf("handleAgentTriggerVerificationTool long output: %v", err)
	}
	testkit.Eventually(t, 5*time.Second, 10*time.Millisecond, func() bool {
		return sub2.contains("(truncated)")
	})
	if pgm := srv2.GetProcessGroupManager(); pgm != nil {
		_ = pgm.Shutdown("cleanup")
	}
}

func TestRoleGuidanceAndPermissionCache_CovBoundary(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// storageRoleLoader and storageCriteriaLoader nil/error/empty branches.
	nilRL := &storageRoleLoader{}
	if _, err := nilRL.LoadRole(ctx, secCtx, "r1"); err == nil {
		t.Fatal("expected nil storage error for LoadRole")
	}
	errStorage := &stubRoleStorage{listFn: func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, any) (any, error) {
		return nil, errors.New("list boom")
	}}
	if roles, err := (&storageRoleLoader{storage: errStorage}).LoadRolesByIDs(ctx, secCtx, []string{"r1"}); err != nil || len(roles) != 0 {
		t.Fatalf("expected empty roles on error skip, got %v err=%v", roles, err)
	}
	if _, err := (&storageRoleLoader{storage: &stubRoleStorage{}}).LoadRole(ctx, secCtx, "r1"); err == nil {
		t.Fatal("expected role not found error")
	}
	nilCL := &storageCriteriaLoader{}
	if _, err := nilCL.LoadCriteria(ctx, secCtx, "c1"); err == nil {
		t.Fatal("expected nil storage error for LoadCriteria")
	}
	if crits, err := (&storageCriteriaLoader{storage: errStorage}).LoadCriteriaByIDs(ctx, secCtx, []string{"c1"}); err != nil || len(crits) != 0 {
		t.Fatalf("expected empty criteria on error skip, got %v err=%v", crits, err)
	}
	if _, err := (&storageCriteriaLoader{storage: &stubRoleStorage{}}).LoadCriteria(ctx, secCtx, "c1"); err == nil {
		t.Fatal("expected criteria not found error")
	}

	// PermissionCache nil receiver, error guards, activate/deactivate events, and access fast paths.
	var nilPC *PermissionCache
	if h, m, inv := nilPC.GetPermissionCacheStats(); h != 0 || m != 0 || inv != 0 {
		t.Fatalf("expected zero stats on nil PermissionCache")
	}
	if err := nilPC.BuildPermissionCache(secCtx); err == nil {
		t.Fatal("expected nil PermissionCache error")
	}
	pc := NewPermissionCache(nil)
	if err := pc.BuildPermissionCache(nil); err == nil {
		t.Fatal("expected nil secCtx error")
	}
	if err := pc.BuildPermissionCache(secCtx); err == nil {
		t.Fatal("expected nil specLoader error")
	}
	pc.SetEventEmitter(NewEventEmitter(4))
	_ = pc.DeactivateUser("ACC-1")
	_ = pc.ActivateUser("ACC-1")
	if ok, _ := pc.HasObjectAccessFast(map[string]any{}, nil); ok {
		t.Fatal("expected nil secCtx denied")
	}
	if ok, _ := pc.HasObjectAccessFast(map[string]any{}, secCtx); !ok {
		t.Fatal("expected missing ID allowed")
	}
	pc.InvalidateObjectAccess("OBJ-1")
	pc.InvalidateUserCache("ACC-1")
	pc.ClearCache()
}

func TestServerMessagingAndCoreSurface_CovBoundary(t *testing.T) {
	// notificationLogLevel & notificationQueuePriority all branches.
	for _, p := range []string{"critical", "high", "low", "other"} {
		if notificationLogLevel(p) == "" {
			t.Fatalf("empty log level for %q", p)
		}
	}
	if notificationQueuePriority("error", "normal") != "high" {
		t.Fatal("expected high priority for error messageType")
	}

	// BroadcastNotification guards: nil server, uninitialized, unmarshalable params, fallback transportWriter.
	var nilSrv *Server
	if nilSrv.BroadcastNotification("m", nil) != 0 {
		t.Fatal("expected 0 on nil server")
	}
	srv := NewServer()
	if srv.BroadcastMessage("hi", "info", "low") != 0 {
		t.Fatal("expected 0 before initialization")
	}
	srv.SetInitialized(true)
	srv.clientInitialized.Store(true)
	var out bytes.Buffer
	bw := bufio.NewWriter(&out)
	srv.transportWriter = bw
	srv.transportFormat = &MessageFormat{IsRawJSON: true}
	if srv.BroadcastNotification("m", map[string]any{"bad": make(chan int)}) != 0 {
		t.Fatal("expected 0 on unmarshalable params")
	}
	if sent := srv.BroadcastMessage("hello", "info", "normal"); sent != 1 {
		t.Fatalf("expected 1 broadcast sent via transportWriter, got %d", sent)
	}
	srv.stopConnectionWriter(bw)

	// tools_core_surface helpers: HandleGrep elicitation, compact format, arg parsers, path escape.
	root := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(root, "sample.go"), []byte("package sample\nfunc HelloCore() {}\n")); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	srv.SetProjectRoot(root)
	if _, err := HandleGrep(context.Background(), srv, map[string]any{}); err == nil {
		t.Fatal("expected elicitation error on empty grep args")
	}
	if res, err := HandleGrep(context.Background(), srv, map[string]any{
		"query": "HelloCore", "format": "compact", "max_count": float64(-1), "max_tokens": -1,
		"ext": []string{".go", " "}, "include": []any{"*.go", " ", 123}, "exclude": "*.md",
	}); err != nil || res == nil {
		t.Fatalf("expected compact grep success, got %v err=%v", res, err)
	}
	if _, err := sanitizeCoreGrepPath(root, "../../etc/passwd"); err == nil {
		t.Fatal("expected path escape error")
	}
	if got := coreToolStringSliceArg(map[string]any{"k": "   "}, "k"); got != nil {
		t.Fatalf("expected nil for whitespace string slice arg, got %v", got)
	}
	if got := coreToolIntArg(map[string]any{"k": 42}, "k", 1); got != 42 {
		t.Fatalf("expected 42, got %d", got)
	}
}
