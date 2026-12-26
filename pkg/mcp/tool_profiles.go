package mcp

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// ToolProfileMinimal exposes only core kernel read/query, guidance, blockers,
	// object CRUD, and status/reporting tools. Excludes host-duplicated file/shell
	// tools and diagnostic/test-only tools.
	ToolProfileMinimal = "minimal"

	// ToolProfileKernel exposes all kernel/workflow/object/feed/eval/grep/graph/report
	// tools while still excluding host-duplicated file/shell and test-only tools.
	ToolProfileKernel = "kernel"

	// ToolProfileFull exposes all registered tools (backwards-compatible superset
	// for hosts without native file/shell tools).
	ToolProfileFull = "full"

	// DefaultToolProfile is the default MCP tool profile when none is specified
	// via --profile, ZQK_MCP_PROFILE, or mcp_server.tools.profile.
	DefaultToolProfile = ToolProfileMinimal
)

// hostDuplicatedAndDiagnosticTools are excluded from both minimal and kernel profiles.
var hostDuplicatedAndDiagnosticTools = map[string]bool{
	"read_file":        true,
	"write_file":       true,
	"read_code":        true,
	"write_code":       true,
	"execute_bash":     true,
	"test_echo":        true,
	"get_tool_metrics": true,
	"server_shutdown":  true,
}

// minimalProfileToolSuffixes defines the curated core kernel tool surface for
// the minimal profile (ADR-0049 18-tool core: orientation, code search, context prep,
// feed read/wake, test verification, ZPARQL query, guidance, blockers, object CRUD,
// and status/reporting).
var minimalProfileToolSuffixes = map[string]bool{
	"system_status":             true,
	"system_check":              true,
	"object_list":               true,
	"object_get":                true,
	"object_count":              true,
	"object_create":             true,
	"object_update":             true,
	"create_object_interactive": true,
	"workflow_whats_next":       true,
	"whats_next":                true,
	"grep":                      true,
	"agent_prepare_context":     true,
	"prepare_context":           true,
	"feed_read":                 true,
	"feed_pending":              true,
	"feed_wake":                 true,
	"test_run":                  true,
	"query":                     true,
	"request_guidance":          true,
	"report_blockers":           true,
	"report_pcs":                true,
	"report_vitality":           true,
	"get_project_context":       true,
	"observer_search":           true,
}

// NormalizeToolProfile validates and normalizes a raw MCP tool profile string.
// An empty string resolves to DefaultToolProfile.
func NormalizeToolProfile(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return DefaultToolProfile, nil
	}
	switch norm {
	case ToolProfileMinimal, ToolProfileKernel, ToolProfileFull:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid MCP tool profile %q (expected %s, %s, or %s)",
			raw, ToolProfileMinimal, ToolProfileKernel, ToolProfileFull)
	}
}

// ResolveToolProfile resolves the active MCP tool profile using precedence:
// explicit CLI flag > ZQK_MCP_PROFILE env var > config mcp_server.tools.profile > DefaultToolProfile.
func ResolveToolProfile(explicit string, cfg *ServerConfig) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return NormalizeToolProfile(s)
	}
	if s := strings.TrimSpace(zqkenv.MCPProfile().Get()); s != "" {
		return NormalizeToolProfile(s)
	}
	if cfg != nil && strings.TrimSpace(cfg.MCPServer.Tools.Profile) != "" {
		return NormalizeToolProfile(cfg.MCPServer.Tools.Profile)
	}
	return DefaultToolProfile, nil
}

// toolSuffixForProfile normalizes a registered tool name (with or without brand prefix)
// to its unprefixed suffix for profile membership checks.
func toolSuffixForProfile(toolName string) string {
	trimmed := strings.TrimSpace(toolName)
	prefix := GetToolPrefix()
	if prefix != "" && strings.HasPrefix(trimmed, prefix) {
		trimmed = strings.TrimPrefix(trimmed, prefix)
	} else if strings.HasPrefix(trimmed, "zqk_") {
		trimmed = strings.TrimPrefix(trimmed, "zqk_")
	}
	return strings.ToLower(trimmed)
}

