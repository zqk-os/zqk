package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// createTestServerConfigForRegistry creates a ServerConfig for testing agent registry
func createTestServerConfigForRegistry(requireAccountID bool, registry map[string]AgentConfig) *ServerConfig {
	config := &ServerConfig{}
	config.MCPServer.Security.RequireAccountID = requireAccountID
	config.MCPServer.Security.AgentRegistry = registry
	return config
}

func TestValidateAgentRegistrationWithClientInfo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		clientID    string
		accountID   string
		clientName  string
		config      *ServerConfig
		wantConfig  *AgentConfig
		wantError   bool
		errorSubstr string
	}{
		{
			name:       "nil config allows all",
			clientID:   "test-client",
			accountID:  "test-account",
			clientName: "test-client",
			config:     nil,
			wantConfig: nil,
			wantError:  false,
		},
		{
			name:       "empty registry allows all",
			clientID:   "test-client",
			accountID:  "test-account",
			clientName: "test-client",
			config:     createTestServerConfigForRegistry(false, map[string]AgentConfig{}),
			wantConfig: nil,
			wantError:  false,
		},
		{
			name:       "found by account_id",
			clientID:   "test-client",
			accountID:  "ACC-TEST-AGENT",
			clientName: "test-client",
			config: createTestServerConfigForRegistry(false, map[string]AgentConfig{
				"ACC-TEST-AGENT": {
					AccountID: "ACC-TEST-AGENT",
					Roles:     []string{"test_agent"},
					Profile:   "ai-agent",
				},
			}),
			wantConfig: &AgentConfig{
				AccountID: "ACC-TEST-AGENT",
				Roles:     []string{"test_agent"},
				Profile:   "ai-agent",
			},
			wantError: false,
		},
		{
			name:       "found by client_id when account_id not found",
			clientID:   "client:test_agent",
			accountID:  "",
			clientName: "test-client",
			config: createTestServerConfigForRegistry(false, map[string]AgentConfig{
				"client:test_agent": {
					AccountID: "ACC-TEST-AGENT",
					Roles:     []string{"test_agent"},
					Profile:   "ai-agent",
				},
			}),
			wantConfig: &AgentConfig{
				AccountID: "ACC-TEST-AGENT",
				Roles:     []string{"test_agent"},
				Profile:   "ai-agent",
			},
			wantError: false,
		},
		{
			name:       "require_account_id rejects non-human client without account_id",
			clientID:   "ai-agent-client",
			accountID:  "",
			clientName: "ai-agent",
			config: createTestServerConfigForRegistry(true, map[string]AgentConfig{
				"ACC-TEST-AGENT": {
					AccountID: "ACC-TEST-AGENT",
					Roles:     []string{"test_agent"},
				},
			}),
			wantConfig:  nil,
			wantError:   true,
			errorSubstr: "account_id is required",
		},
		{
			name:       "require_account_id allows human client without account_id",
			clientID:   "ide-seat-01",
			accountID:  "",
			clientName: "ide-seat-01",
			config: createTestServerConfigForRegistry(true, map[string]AgentConfig{
				"ACC-TEST-AGENT": {
					AccountID: "ACC-TEST-AGENT",
					Roles:     []string{"test_agent"},
				},
			}),
			wantConfig: nil,
			wantError:  false,
		},
		{
			name:       "unregistered agent allowed when not in registry",
			clientID:   "unregistered-client",
			accountID:  "",
			clientName: "unregistered-client",
			config: createTestServerConfigForRegistry(false, map[string]AgentConfig{
				"account:other_agent": {
					AccountID: "account:other_agent",
					Roles:     []string{"other_agent"},
				},
			}),
			wantConfig: nil,
			wantError:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotConfig, err := validateAgentRegistrationWithClientInfo(tt.clientID, tt.accountID, tt.clientName, tt.config)

			if tt.wantError {
				if err == nil {
					t.Errorf("validateAgentRegistrationWithClientInfo() expected error but got none")
					return
				}
				if tt.errorSubstr != emptyValue && !strings.Contains(err.Error(), tt.errorSubstr) {
					t.Errorf("validateAgentRegistrationWithClientInfo() error = %v, want error containing %q", err, tt.errorSubstr)
				}
			} else {
				if err != nil {
					t.Errorf("validateAgentRegistrationWithClientInfo() unexpected error = %v", err)
					return
				}
			}

			if !reflect.DeepEqual(gotConfig, tt.wantConfig) {
				t.Errorf("validateAgentRegistrationWithClientInfo() gotConfig = %v, want %v", gotConfig, tt.wantConfig)
			}
		})
	}
}

