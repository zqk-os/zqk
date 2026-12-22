package mcp

import (
	"context"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestServer_TypedContracts_GettersSettersAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilServer *Server
	if nilServer.GetRootCommand() != nil {
		t.Fatal("expected nil root command on nil Server")
	}
	if nilServer.GetSecurityContext() != nil {
		t.Fatal("expected nil security context on nil Server")
	}
	if nilServer.GetPermissionCache() != nil {
		t.Fatal("expected nil permission cache on nil Server")
	}
	if nilServer.GetSpecAccessControl() != nil {
		t.Fatal("expected nil spec access control on nil Server")
	}

	s := NewServer()
	rootCmd := &cobra.Command{Use: "zqk"}
	secCtx := pkgctx.NewSecurityContext("ACC-TYPED", []string{"developer"}, []string{"read:*"})
	pc := NewPermissionCache(nil)
	sac := NewSpecAccessControl(nil)

	s.SetRootCommand(rootCmd)
	s.SetSecurityContext(secCtx)
	s.SetPermissionCache(pc)
	s.SetSpecAccessControl(sac)

	if got := s.GetRootCommand(); got != rootCmd {
		t.Fatalf("GetRootCommand() = %v, want %v", got, rootCmd)
	}
	if got := s.GetSecurityContext(); got != secCtx {
		t.Fatalf("GetSecurityContext() = %v, want %v", got, secCtx)
	}
	if got := s.GetPermissionCache(); got != pc {
		t.Fatalf("GetPermissionCache() = %v, want %v", got, pc)
	}
	if got := s.GetSpecAccessControl(); got != sac {
		t.Fatalf("GetSpecAccessControl() = %v, want %v", got, sac)
	}
	if got := s.GetCallerAccountID(); got != "ACC-TYPED" {
		t.Fatalf("GetCallerAccountID() = %q, want %q", got, "ACC-TYPED")
	}
	if got := s.getRateLimitKey(true); got != "ACC-TYPED" {
		t.Fatalf("getRateLimitKey(true) = %q, want %q", got, "ACC-TYPED")
	}
}

func TestServer_TypedContracts_NilGuardsFailClosed(t *testing.T) {
	t.Parallel()

	s := NewServer()
	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-NIL-TEST", []string{"developer"}, []string{"read:*"})

	if _, err := s.handleCLIOntology(); err == nil {
		t.Fatal("expected error from handleCLIOntology when rootCommand is nil")
	}
	if err := bootstrapCLIToolsForServerWithConfig(s, nil, secCtx, "", nil); err == nil {
		t.Fatal("expected error from bootstrapCLIToolsForServerWithConfig when rootCmd is nil")
	}
	if err := bootstrapCLIToolsForServerWithConfig(s, &cobra.Command{Use: "zqk"}, nil, "", nil); err == nil {
		t.Fatal("expected error from bootstrapCLIToolsForServerWithConfig when secCtx is nil")
	}
	if _, err := executeCLICommandWithContextForServer(ctx, map[string]any{"_command_path": "status"}, nil, "", nil, s); err == nil {
		t.Fatal("expected error from executeCLICommandWithContextForServer when secCtx is nil")
	}
	if allowed, reason := s.CheckFormatPermission(ctx, "json"); allowed || reason != "no security context" {
		t.Fatalf("CheckFormatPermission without secCtx = (%v, %q), want (false, %q)", allowed, reason, "no security context")
	}

	pc := NewPermissionCache(nil)
	if err := pc.DeactivateUser("ACC-INACTIVE"); err != nil {
		t.Fatalf("DeactivateUser failed: %v", err)
	}
	s.SetPermissionCache(pc)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-INACTIVE", []string{"admin"}, []string{"*"}))
	if allowed, reason := s.CheckFormatPermission(ctx, "json"); allowed || reason != "user is inactive" {
		t.Fatalf("CheckFormatPermission inactive user = (%v, %q), want (false, %q)", allowed, reason, "user is inactive")
	}
}

func TestServer_TypedContracts_ConcurrentRaceFree(t *testing.T) {
	t.Parallel()

	s := NewServer()
	ctx := context.Background()
	start := make(chan struct{})
	var wg sync.WaitGroup

	const workers = 16
	for i := 0; i < workers; i++ {
		workerID := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_farch008_typed_race", "typed Server fields concurrency").StartSimple(func() {
			defer wg.Done()
			<-start
			for n := 0; n < 30; n++ {
				switch workerID % 4 {
				case 0:
					rootCmd := &cobra.Command{Use: "zqk"}
					rootCmd.Flags().String("field", "", "single field")
					s.SetRootCommand(rootCmd)
					s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-CONC", []string{"developer"}, []string{"read:*"}))
					s.SetPermissionCache(NewPermissionCache(nil))
					s.SetSpecAccessControl(NewSpecAccessControl(nil))
				case 1:
					if rootCmd := s.GetRootCommand(); rootCmd != nil && rootCmd.Use != "zqk" {
						t.Errorf("unexpected rootCmd.Use = %q", rootCmd.Use)
					}
					if sc := s.GetSecurityContext(); sc != nil && sc.AccountID != "ACC-CONC" {
						t.Errorf("unexpected AccountID = %q", sc.AccountID)
					}
				case 2:
					if pc := s.GetPermissionCache(); pc != nil && !pc.IsUserActive("ACC-CONC") {
						t.Errorf("expected ACC-CONC active")
					}
					if sac := s.GetSpecAccessControl(); sac != nil && sac.HasObjectAccess(map[string]any{}, nil) {
						t.Errorf("expected HasObjectAccess with nil secCtx to fail closed")
					}
				default:
					allowed, reason := s.CheckFormatPermission(ctx, "json")
					if !allowed && reason == "" {
						t.Errorf("expected non-empty denial reason")
					}
					if acct := s.GetCallerAccountID(); acct != "" && acct != "ACC-CONC" {
						t.Errorf("unexpected caller account ID %q", acct)
					}
					if key := s.getRateLimitKey(true); key != "global" && key != "ACC-CONC" {
						t.Errorf("unexpected rate limit key %q", key)
					}
					if s.shouldBootstrapCLITools() && s.GetRootCommand() == nil {
						t.Errorf("shouldBootstrapCLITools true with nil root command")
					}
					flags := ExtractFlags(map[string]any{"_command_path": "zqk", "fields": "a=b"}, s)
					if len(flags) == 0 {
						t.Errorf("expected non-empty extracted flags")
					}
				}
			}
		})
	}

	close(start)
	wg.Wait()
}
