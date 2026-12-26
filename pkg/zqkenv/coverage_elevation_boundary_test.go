package zqkenv

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
)

func TestCoverageElevation_EnvVarAccessors(t *testing.T) {
	cases := []struct {
		name   string
		envVar EnvVar
		suffix string
	}{
		{name: "PrecommitTimeout", envVar: PrecommitTimeout(), suffix: _sfxPrecommitTimeout},
		{name: "MCPDelegationToken", envVar: MCPDelegationToken(), suffix: _sfxMCPDelegationToken},
		{name: "MCPStdioToken", envVar: MCPStdioToken(), suffix: _sfxMCPStdioToken},
		{name: "MCPTCP", envVar: MCPTCP(), suffix: _sfxMCPTCP},
		{name: "MCPTLSCert", envVar: MCPTLSCert(), suffix: _sfxMCPTLSCert},
		{name: "MCPTLSKey", envVar: MCPTLSKey(), suffix: _sfxMCPTLSKey},
		{name: "MCPTLSCA", envVar: MCPTLSCA(), suffix: _sfxMCPTLSCA},
		{name: "MCPProfile", envVar: MCPProfile(), suffix: _sfxMCPProfile},
		{name: "Managed", envVar: Managed(), suffix: _sfxManaged},
		{name: "HostSessionID", envVar: HostSessionID(), suffix: _sfxHostSessionID},
		{name: "ParentSessionID", envVar: ParentSessionID(), suffix: _sfxParentSessionID},
		{name: "AgentGitCarrier", envVar: AgentGitCarrier(), suffix: _sfxAgentGitCarrier},
		{name: "LaunchAgentsDir", envVar: LaunchAgentsDir(), suffix: _sfxLaunchAgentsDir},
		{name: "AllowGlobalMCPPinRewrite", envVar: AllowGlobalMCPPinRewrite(), suffix: _sfxAllowGlobalMCPPinRewrite},
		{name: "TraySigningKey", envVar: TraySigningKey(), suffix: _sfxTraySigningKey},
		{name: "ApproverKey", envVar: ApproverKey(), suffix: _sfxApproverKey},
		{name: "StreamObserver", envVar: StreamObserver(), suffix: _sfxStreamObserver},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := brand.EnvVar(tc.suffix)
			if got := tc.envVar.Name(); got != want {
				t.Fatalf("%s().Name() = %q, want %q", tc.name, got, want)
			}
		})
	}
}

func TestCoverageElevation_ParsePrecommitTimeout(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantD  time.Duration
		wantOK bool
	}{
		{name: "empty", raw: "", wantD: 0, wantOK: false},
		{name: "whitespace", raw: "   ", wantD: 0, wantOK: false},
		{name: "duration_seconds", raw: "45s", wantD: 45 * time.Second, wantOK: true},
		{name: "duration_minutes_padded", raw: " 3m ", wantD: 3 * time.Minute, wantOK: true},
		{name: "plain_integer_seconds", raw: "120", wantD: 120 * time.Second, wantOK: true},
		{name: "zero_duration", raw: "0s", wantD: 0, wantOK: false},
		{name: "negative_duration", raw: "-10s", wantD: 0, wantOK: false},
		{name: "zero_integer", raw: "0", wantD: 0, wantOK: false},
		{name: "negative_integer", raw: "-5", wantD: 0, wantOK: false},
		{name: "invalid_text", raw: "forever", wantD: 0, wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(DefaultBrandKey(_sfxPrecommitTimeout), "")
			t.Setenv(PrecommitTimeout().Name(), tc.raw)
			gotD, gotOK := ParsePrecommitTimeout()
			if gotD != tc.wantD || gotOK != tc.wantOK {
				t.Fatalf("ParsePrecommitTimeout(%q) = (%v, %v), want (%v, %v)", tc.raw, gotD, gotOK, tc.wantD, tc.wantOK)
			}
		})
	}
}

