package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHandleObserverSearch_findsSymbol(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "pkg", "demo", "demo.go")
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	src := "package demo\n\nfunc UniqueKey() string { return \"\" }\n"
	if err := fileutil.WriteFile(path, []byte(src), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	got, err := HandleObserverSearch(context.Background(), root, map[string]any{
		objects.FieldKeyName: "UniqueKey",
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := got.(string)
	if !strings.Contains(text, "UniqueKey") || !strings.Contains(text, "pkg/demo/demo.go") {
		t.Fatalf("got %q", text)
	}
}

func TestHandleObserverSearch_requiresArg(t *testing.T) {
	t.Parallel()
	if _, err := HandleObserverSearch(context.Background(), t.TempDir(), map[string]any{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestRegisterObserverTools_exposesSearch(t *testing.T) {
	t.Parallel()
	s := NewServer()
	RegisterObserverTools(s)
	name := GetToolName(observerSearchToolSuffix)
	if _, ok := s.tools[name]; !ok {
		t.Fatalf("missing %s", name)
	}
}

func TestHandleObserverRegisterTool(t *testing.T) {
	s := NewServer()
	s.config = &ServerConfig{}
	adminCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())

	args := map[string]any{
		"account_id": "ACC-12345",
		"roles":      []any{"admin"},
		"profile":    "mcp",
	}

	got, err := s.handleObserverRegisterTool(adminCtx, args)
	if err != nil {
		t.Fatal(err)
	}

	text, _ := got.(string)
	if !strings.Contains(text, "Successfully registered agent ACC-12345") {
		t.Fatalf("got %q", text)
	}

	if cfg, ok := s.config.MCPServer.Security.AgentRegistry["ACC-12345"]; !ok {
		t.Fatalf("agent not registered in config")
	} else if cfg.Profile != "mcp" {
		t.Fatalf("expected profile mcp, got %s", cfg.Profile)
	}
}

func TestRegisterObserverTools_exposesRegister(t *testing.T) {
	t.Parallel()
	s := NewServer()
	RegisterObserverTools(s)
	name := GetToolName(observerRegisterToolSuffix)
	if _, ok := s.tools[name]; !ok {
		t.Fatalf("missing %s", name)
	}
}

func TestRegisterObserverTools_exposesRequestGuidance(t *testing.T) {
	t.Parallel()
	s := NewServer()
	RegisterObserverTools(s)
	name := GetToolName(observerRequestGuidanceToolSuffix)
	if _, ok := s.tools[name]; !ok {
		t.Fatalf("missing %s", name)
	}
}

func TestHandleObserverRequestGuidance(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	authCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-AGENT-SWARM-1", []string{"developer"}, []string{"read:*", "write:agent_task"}))
	res, err := HandleObserverRequestGuidance(authCtx, root, map[string]any{
		"query":   "Where should I write the CEF evaluation findings?",
		"task_id": "BLI-TEST-001",
		"context": "Attempted to create eval_finding kind and got an error",
	})
	if err != nil {
		t.Fatalf("HandleObserverRequestGuidance error: %v", err)
	}

	text, ok := res.(string)
	if !ok {
		t.Fatalf("expected string response, got %T", res)
	}

	if !strings.Contains(text, "Observer Coach Guidance") {
		t.Errorf("missing header in %s", text)
	}
	if !strings.Contains(text, "docs/eval/*.md") {
		t.Errorf("missing deliverable guidance in %s", text)
	}
}

func TestHandleObserverRegisterTool_DeniesUnprivilegedCaller(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	args := map[string]any{
		"account_id": "ACC-EVIL-ADMIN",
		"roles":      []any{"admin"},
		"profile":    "mcp",
	}

	t.Run("nil security context denied", func(t *testing.T) {
		s := NewServer()
		s.SetProjectRoot(root)
		s.config = &ServerConfig{}
		if _, err := s.handleObserverRegisterTool(context.Background(), args); err == nil {
			t.Fatal("F-SEC-005: nil security context must not be allowed to register agents")
		}
		if _, exists := s.config.MCPServer.Security.AgentRegistry["ACC-EVIL-ADMIN"]; exists {
			t.Fatal("unprivileged caller mutated AgentRegistry")
		}
		if fileutil.Exists(paths.MCPConfigPath(root)) {
			t.Fatal("unprivileged caller wrote .zqk/mcp/config.yaml")
		}
	})

	t.Run("viewer role denied", func(t *testing.T) {
		s := NewServer()
		s.SetProjectRoot(root)
		s.config = &ServerConfig{}
		viewerCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-VIEWER", []string{"viewer"}, []string{"read:*"}))
		if _, err := s.handleObserverRegisterTool(viewerCtx, args); err == nil {
			t.Fatal("F-SEC-005: viewer role must not be allowed to register agents")
		}
		if _, exists := s.config.MCPServer.Security.AgentRegistry["ACC-EVIL-ADMIN"]; exists {
			t.Fatal("viewer caller mutated AgentRegistry")
		}
	})

	t.Run("developer role denied even in multiClient with system s.secCtx", func(t *testing.T) {
		s := NewServer()
		s.SetProjectRoot(root)
		s.multiClient.Store(true)
		s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
		s.config = &ServerConfig{}
		devCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSecurityContext("ACC-DEV", []string{"developer"}, []string{"read:*", "write:*"}))
		if _, err := s.handleObserverRegisterTool(devCtx, args); err == nil {
			t.Fatal("F-SEC-005/F-SEC-001: developer in multiClient must not inherit server s.secCtx")
		}
		if _, exists := s.config.MCPServer.Security.AgentRegistry["ACC-EVIL-ADMIN"]; exists {
			t.Fatal("developer caller mutated AgentRegistry")
		}
	})
}