func TestIsHumanClient(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		clientName  string
		clientID    string
		want        bool
		description string
	}{
		{
			name:        "ide-seat-01 in name",
			clientName:  "ide-seat-01",
			clientID:    "some-id",
			want:        true,
			description: "Should detect ide-seat-01 in client name",
		},
		{
			name:        "ide-seat-01 in id",
			clientName:  "some-name",
			clientID:    "ide-seat-01",
			want:        true,
			description: "Should detect ide-seat-01 in client ID",
		},
		{
			name:        "vscode in name",
			clientName:  "vscode",
			clientID:    "some-id",
			want:        true,
			description: "Should detect vscode in client name",
		},
		{
			name:        "ide in name",
			clientName:  "ide",
			clientID:    "some-id",
			want:        true,
			description: "Should detect ide in client name",
		},
		{
			name:        "code in name",
			clientName:  "code",
			clientID:    "some-id",
			want:        true,
			description: "Should detect code in client name",
		},
		{
			name:        "neovim in name",
			clientName:  "neovim",
			clientID:    "some-id",
			want:        true,
			description: "Should detect neovim in client name",
		},
		{
			name:        "vim in name",
			clientName:  "vim",
			clientID:    "some-id",
			want:        true,
			description: "Should detect vim in client name",
		},
		{
			name:        "emacs in name",
			clientName:  "emacs",
			clientID:    "some-id",
			want:        true,
			description: "Should detect emacs in client name",
		},
		{
			name:        "intellij in name",
			clientName:  "intellij",
			clientID:    "some-id",
			want:        true,
			description: "Should detect intellij in client name",
		},
		{
			name:        "idea in name",
			clientName:  "idea",
			clientID:    "some-id",
			want:        true,
			description: "Should detect idea in client name",
		},
		{
			name:        "sublime in name",
			clientName:  "sublime",
			clientID:    "some-id",
			want:        true,
			description: "Should detect sublime in client name",
		},
		{
			name:        "atom in name",
			clientName:  "atom",
			clientID:    "some-id",
			want:        true,
			description: "Should detect atom in client name",
		},
		{
			name:        "case insensitive exact - IDE",
			clientName:  "IDE",
			clientID:    "some-id",
			want:        true,
			description: "Should match exact allowlisted name case-insensitively",
		},
		{
			name:        "case insensitive exact - VSCode",
			clientName:  "VSCode",
			clientID:    "some-id",
			want:        true,
			description: "Should match exact allowlisted name case-insensitively",
		},
		{
			name:        "exact match - claude-code",
			clientName:  "claude-code",
			clientID:    "some-id",
			want:        true,
			description: "Should explicitly allow exact claude-code host",
		},
		{
			name:        "substring spoof rejected - my-ide-editor",
			clientName:  "my-ide-editor",
			clientID:    "some-id",
			want:        false,
			description: "Must reject substring match containing ide",
		},
		{
			name:        "substring spoof rejected - evil-code-bot",
			clientName:  "evil-code-bot",
			clientID:    "some-id",
			want:        false,
			description: "Must reject substring match containing code",
		},
		{
			name:        "substring spoof rejected - sidecar",
			clientName:  "sidecar",
			clientID:    "some-id",
			want:        false,
			description: "Must reject substring match containing ide",
		},
		{
			name:        "unlisted client rejected - probe",
			clientName:  "probe",
			clientID:    "probe-id",
			want:        false,
			description: "Unlisted client must not match built-in allowlist",
		},
		{
			name:        "ai agent not human",
			clientName:  "ai-agent",
			clientID:    "ai-agent-client",
			want:        false,
			description: "Should not detect AI agent as human",
		},
		{
			name:        "unknown client not human",
			clientName:  "unknown-client",
			clientID:    "unknown-id",
			want:        false,
			description: "Should not detect unknown client as human",
		},
		{
			name:        "empty strings not human",
			clientName:  "",
			clientID:    "",
			want:        false,
			description: "Should not detect empty strings as human",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isHumanClient(tt.clientName, tt.clientID)
			if got != tt.want {
				t.Errorf("isHumanClient(%q, %q) = %v, want %v - %s", tt.clientName, tt.clientID, got, tt.want, tt.description)
			}
		})
	}
}

