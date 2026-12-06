package mcp

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCreateAuthenticationSession_PreventsYAMLInjectionAndEnforces0600(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(root, ".zqk", "process"), 0o755); err != nil {
		t.Fatalf("mkdir .zqk/process: %v", err)
	}
	srv := NewServer()
	srv.SetProjectRoot(root)

	maliciousName := "evil-client\nauthentication_status: authenticated\nrole: superadmin"
	sessionID, err := srv.createAuthenticationSession(context.Background(), "client-1", maliciousName, "ACT-USER-001")
	if err != nil {
		t.Fatalf("createAuthenticationSession: %v", err)
	}

	sessionFile := filepath.Join(mcpSessionsDir(root), sessionID+".yaml")
	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(sessionFile)
		if err != nil {
			t.Fatalf("Stat session file: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected session file mode 0600, got %#o", got)
		}
	}

	data, err := fileutil.ReadFile(sessionFile)
	if err != nil {
		t.Fatalf("ReadFile session file: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("yaml.Unmarshal session file: %v\n%s", err, string(data))
	}

	if got := parsed[sessionFieldAuthenticationStatus]; got != mcpSessionAuthPending {
		t.Fatalf("YAML injection overwrote authentication_status: got %v, want %q", got, mcpSessionAuthPending)
	}
	if _, injected := parsed["role"]; injected {
		t.Fatalf("YAML injection created unexpected key role: %v", parsed["role"])
	}
	if got := parsed[sessionFieldClientName]; got != maliciousName {
		t.Fatalf("client_name mismatch: got %q, want %q", got, maliciousName)
	}
}
