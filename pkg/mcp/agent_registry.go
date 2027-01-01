package mcp

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	stdioTokenFilename  = "stdio.token"
	daemonTokenFilename = "daemon.token"
	clientInfoStdioTok  = "stdio_token"
	clientInfoDaemonTok = "daemon_token"
	loopbackTokenBytes  = 32
)

// exactHumanClientAllowlist enumerates exact, case-insensitive local IDE and
// developer-host client names allowed to use the local stdio fast path.
// Substring matching is intentionally forbidden so arbitrary callers cannot
// gain elevated local trust by embedding tokens like "code" or "ide".
var exactHumanClientAllowlist = map[string]struct{}{
	"cursor-ide-proxy":   {},
	"ide-ide-proxy":      {}, // zqk mcp proxy stamp (IDE -> daemon)
	"zqk-feed-steer":     {}, // feed steer / doctor events/list probes
	"cursor-seat-01":     {},
	"ide-seat-01":        {},
	"cursor":             {},
	"claude-code":        {},
	"claude-desktop":     {},
	"claude":             {},
	"antigravity":        {},
	"antigravity-cli":    {},
	"antigravity_cli":    {},
	"antigravity-ide":    {},
	"agy":                {},
	"agy-cli":            {},
	"vscode":             {},
	"visual studio code": {},
	"ide":                {},
	"composer":           {},
	"peer-client":        {},
	"peer-agent-01":      {},
	"cline":              {},
	"windsurf":           {},
	"roo-code":           {},
	"roo":                {},
	"aider":              {},
	"codex":              {},
	"gemini":             {},
	"gemini-cli":         {},
	"code":               {},
	"neovim":             {},
	"vim":                {},
	"emacs":              {},
	"intellij":           {},
	"idea":               {},
	"sublime":            {},
	"atom":               {},
}

// validateAgentRegistrationWithClientInfo validates agent registration with client name for human client detection
func validateAgentRegistrationWithClientInfo(clientID, accountID, clientName string, config *ServerConfig) (*AgentConfig, error) {
	if config == nil || len(config.MCPServer.Security.AgentRegistry) == 0 {
		// No registry configured - allow all agents
		return nil, nil
	}

	// Check if this is an explicitly trusted local client - these bypass strict account_id requirements
	isHumanClient := isTrustedStdioClient(clientName, clientID, config)

	// Try to find agent by account_id first (most specific)
	if accountID != emptyValue {
		if agentConfig, ok := config.MCPServer.Security.AgentRegistry[accountID]; ok {
			return &agentConfig, nil
		}
	}

	// Try to find agent by client_id
	if clientID != emptyValue {
		if agentConfig, ok := config.MCPServer.Security.AgentRegistry[clientID]; ok {
			return &agentConfig, nil
		}
	}

	// If require_account_id is true and account_id not provided, reject
	// BUT: Allow human clients (IDEs) to bypass this requirement - they can provide roles via elicitation
	if config.MCPServer.Security.RequireAccountID && accountID == emptyValue && !isHumanClient {
		return nil, errfmt.Errorf("account_id is required but not provided. Please provide your account_id in the initialize request")
	}

	// If agent not found in registry, check if registry requires all agents to be registered
	// The presence of required agents means "only registered agents can connect"
	// BUT: Allow unregistered clients to connect if they're not explicitly blocked
	// The "required" flag on individual agents means "this specific agent must be registered",
	// not "all agents must be registered if any agent is required"
	//
	// We only reject if:
	// 1. The agent is trying to use an account_id that's in the registry but marked as required (already handled above)
	// 2. OR there's a policy that says "all agents must be registered" (not currently implemented)
	//
	// For now, allow unregistered clients to connect - they can provide roles via elicitation
	// This allows legitimate clients like ide-seat-01 to connect even if not pre-registered

	// No registry enforcement - allow agent
	return nil, nil
}