func TestCoverageElevation_ResolveHostSessionID(t *testing.T) {
	clearAll := func(t *testing.T) {
		t.Helper()
		t.Setenv(HostSessionID().Name(), "")
		t.Setenv(DefaultBrandKey(_sfxHostSessionID), "")
		t.Setenv("CLAUDE_SESSION_ID", "")
		t.Setenv("CURSOR_SESSION_ID", "")
		t.Setenv("CODEX_SESSION_ID", "")
	}

	cases := []struct {
		name string
		set  map[string]string
		want string
	}{
		{name: "none_set", set: nil, want: ""},
		{name: "brand_host_session_precedence", set: map[string]string{HostSessionID().Name(): " host-1 ", "CLAUDE_SESSION_ID": "claude-1"}, want: "host-1"},
		{name: "claude_fallback", set: map[string]string{"CLAUDE_SESSION_ID": " claude-2 ", "CURSOR_SESSION_ID": "cursor-2"}, want: "claude-2"},
		{name: "cursor_fallback", set: map[string]string{"CURSOR_SESSION_ID": " cursor-3 ", "CODEX_SESSION_ID": "codex-3"}, want: "cursor-3"},
		{name: "codex_fallback", set: map[string]string{"CODEX_SESSION_ID": " codex-4 "}, want: "codex-4"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearAll(t)
			for k, v := range tc.set {
				t.Setenv(k, v)
			}
			if got := ResolveHostSessionID(); got != tc.want {
				t.Fatalf("ResolveHostSessionID() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoverageElevation_IsInTestEnvBranch(t *testing.T) {
	t.Setenv(InTest().Name(), "true")
	if !IsInTest() {
		t.Fatal("expected IsInTest() to return true when IN_TEST=true")
	}

	t.Setenv(InTest().Name(), "")
	if !IsInTest() {
		t.Fatal("expected IsInTest() to return true under go test")
	}
}

func TestCoverageElevation_ForegroundGoTestAllowedBranches(t *testing.T) {
	cases := []struct {
		name string
		key  string
		val  string
		want bool
	}{
		{name: "none_set", key: "", val: "", want: false},
		{name: "test_root", key: TestRoot().Name(), val: "/tmp/iso", want: true},
		{name: "zqk_test_root", key: "ZQK_TEST_ROOT", val: "/tmp/iso", want: true},
		{name: "in_test_true", key: InTest().Name(), val: "true", want: true},
		{name: "in_test_one", key: InTest().Name(), val: "1", want: true},
		{name: "update_help_golden", key: UpdateHelpGolden().Name(), val: "1", want: true},
		{name: "zqkcli_update_help_golden", key: ZQKCLITestUpdateHelpGolden().Name(), val: "1", want: true},
		{name: "ci_true", key: EnvCI().Name(), val: "true", want: true},
		{name: "github_actions", key: GithubActions().Name(), val: "true", want: true},
		{name: "gitlab_ci", key: GitlabCI().Name(), val: "true", want: true},
		{name: "ci_false", key: EnvCI().Name(), val: "false", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearForegroundGoTestEnv(t)
			t.Setenv(DefaultBrandKey(_sfxInTest), "")
			t.Setenv(DefaultBrandKey(_sfxUpdateHelpGolden), "")
			if tc.key != "" {
				t.Setenv(tc.key, tc.val)
			}
			if got := foregroundGoTestAllowed(); got != tc.want {
				t.Fatalf("foregroundGoTestAllowed(%s=%q) = %v, want %v", tc.key, tc.val, got, tc.want)
			}
		})
	}
}

func TestCoverageElevation_OSEnvSetterAndScrubDaemonProcessEnv(t *testing.T) {
	const testKey = "ZQK_COV_ELEVATION_OS_ENV_SETTER_KEY"
	t.Setenv(testKey, "")
	OSEnvSetter(testKey, "ok-val")
	if got := os.Getenv(testKey); got != "ok-val" {
		t.Fatalf("OSEnvSetter did not set %s: got %q", testKey, got)
	}
	// Invalid env key exercises os.Setenv error logging path without panicking.
	OSEnvSetter("INVALID=ENV=KEY", "ignored")

	t.Setenv(ParentPID().Name(), "99999")
	t.Setenv(MCPAccountID().Name(), "ACC-LEAKED")
	t.Setenv(IsParentZqk().Name(), "")
	ScrubDaemonProcessEnv()
	if got := ParentPID().Get(); got != "" {
		t.Fatalf("ParentPID after scrub = %q, want empty", got)
	}
	if got := MCPAccountID().Get(); got != "" {
		t.Fatalf("MCPAccountID after scrub = %q, want empty", got)
	}
	if got := IsParentZqk().Get(); got != "1" {
		t.Fatalf("IsParentZqk after scrub = %q, want 1", got)
	}
}

func TestCoverageElevation_SanitizeFieldsBoundaries(t *testing.T) {
	if got := SanitizeFields(nil); got != nil {
		t.Fatalf("SanitizeFields(nil) = %v, want nil", got)
	}
	empty := map[string]any{}
	if got := SanitizeFields(empty); len(got) != 0 {
		t.Fatalf("SanitizeFields(empty) = %v, want empty", got)
	}

	input := map[string]any{
		"api_key": "secret-val",
		"header":  "Bearer top-secret",
		"count":   42,
		"nested": map[string]any{
			"password": "pw",
			"safe":     "ok",
		},
	}
	out := SanitizeFields(input)
	if out["api_key"] != "******" {
		t.Fatalf("api_key = %v, want redacted", out["api_key"])
	}
	if out["header"] != "Bearer ******" {
		t.Fatalf("header = %v, want Bearer redacted", out["header"])
	}
	if out["count"] != 42 {
		t.Fatalf("count = %v, want 42", out["count"])
	}
	nested, ok := out["nested"].(map[string]any)
	if !ok || nested["password"] != "******" || nested["safe"] != "ok" {
		t.Fatalf("nested = %#v, want password redacted and safe preserved", out["nested"])
	}
}

func TestCoverageElevation_SubprocessEnvironStripsSessionAndBypass(t *testing.T) {
	pfx := brand.EnvPrefix()
	stripKeys := []string{
		DefaultBrandKey("TEST_BYPASS_AUTH"),
		AdminBrandKey("TEST_BYPASS_AUTH"),
		DefaultBrandKey("SESSION"),
		DefaultBrandKey("SESSION_ID"),
		DefaultBrandKey("TEST_SESSION"),
		pfx + "_SESSION",
		pfx + "_SESSION_ID",
		pfx + "_TEST_SESSION",
		DefaultBrandKey("TEST_ROOT"),
		DefaultBrandKey("PROJECT_ROOT"),
		DefaultBrandKey("TEST_DATA_DIR"),
	}
	for _, k := range stripKeys {
		t.Setenv(k, "leaked-value")
	}

	isoRoot := t.TempDir()
	env := SubprocessEnvironWithTestRoot(isoRoot)
	for _, entry := range env {
		if strings.HasSuffix(entry, "=leaked-value") {
			t.Fatalf("SubprocessEnvironWithTestRoot leaked env entry: %s", entry)
		}
	}
}
