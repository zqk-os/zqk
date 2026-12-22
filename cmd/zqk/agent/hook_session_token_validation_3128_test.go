package agent

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func TestPreEditHook_SessionTokenValidation_GH3128(t *testing.T) {
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	if err := fileutil.WriteFile(filepath.Join(root, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := storage.EnsurePathAliasCacheReady(root); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	sp, err := storage.NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, sp))
	})
	ctx := pkgctx.NewSystemContext()
	valid := zqksession.StartCLISession(ctx, root, "hook-session", pkgctx.SystemAccountID, sp)
	if valid == "" {
		t.Fatal("StartCLISession returned empty")
	}
	ended := zqksession.StartCLISession(ctx, root, "hook-ended-session", pkgctx.SystemAccountID, sp)
	if err := zqksession.End(ctx, root, ended, zqksession.StatusCompleted, pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end session: %v", err)
	}
	if q := caspkg.GetListingIndexWriteQueueForProjectRoot(root); q != nil {
		_ = q.FlushAllWithDeadline(time.Now().Add(5 * time.Second))
	}

	payload, err := json.Marshal(claudeCodeHookInput{
		HookEventName: "PreToolUse",
		ToolName:      "Edit",
		ToolInput:     map[string]any{"file_path": "notes.md"},
		Cwd:           root,
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(payload), &out); err != nil {
			t.Fatalf("pre-edit hook returned error: %v", err)
		}
		return out.String()
	}

	for name, token := range map[string]string{
		"unknown session": "ZS-UNKNOWN-SESSION",
		"ended session":   ended,
	} {
		t.Setenv(zqkenv.APIKey().Name(), token)
		out := run()
		if !strings.Contains(out, `"permissionDecision":"deny"`) && !strings.Contains(out, `"permissionDecision": "deny"`) {
			t.Errorf("pre-edit hook did not deny %s: %s", name, out)
		}
		if !strings.Contains(out, "fail-closed") {
			t.Errorf("pre-edit hook denial for %s was not fail-closed: %s", name, out)
		}
		if strings.Contains(out, token) {
			t.Errorf("pre-edit hook output for %s repeats the presented token", name)
		}
	}

	t.Setenv(zqkenv.APIKey().Name(), valid)
	if out := run(); strings.Contains(out, "deny") {
		t.Fatalf("pre-edit hook denied a valid stored session token: %s", out)
	}
	if acct := resolveHookAccountID(root, nil); acct != pkgctx.SystemAccountID {
		t.Fatalf("pre-edit hook account = %q, want %s", acct, pkgctx.SystemAccountID)
	}
}