// IsToolAllowedInProfile reports whether toolName should be exposed under the given profile.
func IsToolAllowedInProfile(toolName, profile string) bool {
	norm, err := NormalizeToolProfile(profile)
	if err != nil {
		norm = DefaultToolProfile
	}
	if norm == ToolProfileFull {
		return true
	}

	suffix := toolSuffixForProfile(toolName)
	if hostDuplicatedAndDiagnosticTools[suffix] {
		return false
	}
	if norm == ToolProfileKernel {
		return true
	}
	return minimalProfileToolSuffixes[suffix]
}

// SetToolProfile sets an explicit MCP tool profile override (e.g. from --profile).
func (s *Server) SetToolProfile(profile string) error {
	if strings.TrimSpace(profile) == "" {
		s.configMu.Lock()
		s.toolProfile = ""
		s.configMu.Unlock()
		return nil
	}
	norm, err := NormalizeToolProfile(profile)
	if err != nil {
		return err
	}
	s.configMu.Lock()
	s.toolProfile = norm
	s.configMu.Unlock()
	return nil
}

func (s *Server) snapshotProfileInputs() (string, *ServerConfig) {
	s.configMu.RLock()
	explicit := s.toolProfile
	cfg := s.config
	s.configMu.RUnlock()
	return explicit, cfg
}

// ValidateToolProfile validates and returns the effective MCP tool profile for this server.
// Unlike GetToolProfile, it fails closed on invalid ZQK_MCP_PROFILE or config values.
func (s *Server) ValidateToolProfile() (string, error) {
	explicit, cfg := s.snapshotProfileInputs()
	return ResolveToolProfile(explicit, cfg)
}

// GetToolProfile returns the effective MCP tool profile for this server.
func (s *Server) GetToolProfile() string {
	profile, err := s.ValidateToolProfile()
	if err != nil {
		return DefaultToolProfile
	}
	return profile
}

// hasExplicitToolProfile reports whether a profile was explicitly chosen via
// Server.SetToolProfile, ZQK_MCP_PROFILE, or config mcp_server.tools.profile.
func (s *Server) hasExplicitToolProfile() bool {
	explicit, cfg := s.snapshotProfileInputs()
	if strings.TrimSpace(explicit) != "" {
		return true
	}
	if strings.TrimSpace(zqkenv.MCPProfile().Get()) != "" {
		return true
	}
	return cfg != nil && strings.TrimSpace(cfg.MCPServer.Tools.Profile) != ""
}

// ApplyToolProfile filters registered tools on the server to match the given profile.
func (s *Server) ApplyToolProfile(profile string) {
	norm, err := NormalizeToolProfile(profile)
	if err != nil {
		norm = DefaultToolProfile
	}
	s.toolProfileApplied.Store(true)
	if norm == ToolProfileFull {
		return
	}

	logging.LogSwallowedError(concurrency.RunInLockWithLogger(
		&s.toolsMu, LockNameMcpServerApplyToolProfile, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			for name := range s.tools {
				if !IsToolAllowedInProfile(name, norm) {
					delete(s.tools, name)
				}
			}
			s.toolsCache.Store(mapValues(s.tools))
			return nil
		},
	))
}

// applyEffectiveToolProfile applies the resolved tool profile unless an explicit
// allowlist is configured without an explicit profile (preserving legacy allowlist configs).
func (s *Server) applyEffectiveToolProfile() {
	s.configMu.RLock()
	cfg := s.config
	s.configMu.RUnlock()

	if cfg != nil && len(cfg.MCPServer.Tools.Allowlist) > 0 && !s.hasExplicitToolProfile() {
		return
	}
	s.ApplyToolProfile(s.GetToolProfile())
}