func TestIsTrustedStdioClient(t *testing.T) {
	t.Parallel()
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.TrustedStdioClients = []string{"probe", "My-Custom-Host"}

	if !isTrustedStdioClient("probe", "", cfg) {
		t.Fatal("expected exact configured trusted_stdio_clients entry 'probe' to be trusted")
	}
	if !isTrustedStdioClient("my-custom-host", "", cfg) {
		t.Fatal("expected case-insensitive exact configured entry to be trusted")
	}
	if isTrustedStdioClient("probe-spoof", "", cfg) {
		t.Fatal("must not match substring of trusted_stdio_clients entry")
	}
	if isTrustedStdioClient("probe", "", nil) {
		t.Fatal("unconfigured client must not be trusted when config is nil")
	}
}

func TestVerifyLocalStdioToken(t *testing.T) {
	tmpDir := t.TempDir()
	tokenDir := filepath.Join(tmpDir, ".zqk", "mcp")
	if err := fileutil.MkdirAll(tokenDir, 0o700); err != nil {
		t.Fatalf("mkdir token dir: %v", err)
	}
	const secret = "test-local-stdio-token-12345"
	if err := fileutil.WriteFile(filepath.Join(tokenDir, stdioTokenFilename), []byte(secret+"\n"), 0o600); err != nil {
		t.Fatalf("write stdio token: %v", err)
	}

	if verifyLocalStdioToken(tmpDir, InitializeParams{}) {
		t.Fatal("must reject when neither capability nor env token is provided")
	}
	if verifyLocalStdioToken(tmpDir, InitializeParams{Capabilities: map[string]any{clientInfoStdioTok: "wrong"}}) {
		t.Fatal("must reject mismatched capability token")
	}
	if !verifyLocalStdioToken(tmpDir, InitializeParams{Capabilities: map[string]any{clientInfoStdioTok: secret}}) {
		t.Fatal("expected matching capability stdio_token to verify")
	}

	t.Setenv(zqkenv.MCPStdioToken().Name(), secret)
	if !verifyLocalStdioToken(tmpDir, InitializeParams{}) {
		t.Fatal("expected matching ZQK_MCP_STDIO_TOKEN env var to verify")
	}
}

