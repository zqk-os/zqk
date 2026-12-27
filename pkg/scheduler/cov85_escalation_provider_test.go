package scheduler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func cov85WriteBlockingFile(t *testing.T, path string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, []byte("blocking file")); err != nil {
		t.Fatal(err)
	}
}

func TestCov85InboxEscalationProvider_FailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	inbox := t.TempDir()
	unmarshalable := EscalationNotice{Title: "bad", Context: map[string]any{"ch": make(chan int)}}
	err := (&InboxEscalationProvider{InboxDir: inbox}).Escalate(ctx, unmarshalable)
	if err == nil || !strings.Contains(err.Error(), "marshal escalation notice") {
		t.Fatalf("unmarshalable notice: got %v, want marshal error", err)
	}
	if fileutil.Exists(filepath.Join(inbox, "LATEST_ESCALATION.json")) {
		t.Fatal("failed marshal must not write LATEST_ESCALATION.json")
	}

	blocked := filepath.Join(t.TempDir(), "inbox-is-a-file")
	cov85WriteBlockingFile(t, blocked)
	if err := (&InboxEscalationProvider{InboxDir: blocked}).Escalate(ctx, EscalationNotice{Title: "t"}); err == nil {
		t.Fatal("inbox path that is a regular file must fail the escalation")
	}
}

func TestCov85CommandEscalationProvider_FailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notice := EscalationNotice{Title: "cap down", Issues: []string{"heartbeat stale"}}

	blockedRoot := t.TempDir()
	cov85WriteBlockingFile(t, filepath.Join(blockedRoot, paths.ProjectDataDir))
	err := (&CommandEscalationProvider{Command: "echo", ProjectRoot: blockedRoot}).Escalate(ctx, notice)
	if err == nil || !strings.Contains(err.Error(), "failed to write prompt file") {
		t.Fatalf("unwritable prompt dir: got %v, want prompt file error", err)
	}

	root := t.TempDir()
	err = (&CommandEscalationProvider{Command: "false", ProjectRoot: root}).Escalate(ctx, notice)
	if err == nil || !strings.Contains(err.Error(), "escalation command failed") {
		t.Fatalf("failing command: got %v, want escalation command failed", err)
	}
	prompt, readErr := fileutil.ReadFile(filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "cap_escalation_prompt.txt"))
	if readErr != nil || !strings.Contains(string(prompt), "heartbeat stale") {
		t.Fatalf("prompt file must be written before the command runs: %q, %v", prompt, readErr)
	}
}

func TestCov85MultiEscalationProvider_SkipsNilProviders(t *testing.T) {
	t.Parallel()
	inbox := t.TempDir()
	multi := &MultiEscalationProvider{Providers: []EscalationProvider{nil, &InboxEscalationProvider{InboxDir: inbox}}}
	if err := multi.Escalate(context.Background(), EscalationNotice{Title: "fan-out"}); err != nil {
		t.Fatalf("nil provider must be skipped, got %v", err)
	}
	data, err := fileutil.ReadFile(filepath.Join(inbox, "LATEST_ESCALATION.json"))
	if err != nil || !strings.Contains(string(data), "fan-out") {
		t.Fatalf("non-nil provider must still deliver: %q, %v", data, err)
	}
}

func TestCov85MacOSEscalationText_TruncatesAndMarksCritical(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", macOSEscalationBodyLimit+30)
	title, msg := macOSEscalationText("", EscalationNotice{
		Title:    "unused title",
		Severity: EscalationSeverityCritical,
		Issues:   []string{long},
	})
	if !strings.Contains(title, macOSCriticalEscalationTitle) {
		t.Fatalf("critical title = %q, want it to contain %q", title, macOSCriticalEscalationTitle)
	}
	if !strings.HasSuffix(msg, "...") || strings.Contains(msg, "unused title") {
		t.Fatalf("message = %q, want truncated first issue", msg)
	}
	if n := len([]rune(strings.TrimSuffix(msg, "..."))); n > macOSEscalationBodyTrim {
		t.Fatalf("truncated body has %d runes, want <= %d", n, macOSEscalationBodyTrim)
	}

	warnTitle, warnMsg := macOSEscalationText("", EscalationNotice{Title: "short", Severity: EscalationSeverityWarning})
	if !strings.Contains(warnTitle, macOSEscalationTitle) || !strings.Contains(warnMsg, "short") {
		t.Fatalf("warning text = %q / %q", warnTitle, warnMsg)
	}
}

func cov85ClearSlackEnv(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.AgentWebhookSlackAllAgentFarm().Key, "")
	t.Setenv("SLACK_WEBHOOK_URL", "")
	t.Setenv("ESCALATION_SLACK_WEBHOOK_URL", "")
}

func TestCov85ResolveSlackWebhookURL_EnvFallbacks(t *testing.T) {
	cov85ClearSlackEnv(t)
	if got := ResolveSlackWebhookURL(""); got != "" {
		t.Fatalf("no sources: got %q, want empty", got)
	}
	t.Setenv("ESCALATION_SLACK_WEBHOOK_URL", `  'https://hooks.example/escalation'  `)
	if got := ResolveSlackWebhookURL(""); got != "https://hooks.example/escalation" {
		t.Fatalf("ESCALATION_SLACK_WEBHOOK_URL: got %q", got)
	}
	t.Setenv("SLACK_WEBHOOK_URL", `"https://hooks.example/slack"`)
	if got := ResolveSlackWebhookURL(""); got != "https://hooks.example/slack" {
		t.Fatalf("SLACK_WEBHOOK_URL must win over ESCALATION_SLACK_WEBHOOK_URL: got %q", got)
	}
}

func TestCov85ResolveSlackWebhookURL_FileFallbacks(t *testing.T) {
	cov85ClearSlackEnv(t)
	farm := zqkenv.AgentWebhookSlackAllAgentFarm().Name()
	cases := []struct {
		name, relPath, content, want string
	}{
		{"identity SLACK_WEBHOOK_URL after empty farm key", filepath.Join(paths.ProjectDataDir, paths.AgentRuntimeDir, paths.AgentGitIdentityFile),
			farm + "=\nSLACK_WEBHOOK_URL=\"https://hooks.example/identity\"\n", "https://hooks.example/identity"},
		{"dotenv farm key", ".env", "# comment\n" + farm + "='https://hooks.example/dotenv-farm'\n", "https://hooks.example/dotenv-farm"},
		{"dotenv SLACK_WEBHOOK_URL after empty farm key", ".env", farm + "=\nSLACK_WEBHOOK_URL=https://hooks.example/dotenv\n", "https://hooks.example/dotenv"},
		{"dotenv only empty values", ".env", farm + "=\nSLACK_WEBHOOK_URL=\n", ""},
	}
	for _, tc := range cases {
		root := t.TempDir()
		path := filepath.Join(root, tc.relPath)
		if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteStandardFile(path, []byte(tc.content)); err != nil {
			t.Fatal(err)
		}
		if got := ResolveSlackWebhookURL(root); got != tc.want {
			t.Errorf("%s: ResolveSlackWebhookURL = %q, want %q", tc.name, got, tc.want)
		}
	}
}
