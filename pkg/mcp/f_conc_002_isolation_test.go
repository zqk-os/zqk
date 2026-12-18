package mcp

import (
	"context"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// F-CONC-002: concurrent multi-client sessions must not clobber each other's secCtx/allowedFormats
// via shared Server fields; effective* helpers resolve per-connection state.
func TestMultiClient_EffectiveSecurityAndFormatsIsolated(t *testing.T) {
	t.Parallel()
	s := NewServer()
	s.multiClient.Store(true)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-SHARED", []string{"admin"}, []string{"*"}))
	s.SetAllowedFormats([]string{"table"})

	csA := newMCPConnectionState()
	csA.setSecurityContext(pkgctx.NewSecurityContext("ACC-A", []string{"developer"}, []string{"read:*"}))
	csA.setAllowedFormats([]string{"json"})
	ctxA := withMCPConnectionState(context.Background(), csA)

	csB := newMCPConnectionState()
	csB.setSecurityContext(pkgctx.NewSecurityContext("ACC-B", []string{"viewer"}, []string{"read:*"}))
	csB.setAllowedFormats([]string{"yaml"})
	ctxB := withMCPConnectionState(context.Background(), csB)

	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("test_fconc002_a", "read connection A").StartSimple(func() {
			defer wg.Done()
			sc := s.effectiveSecurityContext(ctxA)
			if sc == nil || sc.AccountID != "ACC-A" {
				t.Errorf("conn A expected ACC-A, got %#v", sc)
			}
			formats := s.effectiveAllowedFormats(ctxA)
			if len(formats) != 1 || formats[0] != "json" {
				t.Errorf("conn A formats=%v want [json]", formats)
			}
			ok, _ := s.CheckFormatPermission(ctxA, "json")
			if !ok {
				t.Error("conn A should allow json")
			}
		})
		goroutinelabels.NewGoroutine("test_fconc002_b", "read connection B").StartSimple(func() {
			defer wg.Done()
			sc := s.effectiveSecurityContext(ctxB)
			if sc == nil || sc.AccountID != "ACC-B" {
				t.Errorf("conn B expected ACC-B, got %#v", sc)
			}
			formats := s.effectiveAllowedFormats(ctxB)
			if len(formats) != 1 || formats[0] != "yaml" {
				t.Errorf("conn B formats=%v want [yaml]", formats)
			}
		})
	}
	wg.Wait()

	// Shared Server.secCtx must remain the bootstrap value and never leak into multiClient effective lookups.
	if shared, ok := s.GetSecurityContext().(*pkgctx.SecurityContext); !ok || shared.AccountID != "ACC-SHARED" {
		t.Fatalf("shared Server.secCtx clobbered: %#v", s.GetSecurityContext())
	}
	if s.effectiveSecurityContext(context.Background()) != nil {
		t.Fatal("multiClient effectiveSecurityContext must not fall back to shared Server.secCtx")
	}
}

func TestGetQueueConfig_UsesConfigMutex(t *testing.T) {
	t.Parallel()
	s := NewServer()
	cfg := &ServerConfig{}
	cfg.MCPServer.MessageQueue.MaxQueueSize = 7
	cfg.MCPServer.MessageQueue.DropWhenFull = true
	s.SetConfig(cfg)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("test_queue_cfg_read", "GetQueueConfig").StartSimple(func() {
			defer wg.Done()
			qc := s.getQueueConfig()
			if qc.MaxQueueSize != 7 {
				t.Errorf("MaxQueueSize=%d want 7", qc.MaxQueueSize)
			}
		})
		goroutinelabels.NewGoroutine("test_queue_cfg_write", "SetConfig").StartSimple(func() {
			defer wg.Done()
			next := &ServerConfig{}
			next.MCPServer.MessageQueue.MaxQueueSize = 7
			next.MCPServer.MessageQueue.DropWhenFull = true
			s.SetConfig(next)
		})
	}
	wg.Wait()
}