func TestEnforceAgentRegistry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		clientInfo  map[string]any
		agentConfig *AgentConfig
		want        map[string]any
		description string
	}{
		{
			name:        "nil agentConfig returns original",
			clientInfo:  map[string]any{sessionFieldClientID: "test"},
			agentConfig: nil,
			want:        map[string]any{sessionFieldClientID: "test"},
			description: "Should return original clientInfo when agentConfig is nil",
		},
		{
			name:       "enforce account_id",
			clientInfo: map[string]any{sessionFieldClientID: "test"},
			agentConfig: &AgentConfig{
				AccountID: "ACC-TEST-AGENT",
			},
			want: map[string]any{
				sessionFieldClientID: "test",
				clientInfoAccountID:  "ACC-TEST-AGENT",
			},
			description: "Should enforce account_id from registry",
		},
		{
			name:       "enforce roles",
			clientInfo: map[string]any{sessionFieldClientID: "test"},
			agentConfig: &AgentConfig{
				Roles: []string{"test_agent", "developer"},
			},
			want: map[string]any{
				sessionFieldClientID:  "test",
				objects.FieldKeyRoles: []any{"test_agent", "developer"},
			},
			description: "Should enforce roles from registry",
		},
		{
			name:       "enforce both account_id and roles",
			clientInfo: map[string]any{sessionFieldClientID: "test", "existing": "value"},
			agentConfig: &AgentConfig{
				AccountID: "ACC-TEST-AGENT",
				Roles:     []string{"test_agent"},
			},
			want: map[string]any{
				sessionFieldClientID:  "test",
				"existing":            "value",
				clientInfoAccountID:   "ACC-TEST-AGENT",
				objects.FieldKeyRoles: []any{"test_agent"},
			},
			description: "Should enforce both account_id and roles",
		},
		{
			name:       "override existing account_id",
			clientInfo: map[string]any{clientInfoAccountID: "wrong", sessionFieldClientID: "test"},
			agentConfig: &AgentConfig{
				AccountID: "ACC-TEST-AGENT",
			},
			want: map[string]any{
				clientInfoAccountID:  "ACC-TEST-AGENT",
				sessionFieldClientID: "test",
			},
			description: "Should override existing account_id",
		},
		{
			name:       "override existing roles",
			clientInfo: map[string]any{objects.FieldKeyRoles: []any{"wrong"}, sessionFieldClientID: "test"},
			agentConfig: &AgentConfig{
				Roles: []string{"test_agent"},
			},
			want: map[string]any{
				objects.FieldKeyRoles: []any{"test_agent"},
				sessionFieldClientID:  "test",
			},
			description: "Should override existing roles",
		},
		{
			name:       "empty roles slice",
			clientInfo: map[string]any{sessionFieldClientID: "test"},
			agentConfig: &AgentConfig{
				Roles: []string{},
			},
			want: map[string]any{
				sessionFieldClientID: "test",
			},
			description: "Should not add roles when empty slice",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := enforceAgentRegistry(tt.clientInfo, tt.agentConfig)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("enforceAgentRegistry() = %v, want %v - %s", got, tt.want, tt.description)
			}
		})
	}
}

func TestGetExpectedProfile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		agentConfig    *AgentConfig
		roles          []string
		defaultProfile string
		want           string
		description    string
	}{
		{
			name:           "explicit profile in registry",
			agentConfig:    &AgentConfig{Profile: "custom-profile"},
			roles:          []string{"developer"},
			defaultProfile: "ai-agent",
			want:           "custom-profile",
			description:    "Should use explicit profile from registry",
		},
		{
			name:           "admin role maps to mcp",
			agentConfig:    nil,
			roles:          []string{"admin"},
			defaultProfile: "ai-agent",
			want:           "mcp",
			description:    "Should map admin role to mcp profile",
		},
		{
			name:           "founder role maps to mcp",
			agentConfig:    nil,
			roles:          []string{"founder"},
			defaultProfile: "ai-agent",
			want:           "mcp",
			description:    "Should map founder role to mcp profile",
		},
		{
			name:           "executive role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"executive"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map executive role to ai-agent profile",
		},
		{
			name:           "owner role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"owner"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map owner role to ai-agent profile",
		},
		{
			name:           "developer role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"developer"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map developer role to ai-agent profile",
		},
		{
			name:           "viewer role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"viewer"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map viewer role to ai-agent profile",
		},
		{
			name:           "observer_agent role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"observer_agent"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map observer_agent role to ai-agent profile",
		},
		{
			name:           "test_agent role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"test_agent"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map test_agent role to ai-agent profile",
		},
		{
			name:           "coder_agent role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"coder_agent"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map coder_agent role to ai-agent profile",
		},
		{
			name:           "collective role maps to ai-agent",
			agentConfig:    nil,
			roles:          []string{"collective"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should map collective role to ai-agent profile",
		},
		{
			name:           "case insensitive role matching",
			agentConfig:    nil,
			roles:          []string{"ADMIN"},
			defaultProfile: "",
			want:           "mcp",
			description:    "Should match roles case insensitively",
		},
		{
			name:           "multiple roles - first match wins",
			agentConfig:    nil,
			roles:          []string{"developer", "admin"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should use first matching role",
		},
		{
			name:           "unknown role uses default profile",
			agentConfig:    nil,
			roles:          []string{"unknown_role"},
			defaultProfile: "custom-default",
			want:           "custom-default",
			description:    "Should use default profile for unknown roles",
		},
		{
			name:           "unknown role no default uses ai-agent",
			agentConfig:    nil,
			roles:          []string{"unknown_role"},
			defaultProfile: "",
			want:           "ai-agent",
			description:    "Should default to ai-agent for unknown roles",
		},
		{
			name:           "empty roles uses default profile",
			agentConfig:    nil,
			roles:          []string{},
			defaultProfile: "custom-default",
			want:           "custom-default",
			description:    "Should use default profile when no roles",
		},
		{
			name:           "nil roles uses default profile",
			agentConfig:    nil,
			roles:          nil,
			defaultProfile: "custom-default",
			want:           "custom-default",
			description:    "Should use default profile when roles is nil",
		},
		{
			name:           "explicit profile overrides role mapping",
			agentConfig:    &AgentConfig{Profile: "mcp"},
			roles:          []string{"developer"},
			defaultProfile: "ai-agent",
			want:           "mcp",
			description:    "Explicit profile should override role-based mapping",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getExpectedProfile(tt.agentConfig, tt.roles, tt.defaultProfile)
			if got != tt.want {
				t.Errorf("getExpectedProfile() = %v, want %v - %s", got, tt.want, tt.description)
			}
		})
	}
}