// isHumanClient checks whether clientName or clientID exactly matches (case-insensitively)
// a known local IDE or developer-host client in exactHumanClientAllowlist.
func isHumanClient(clientName, clientID string) bool {
	name := strings.ToLower(strings.TrimSpace(clientName))
	if name != emptyValue {
		if _, ok := exactHumanClientAllowlist[name]; ok {
			return true
		}
	}
	id := strings.ToLower(strings.TrimSpace(clientID))
	if id != emptyValue {
		if _, ok := exactHumanClientAllowlist[id]; ok {
			return true
		}
	}
	return false
}

// isTrustedStdioClient returns true when clientName/clientID exactly matches either
// the built-in exact allowlist or an operator-configured trusted_stdio_clients entry.
func isTrustedStdioClient(clientName, clientID string, config *ServerConfig) bool {
	if isHumanClient(clientName, clientID) {
		return true
	}
	if config == nil || len(config.MCPServer.Security.TrustedStdioClients) == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(clientName))
	id := strings.ToLower(strings.TrimSpace(clientID))
	for _, allowed := range config.MCPServer.Security.TrustedStdioClients {
		trimmed := strings.ToLower(strings.TrimSpace(allowed))
		if trimmed == emptyValue {
			continue
		}
		if (name != emptyValue && name == trimmed) || (id != emptyValue && id == trimmed) {
			return true
		}
	}
	return false
}

// verifyLocalStdioToken verifies a project-local stdio trust token stored in
// <projectRoot>/.zqk/mcp/stdio.token against either initialize.params.capabilities.stdio_token
// or the ZQK_MCP_STDIO_TOKEN environment variable using constant-time comparison.
func verifyLocalStdioToken(projectRoot string, initParams InitializeParams) bool {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return false
	}
	tokenPath := filepath.Join(filepath.Dir(paths.MCPConfigPath(projectRoot)), stdioTokenFilename)
	rawExpected, err := fileutil.ReadFile(tokenPath)
	if err != nil {
		return false
	}
	expected := strings.TrimSpace(string(rawExpected))
	if expected == emptyValue {
		return false
	}
	var candidate string
	if initParams.Capabilities != nil {
		if capTok, ok := initParams.Capabilities[clientInfoStdioTok].(string); ok {
			candidate = strings.TrimSpace(capTok)
		}
	}
	if candidate == emptyValue {
		candidate = strings.TrimSpace(zqkenv.MCPStdioToken().Get())
	}
	if candidate == emptyValue {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(candidate)) == 1
}

// isTrustedLoopbackAdapter is the named local membrane allowed to initialize
// on loopback TCP when paired with verified loopback token proof.
// Exact match only — substring "ide" would punch a hole through CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001.
func isTrustedLoopbackAdapter(clientName, clientID string) bool {
	name := strings.TrimSpace(clientName)
	id := strings.TrimSpace(clientID)
	for _, trusted := range []string{IDEProxySubscriberClientID, "cursor-ide-proxy", feedSteerProbeClientID} {
		if name == trusted || id == trusted {
			return true
		}
	}
	return false
}

func generateRandomTokenHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func readTrimmedTokenFile(path string) string {
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func readFirstProjectToken(projectRoot string, filenames ...string) string {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == emptyValue {
		return ""
	}
	mcpDir := filepath.Dir(paths.MCPConfigPath(trimmedRoot))
	for _, name := range filenames {
		if tok := readTrimmedTokenFile(filepath.Join(mcpDir, name)); tok != emptyValue {
			return tok
		}
	}
	return ""
}

func ensureProjectTokenFile(projectRoot, filename string, readExisting func(string) string, failOnMkdir bool) (string, error) {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot != emptyValue {
		if existing := readExisting(trimmedRoot); existing != emptyValue {
			return existing, nil
		}
	}
	tok, err := generateRandomTokenHex(loopbackTokenBytes)
	if err != nil {
		return "", err
	}
	if trimmedRoot != emptyValue && fileutil.Exists(paths.ProjectDataDirPath(trimmedRoot)) {
		mcpDir := filepath.Dir(paths.MCPConfigPath(trimmedRoot))
		if mkErr := fileutil.MkdirAll(mcpDir, paths.DirPerm700); mkErr != nil {
			if failOnMkdir {
				return "", mkErr
			}
			return tok, nil
		}
		tokenPath := filepath.Join(mcpDir, filename)
		if wErr := fileutil.WriteFile(tokenPath, []byte(tok+"\n"), paths.FilePerm600); wErr != nil {
			return "", wErr
		}
	}
	return tok, nil
}

// ReadStdioToken reads the project's local stdio trust token (.zqk/mcp/stdio.token) if present.
func ReadStdioToken(projectRoot string) string {
	return readFirstProjectToken(projectRoot, stdioTokenFilename)
}

// EnsureStdioToken returns an existing local stdio trust token for projectRoot
// or generates a fresh 256-bit secret (persisting to .zqk/mcp/stdio.token with 0600 perms
// when .zqk already exists on disk).
func EnsureStdioToken(projectRoot string) (string, error) {
	return ensureProjectTokenFile(projectRoot, stdioTokenFilename, ReadStdioToken, true)
}

// ReadLoopbackDaemonToken reads the project's loopback daemon token (.zqk/mcp/daemon.token,
// falling back to .zqk/mcp/stdio.token) if present.
func ReadLoopbackDaemonToken(projectRoot string) string {
	return readFirstProjectToken(projectRoot, daemonTokenFilename, stdioTokenFilename)
}

// EnsureLoopbackDaemonToken returns an existing daemon loopback token for projectRoot
// or generates a fresh 256-bit secret (persisting to .zqk/mcp/daemon.token with 0600 perms
// when .zqk already exists on disk).
func EnsureLoopbackDaemonToken(projectRoot string) (string, error) {
	return ensureProjectTokenFile(projectRoot, daemonTokenFilename, ReadLoopbackDaemonToken, false)
}

// ResolveLoopbackWatchToken resolves a local loopback daemon credential for projectRoot.
// Precedence: .zqk/mcp/daemon.token, .zqk/mcp/stdio.token, ZQK_MCP_STDIO_TOKEN, and
// (when autoProvision is true and .zqk exists) auto-provisioning .zqk/mcp/daemon.token.
func ResolveLoopbackWatchToken(projectRoot string, autoProvision bool) (token, source, tokenFile string) {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot != emptyValue {
		mcpDir := filepath.Dir(paths.MCPConfigPath(trimmedRoot))
		daemonPath := filepath.Join(mcpDir, daemonTokenFilename)
		if tok := readTrimmedTokenFile(daemonPath); tok != emptyValue {
			return tok, "daemon_token_file", daemonPath
		}
		stdioPath := filepath.Join(mcpDir, stdioTokenFilename)
		if tok := readTrimmedTokenFile(stdioPath); tok != emptyValue {
			return tok, "stdio_token_file", stdioPath
		}
	}
	if envTok := strings.TrimSpace(zqkenv.MCPStdioToken().Get()); envTok != emptyValue {
		return envTok, "stdio_token_env", ""
	}
	if autoProvision && trimmedRoot != emptyValue && fileutil.Exists(paths.ProjectDataDirPath(trimmedRoot)) {
		if tok, err := EnsureLoopbackDaemonToken(trimmedRoot); err == nil && tok != emptyValue {
			daemonPath := filepath.Join(filepath.Dir(paths.MCPConfigPath(trimmedRoot)), daemonTokenFilename)
			return tok, "auto_provisioned", daemonPath
		}
	}
	return "", "none", ""
}

func (s *Server) ensureLoopbackToken() string {
	if s == nil {
		return ""
	}
	if existing := s.LoopbackToken(); existing != emptyValue {
		return existing
	}
	tok, err := EnsureLoopbackDaemonToken(s.GetProjectRoot())
	if err != nil || tok == emptyValue {
		return ""
	}
	s.loopbackTokenMu.Lock()
	defer s.loopbackTokenMu.Unlock()
	if s.loopbackToken == emptyValue {
		s.loopbackToken = tok
	}
	return s.loopbackToken
}

func (s *Server) verifyLoopbackAdapterToken(initParams InitializeParams) bool {
	if s == nil || initParams.Capabilities == nil {
		return false
	}
	var candidate string
	if tok, ok := initParams.Capabilities[clientInfoDaemonTok].(string); ok {
		candidate = strings.TrimSpace(tok)
	}
	if candidate == emptyValue {
		if tok, ok := initParams.Capabilities[clientInfoStdioTok].(string); ok {
			candidate = strings.TrimSpace(tok)
		}
	}
	if candidate == emptyValue {
		return false
	}

	var expected []string
	if serverTok := s.LoopbackToken(); serverTok != emptyValue {
		expected = append(expected, serverTok)
	}
	if root := s.GetProjectRoot(); root != emptyValue {
		mcpDir := filepath.Dir(paths.MCPConfigPath(root))
		if tok := readTrimmedTokenFile(filepath.Join(mcpDir, daemonTokenFilename)); tok != emptyValue {
			expected = append(expected, tok)
		}
		if tok := readTrimmedTokenFile(filepath.Join(mcpDir, stdioTokenFilename)); tok != emptyValue {
			expected = append(expected, tok)
		}
	}
	for _, exp := range expected {
		if subtle.ConstantTimeCompare([]byte(exp), []byte(candidate)) == 1 {
			return true
		}
	}
	return false
}

// enforceAgentRegistry enforces that an agent uses the roles/profile from the registry
func enforceAgentRegistry(clientInfo map[string]any, agentConfig *AgentConfig) map[string]any {
	if agentConfig == nil {
		return clientInfo
	}

	// Enforce account_id if specified in registry
	if agentConfig.AccountID != emptyValue {
		clientInfo[clientInfoAccountID] = agentConfig.AccountID
	}

	// Enforce roles if specified in registry
	if len(agentConfig.Roles) > 0 {
		rolesAny := make([]any, len(agentConfig.Roles))
		for i, role := range agentConfig.Roles {
			rolesAny[i] = role
		}
		clientInfo[objects.FieldKeyRoles] = rolesAny
	}

	// Store expected profile for later use (not in clientInfo, but in server state)
	// Profile enforcement happens separately in handleInitialize

	return clientInfo
}

// getExpectedProfile returns the expected profile for an agent based on registry or role
func getExpectedProfile(agentConfig *AgentConfig, roles []string, defaultProfile string) string {
	// If agent has explicit profile in registry, use it
	if agentConfig != nil && agentConfig.Profile != emptyValue {
		return agentConfig.Profile
	}

	// Map roles to profiles (if no explicit profile in registry)
	// This ensures agents use appropriate profiles based on their roles
	roleProfileMap := map[string]string{
		"admin":          "mcp",      // Admin uses MCP profile for full access
		"founder":        "mcp",      // Founder uses MCP profile
		"executive":      "ai-agent", // Executive uses AI agent profile
		"owner":          "ai-agent", // Owner uses AI agent profile
		"developer":      "ai-agent", // Developer uses AI agent profile
		"viewer":         "ai-agent", // Viewer uses AI agent profile
		"observer_agent": "ai-agent", // Observer agent uses AI agent profile
		"test_agent":     "ai-agent", // Test agent uses AI agent profile
		"coder_agent":    "ai-agent", // Coder agent uses AI agent profile
		"collective":     "ai-agent", // Collective uses AI agent profile
	}

	// Check if any role has a specific profile mapping
	for _, role := range roles {
		if profile, ok := roleProfileMap[strings.ToLower(role)]; ok {
			return profile
		}
	}

	// Default to provided default profile or "ai-agent"
	if defaultProfile != emptyValue {
		return defaultProfile
	}
	return "ai-agent"
}
