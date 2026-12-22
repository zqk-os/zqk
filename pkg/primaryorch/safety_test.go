package primaryorch

import (
	"context"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestScriptAdapter_BlocksRelativeTraversalAndBlankRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, bad := range []string{"../evil.sh", "../../bin/sh", "sub/../../evil.sh"} {
		_, err := (ScriptAdapter{}).Wake(nilContext, root, Binding{Script: bad}, WakeRequest{Message: "hi"})
		if err == nil || !strings.Contains(err.Error(), "escapes project root") {
			t.Fatalf("expected traversal error for %q, got %v", bad, err)
		}
	}

	_, err := (ScriptAdapter{}).Wake(nilContext, "   ", Binding{Script: "scripts/wake.sh"}, WakeRequest{Message: "hi"})
	if err == nil || !strings.Contains(err.Error(), "requires project root") {
		t.Fatalf("expected blank project root error, got %v", err)
	}
}

func TestInboxAndAgentChatAdapters_RequireRootAndUse0600(t *testing.T) {
	t.Parallel()

	if _, err := (AgentChatAdapter{}).Wake(nilContext, "   ", Binding{AgentID: "peer"}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatal("expected error for blank project root in AgentChatAdapter")
	}
	if _, err := (InboxAdapter{}).Wake(nilContext, "   ", Binding{AgentID: "peer"}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatal("expected error for blank project root in InboxAdapter")
	}

	root := t.TempDir()
	res, err := (InboxAdapter{}).Wake(context.Background(), root, Binding{AgentID: "peer-1"}, WakeRequest{TaskID: "T-1", Message: "wake"})
	if err != nil {
		t.Fatalf("InboxAdapter.Wake failed: %v", err)
	}
	notePath := strings.TrimPrefix(res.DeliveredTo, "inbox:")
	info, err := fileutil.Stat(notePath)
	if err != nil {
		t.Fatalf("stat inbox note: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions on inbox wake note, got %o", perm)
	}
}

func TestClaudeCodeAdapter_RejectsFlagInjectionAndBlankRoot(t *testing.T) {
	t.Parallel()

	ad := ClaudeCodeAdapter{
		Runner: func(ctx context.Context, projectRoot, binary string, args []string) ([]byte, error) {
			t.Fatalf("runner must not be called for rejected args: %v", args)
			return nil, nil
		},
	}

	if _, err := ad.Wake(nilContext, "   ", Binding{DispatchMode: ClaudeDispatchModeAgentFeed}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatal("expected error for blank project root in agent_feed mode")
	}
	if _, err := ad.Wake(nilContext, t.TempDir(), Binding{
		DispatchMode: ClaudeDispatchModeHeadless,
		SessionID:    "--dangerously-skip-permissions",
	}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatal("expected flag injection rejection for session_id")
	}
	if _, err := ad.Wake(nilContext, t.TempDir(), Binding{
		DispatchMode:   ClaudeDispatchModeHeadless,
		PermissionMode: "--override",
	}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatal("expected flag injection rejection for permission_mode")
	}
}