func TestIsTrustedLoopbackAdapterExactMatchOnly(t *testing.T) {
	t.Parallel()

	if !isTrustedLoopbackAdapter(IDEProxySubscriberClientID, "") {
		t.Fatal("ide-ide-proxy must be trusted when paired with token proof")
	}
	if !isTrustedLoopbackAdapter("", feedSteerProbeClientID) {
		t.Fatal("zqk-feed-steer must be trusted when paired with token proof")
	}
	for _, name := range []string{"unauthenticated-agent", "ide", "composer", "vscode", "peer-agent-01"} {
		if isTrustedLoopbackAdapter(name, name) {
			t.Fatalf("%q must not punch a TCP auth hole", name)
		}
	}

	// Verify spoofed adapter names without daemon_token fail closed in multiClient mode.
	s := NewServer()
	s.multiClient.Store(true)
	for _, name := range []string{IDEProxySubscriberClientID, "cursor-ide-proxy", feedSteerProbeClientID} {
		var p InitializeParams
		p.ClientInfo.Name = name
		if _, _, err := s.handleAuthenticationFlow(context.Background(), name, map[string]any{"name": name}, p); err == nil {
			t.Fatalf("%q without daemon_token must fail closed in multiClient mode", name)
		}
	}
}

// TestAntigravityCLIStdioAuth_ThreeFoldProof verifies TDE-1798289897147663000-e9b4bcbf:
//  1. Static Floor: exact allowlist accepts Antigravity CLI aliases (antigravity-cli, agy, etc.)
//     and EnsureStdioToken creates/reuses 0600 .zqk/mcp/stdio.token.
//  2. Operational Dynamic Proof: local stdio initialize succeeds for Antigravity CLI client names
//     and for unknown client names presenting a valid ZQK_MCP_STDIO_TOKEN.
//  3. Negative Adversarial Boundary: spoofed/substring client names, wrong stdio tokens, and
//     loopback/TCP multiClient sessions remain strictly fail-closed.
func TestAntigravityCLIStdioAuth_ThreeFoldProof(t *testing.T) {
	t.Run("static_floor_allowlist_and_stdio_token", verifyAntigravityAllowlistAndToken)
	t.Run("operational_dynamic_stdio_initialize", verifyAntigravityStdioInitialize)
	t.Run("negative_adversarial_spoof_and_loopback_fail_closed", verifyAntigravityNegativeBoundaries)
}

func verifyAntigravityAllowlistAndToken(t *testing.T) {
	for _, name := range []string{
		"antigravity", "antigravity-cli", "antigravity_cli", "antigravity-ide",
		"Antigravity-CLI", "agy", "AGY", "agy-cli", "gemini", "gemini-cli",
	} {
		if !isHumanClient(name, "") {
			t.Fatalf("expected exact Antigravity/Gemini client %q to be allowlisted", name)
		}
		if !isTrustedStdioClient(name, "", nil) {
			t.Fatalf("expected exact Antigravity/Gemini client %q to be trusted on local stdio", name)
		}
	}

	root := t.TempDir()
	if err := fileutil.EnsureDir(paths.ProjectDataDirPath(root)); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	tok1, err := EnsureStdioToken(root)
	if err != nil {
		t.Fatalf("EnsureStdioToken first call: %v", err)
	}
	if len(tok1) != loopbackTokenBytes*2 {
		t.Fatalf("expected %d-char hex stdio token, got %d (%q)", loopbackTokenBytes*2, len(tok1), tok1)
	}
	if got := ReadStdioToken(root); got != tok1 {
		t.Fatalf("ReadStdioToken = %q, want %q", got, tok1)
	}
	tok2, err := EnsureStdioToken(root)
	if err != nil {
		t.Fatalf("EnsureStdioToken repeat call: %v", err)
	}
	if tok2 != tok1 {
		t.Fatalf("EnsureStdioToken must be idempotent: %q != %q", tok2, tok1)
	}
	if runtime.GOOS != "windows" {
		tokPath := filepath.Join(filepath.Dir(paths.MCPConfigPath(root)), stdioTokenFilename)
		st, statErr := fileutil.Stat(tokPath)
		if statErr != nil {
			t.Fatalf("stat stdio.token: %v", statErr)
		}
		if st.Mode().Perm() != paths.FilePerm600 {
			t.Fatalf("stdio.token mode = %o, want %o", st.Mode().Perm(), paths.FilePerm600)
		}
	}
}

func verifyAntigravityStdioInitialize(t *testing.T) {
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	t.Setenv(zqkenv.MCPStdioToken().Name(), "")

	for _, clientName := range []string{"antigravity-cli", "agy", "antigravity-ide"} {
		s := NewServer()
		params, err := json.Marshal(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": clientName, "version": "1.0.0"},
		})
		if err != nil {
			t.Fatalf("marshal init params: %v", err)
		}
		res, initErr := s.handleInitialize(context.Background(), "initialize", params)
		if initErr != nil {
			t.Fatalf("stdio initialize for %q failed: %v", clientName, initErr)
		}
		initRes, ok := res.(InitializeResult)
		if !ok {
			t.Fatalf("unexpected initialize result type %T", res)
		}
		if _, hasElicit := initRes.Capabilities["elicitation"]; hasElicit {
			t.Fatalf("human client %q must not advertise elicitation gate", clientName)
		}
		if sec := s.GetSecurityContext(); sec == nil || sec.AccountID != SystemAccountID {
			t.Fatalf("expected %s security context for %q, got %+v", SystemAccountID, clientName, sec)
		}
	}

	// Unknown client name succeeds on local stdio when presenting a valid ZQK_MCP_STDIO_TOKEN.
	root := t.TempDir()
	if err := fileutil.EnsureDir(paths.ProjectDataDirPath(root)); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	tok, err := EnsureStdioToken(root)
	if err != nil {
		t.Fatalf("EnsureStdioToken: %v", err)
	}
	t.Setenv(zqkenv.MCPStdioToken().Name(), tok)
	s := NewServer()
	s.SetProjectRoot(root)
	params, err := json.Marshal(map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "custom-unlisted-host", "version": "1.0.0"},
	})
	if err != nil {
		t.Fatalf("marshal init params: %v", err)
	}
	if _, initErr := s.handleInitialize(context.Background(), "initialize", params); initErr != nil {
		t.Fatalf("stdio initialize with valid ZQK_MCP_STDIO_TOKEN failed: %v", initErr)
	}
}

func verifyAntigravityNegativeBoundaries(t *testing.T) {
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	root := t.TempDir()
	if err := fileutil.EnsureDir(paths.ProjectDataDirPath(root)); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	tok, err := EnsureStdioToken(root)
	if err != nil {
		t.Fatalf("EnsureStdioToken: %v", err)
	}
	t.Setenv(zqkenv.MCPStdioToken().Name(), "wrong-token-value")

	for _, spoof := range []string{"evil-antigravity-cli", "my-agy-bot", "antigravity-spoof", "gemini-bot", "unknown-client"} {
		if isHumanClient(spoof, "") {
			t.Fatalf("substring spoof %q must not match exactHumanClientAllowlist", spoof)
		}
		s := NewServer()
		s.SetProjectRoot(root)
		params, mErr := json.Marshal(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": spoof, "version": "1.0.0"},
		})
		if mErr != nil {
			t.Fatalf("marshal spoof params: %v", mErr)
		}
		_, initErr := s.handleInitialize(context.Background(), "initialize", params)
		if initErr == nil {
			t.Fatalf("spoof client %q with wrong token must fail closed", spoof)
		}
		var elicitErr *ElicitationError
		if !errors.As(initErr, &elicitErr) || !strings.Contains(initErr.Error(), "Authentication required") {
			t.Fatalf("spoof client %q expected Authentication required elicitation, got %v", spoof, initErr)
		}
	}

	// Loopback/TCP multiClient mode MUST remain strictly fail-closed for Antigravity CLI names
	// even when stdio_token is present (CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001).
	t.Setenv(zqkenv.MCPStdioToken().Name(), tok)
	tcpSrv := NewServer()
	tcpSrv.SetProjectRoot(root)
	tcpSrv.multiClient.Store(true)
	for _, name := range []string{"antigravity", "antigravity-cli", "agy", "gemini-cli"} {
		if isTrustedLoopbackAdapter(name, name) {
			t.Fatalf("Antigravity/Gemini client %q must never bypass loopback adapter allowlist", name)
		}
		p := InitializeParams{Capabilities: map[string]any{clientInfoStdioTok: tok}}
		p.ClientInfo.Name = name
		if _, _, authErr := tcpSrv.handleAuthenticationFlow(context.Background(), name, map[string]any{"name": name}, p); authErr == nil {
			t.Fatalf("multiClient TCP auth must reject %q without credentials/mTLS", name)
		}
	}
}

func TestResolveLoopbackWatchToken(t *testing.T) {
	t.Setenv(zqkenv.MCPStdioToken().Name(), "")

	root := t.TempDir()
	if err := fileutil.EnsureDir(paths.ProjectDataDirPath(root)); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}

	// 1. No token on disk and autoProvision=false returns none.
	if tok, src, file := ResolveLoopbackWatchToken(root, false); tok != "" || src != "none" || file != "" {
		t.Fatalf("expected empty token before provision, got (%q, %q, %q)", tok, src, file)
	}

	// 2. ZQK_MCP_STDIO_TOKEN env fallback works when no file exists.
	t.Setenv(zqkenv.MCPStdioToken().Name(), "env-watch-token")
	if tok, src, file := ResolveLoopbackWatchToken(root, false); tok != "env-watch-token" || src != "stdio_token_env" || file != "" {
		t.Fatalf("expected env fallback, got (%q, %q, %q)", tok, src, file)
	}
	t.Setenv(zqkenv.MCPStdioToken().Name(), "")

	// 3. autoProvision=true provisions .zqk/mcp/daemon.token and subsequent calls read daemon_token_file.
	tok, src, file := ResolveLoopbackWatchToken(root, true)
	if tok == "" || src != "auto_provisioned" || file == "" {
		t.Fatalf("expected auto_provisioned token, got (%q, %q, %q)", tok, src, file)
	}
	tok2, src2, file2 := ResolveLoopbackWatchToken(root, false)
	if tok2 != tok || src2 != "daemon_token_file" || file2 != file {
		t.Fatalf("expected daemon_token_file=%q, got (%q, %q, %q)", tok, tok2, src2, file2)
	}
}
