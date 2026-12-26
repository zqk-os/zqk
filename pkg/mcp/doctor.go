package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/adapters/ide"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// DefaultDoctorProbes is the default number of pipelined stdio handshake probes.
	DefaultDoctorProbes = 3

	// DefaultDoctorProbeTimeout bounds each stdio handshake probe.
	DefaultDoctorProbeTimeout = 15 * time.Second

	// DefaultDoctorSideEffectTimeout bounds the subprocess run in --side-effects mode.
	DefaultDoctorSideEffectTimeout = 60 * time.Second

	doctorStatusPass = "pass"
	doctorStatusWarn = "warn"
	doctorStatusFail = "fail"

	doctorScannerInitBufBytes = 64 * 1024
	doctorScannerMaxBufBytes  = 8 * 1024 * 1024
)

// DoctorOptions configures RunDoctor.
type DoctorOptions struct {
	ProjectRoot       string
	HomeDir           string
	Host              string
	Probes            int
	ProbesSet         bool
	ProbeTimeout      time.Duration
	SideEffects       bool
	SideEffectCmd     []string
	SideEffectTimeout time.Duration
}

// DoctorCheck is a single validation check result.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// DoctorProbeResult captures one pipelined stdio MCP handshake probe.
type DoctorProbeResult struct {
	ProbeIndex      int    `json:"probe_index"`
	OK              bool   `json:"ok"`
	Skipped         bool   `json:"skipped,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
	ToolCount       int    `json:"tool_count"`
	SchemaBytes     int    `json:"schema_bytes"`
	EstimatedTokens int    `json:"estimated_tokens"`
	ServerName      string `json:"server_name,omitempty"`
	ServerVersion   string `json:"server_version,omitempty"`
	Error           string `json:"error,omitempty"`
}

// DoctorPinEntry describes one discovered MCP config pin during cross-root audit.
type DoctorPinEntry struct {
	Scope      string `json:"scope"`
	Label      string `json:"label"`
	Path       string `json:"path"`
	PinnedRoot string `json:"pinned_root"`
	Matches    bool   `json:"matches_project"`
}

// DoctorCrossRootAudit summarizes workspace and host-global pin alignment.
type DoctorCrossRootAudit struct {
	ForeignProjectPins []DoctorPinEntry `json:"foreign_project_pins,omitempty"`
	HostGlobalPins     []DoctorPinEntry `json:"host_global_pins,omitempty"`
}

// DoctorSideEffectChange describes one host-global config mutation detected in --side-effects mode.
type DoctorSideEffectChange struct {
	Label      string `json:"label"`
	Path       string `json:"path"`
	ChangeType string `json:"change_type"` // created | modified | deleted
	BeforeHash string `json:"before_hash,omitempty"`
	AfterHash  string `json:"after_hash,omitempty"`
}

// DoctorSideEffectsReport summarizes the --side-effects guard execution.
type DoctorSideEffectsReport struct {
	Command        []string                 `json:"command"`
	ExitCode       int                      `json:"exit_code"`
	CommandError   string                   `json:"command_error,omitempty"`
	WatchedConfigs int                      `json:"watched_configs"`
	Changes        []DoctorSideEffectChange `json:"changes,omitempty"`
	OK             bool                     `json:"ok"`
}

// DoctorReport is the full structured output of mcp doctor.
type DoctorReport struct {
	OK              bool                     `json:"ok"`
	Host            string                   `json:"host"`
	ProjectRoot     string                   `json:"project_root"`
	ConfigPath      string                   `json:"config_path,omitempty"`
	ServerKey       string                   `json:"server_key,omitempty"`
	ToolCount       int                      `json:"tool_count,omitempty"`
	SchemaBytes     int                      `json:"schema_bytes,omitempty"`
	EstimatedTokens int                      `json:"estimated_tokens,omitempty"`
	Checks          []DoctorCheck            `json:"checks,omitempty"`
	Probes          []DoctorProbeResult      `json:"probes,omitempty"`
	CrossRootAudit  DoctorCrossRootAudit     `json:"cross_root_audit"`
	Sovereignty     nodesovereignty.Report   `json:"sovereignty"`
	SideEffects     *DoctorSideEffectsReport `json:"side_effects,omitempty"`
}

func normalizeDoctorInputs(opts DoctorOptions) (projectRoot, homeDir string, err error) {
	projectRoot = strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return "", "", fmt.Errorf("project root is required")
	}
	if abs, absErr := filepath.Abs(projectRoot); absErr == nil {
		projectRoot = filepath.Clean(abs)
	}
	homeDir = strings.TrimSpace(opts.HomeDir)
	if homeDir == "" {
		if h, homeErr := fileutil.UserHomeDir(); homeErr == nil {
			homeDir = h
		}
	}
	return projectRoot, homeDir, nil
}

func runDoctorProbes(
	ctx context.Context,
	opts DoctorOptions,
	host, projectRoot string,
	serverCfg *mcpServerConfig,
	configValid bool,
	report *DoctorReport,
) {
	probeCount := opts.Probes
	if !opts.ProbesSet && probeCount == 0 {
		probeCount = DefaultDoctorProbes
	}
	if probeCount <= 0 {
		return
	}
	probeTimeout := opts.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = DefaultDoctorProbeTimeout
	}
	if !configValid || serverCfg == nil {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "stdio_probe",
			Status: doctorStatusFail,
			Detail: "skipped stdio handshake probes because host config validation failed",
		})
		report.OK = false
		return
	}

	clientName := doctorClientNameForHost(host)
	for i := 1; i <= probeCount; i++ {
		pr := runPipelinedStdioProbe(ctx, i, projectRoot, clientName, *serverCfg, probeTimeout)
		report.Probes = append(report.Probes, pr)
		if !pr.OK {
			report.OK = false
		} else if report.ToolCount == 0 && report.SchemaBytes == 0 {
			report.ToolCount = pr.ToolCount
			report.SchemaBytes = pr.SchemaBytes
			report.EstimatedTokens = pr.EstimatedTokens
		}
	}
}

func appendDoctorCrossRootAndSovereigntyChecks(projectRoot, homeDir string, report *DoctorReport) {
	audit := runDoctorCrossRootAudit(projectRoot, homeDir)
	report.CrossRootAudit = audit
	if len(audit.ForeignProjectPins) > 0 {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "cross_root_project_pins",
			Status: doctorStatusFail,
			Detail: fmt.Sprintf("%d config(s) inside project pin a different project root", len(audit.ForeignProjectPins)),
		})
		report.OK = false
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "cross_root_project_pins",
			Status: doctorStatusPass,
			Detail: "no project workspace configs pin a foreign root",
		})
	}

	if report.Sovereignty.Severity == nodesovereignty.SeverityHijacked {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "node_sovereignty",
			Status: doctorStatusFail,
			Detail: report.Sovereignty.ATTN,
		})
		report.OK = false
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "node_sovereignty",
			Status: doctorStatusPass,
			Detail: fmt.Sprintf("severity=%s active_host=%s", report.Sovereignty.Severity, report.Sovereignty.ActiveHost),
		})
	}
}

// RunDoctor executes host-faithful MCP diagnostics for the given project root.
func RunDoctor(ctx context.Context, opts DoctorOptions) (*DoctorReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	projectRoot, homeDir, err := normalizeDoctorInputs(opts)
	if err != nil {
		return nil, err
	}

	host := resolveDoctorHost(projectRoot, opts.Host)
	report := &DoctorReport{
		OK:          true,
		Host:        host,
		ProjectRoot: projectRoot,
		Sovereignty: nodesovereignty.AssessForHost(projectRoot, host),
	}

	if opts.SideEffects {
		if len(opts.SideEffectCmd) == 0 {
			return nil, fmt.Errorf("--side-effects requires a command after '--'")
		}
		seTimeout := opts.SideEffectTimeout
		if seTimeout <= 0 {
			seTimeout = DefaultDoctorSideEffectTimeout
		}
		seReport := runDoctorSideEffects(ctx, projectRoot, homeDir, opts.SideEffectCmd, seTimeout)
		report.SideEffects = seReport
		if !seReport.OK {
			report.OK = false
		}
		return report, nil
	}

	// 1. Config shape validation.
	configPath := resolveDoctorConfigPath(projectRoot, homeDir, host)
	report.ConfigPath = configPath
	serverKey, serverCfg, configChecks, configValid := validateDoctorConfigShape(projectRoot, host, configPath)
	report.ServerKey = serverKey
	report.Checks = append(report.Checks, configChecks...)
	if !configValid {
		report.OK = false
	}

	// 2. Host-faithful pipelined stdio handshake probes.
	runDoctorProbes(ctx, opts, host, projectRoot, serverCfg, configValid, report)

	// 3. Cross-root pin audit and node sovereignty checks.
	appendDoctorCrossRootAndSovereigntyChecks(projectRoot, homeDir, report)

	// 4. Claude Code host artifacts (hooks, skills, agents) (#2701).
	if host == nodesovereignty.HostClaudeCode {
		claudeChecks, claudeOK := validateClaudeCodeHostArtifacts(projectRoot)
		report.Checks = append(report.Checks, claudeChecks...)
		if !claudeOK {
			report.OK = false
		}
	}

	return report, nil
}

func validateClaudeHooksSettings(claudeDir, missingStatus string, strict bool) (DoctorCheck, bool) {
	settingsPath := filepath.Join(claudeDir, "settings.json")
	data, err := fileutil.ReadFile(settingsPath)
	if err != nil {
		return DoctorCheck{
			Name:   "claude_hooks",
			Status: missingStatus,
			Detail: fmt.Sprintf("missing %s (run '%s system agent-onboard --apply')", filepath.ToSlash(filepath.Join(".claude", "settings.json")), brand.ExecutableName()),
		}, !strict
	}

	var parsed map[string]any
	if jErr := json.Unmarshal(data, &parsed); jErr != nil {
		return DoctorCheck{
			Name:   "claude_hooks",
			Status: doctorStatusFail,
			Detail: fmt.Sprintf("invalid JSON in .claude/settings.json: %v", jErr),
		}, false
	}

	hooksObj, hasHooks := parsed["hooks"].(map[string]any)
	if !hasHooks || len(hooksObj) == 0 {
		return DoctorCheck{
			Name:   "claude_hooks",
			Status: missingStatus,
			Detail: ".claude/settings.json has no hooks configured",
		}, !strict
	}

	return DoctorCheck{
		Name:   "claude_hooks",
		Status: doctorStatusPass,
		Detail: fmt.Sprintf(".claude/settings.json present (%d hook event(s))", len(hooksObj)),
	}, true
}

// validateClaudeCodeHostArtifacts checks that Claude Code native hooks (.claude/settings.json),
// skills (.claude/skills), and exported agents (.claude/agents) are present (#2701).
// When a .claude/ directory exists (or .zqk/ + CLAUDE.md exist), missing artifacts fail doctor;
// in minimal MCP-only workspaces without .claude/, missing artifacts are reported as warnings.
func validateClaudeCodeHostArtifacts(projectRoot string) ([]DoctorCheck, bool) {
	claudeDir := filepath.Join(projectRoot, ".claude")
	strict := fileutil.Exists(claudeDir) || (fileutil.Exists(filepath.Join(projectRoot, paths.ProjectDataDir)) && fileutil.Exists(filepath.Join(projectRoot, "CLAUDE.md")))
	missingStatus := doctorStatusWarn
	if strict {
		missingStatus = doctorStatusFail
	}

	var checks []DoctorCheck
	ok := true

	// 1. .claude/settings.json hooks
	hooksCheck, hooksOK := validateClaudeHooksSettings(claudeDir, missingStatus, strict)
	checks = append(checks, hooksCheck)
	if !hooksOK {
		ok = false
	}

	// 2. .claude/skills
	skillsDir := filepath.Join(claudeDir, "skills")
	if entries, err := fileutil.ReadDir(skillsDir); err != nil || len(entries) == 0 {
		checks = append(checks, DoctorCheck{
			Name:   "claude_skills",
			Status: missingStatus,
			Detail: fmt.Sprintf("missing or empty .claude/skills (run '%s system agent-onboard --apply')", brand.ExecutableName()),
		})
		if strict {
			ok = false
		}
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "claude_skills",
			Status: doctorStatusPass,
			Detail: fmt.Sprintf(".claude/skills present (%d entries)", len(entries)),
		})
	}

	// 3. .claude/agents
	agentsDir := filepath.Join(claudeDir, "agents")
	if entries, err := fileutil.ReadDir(agentsDir); err != nil || len(entries) == 0 {
		checks = append(checks, DoctorCheck{
			Name:   "claude_agents",
			Status: missingStatus,
			Detail: fmt.Sprintf("missing or empty .claude/agents (run '%s system agent-onboard --apply')", brand.ExecutableName()),
		})
		if strict {
			ok = false
		}
	} else {
		checks = append(checks, DoctorCheck{
			Name:   "claude_agents",
			Status: doctorStatusPass,
			Detail: fmt.Sprintf(".claude/agents present (%d entries)", len(entries)),
		})
	}

	return checks, ok
}

func resolveDoctorHost(projectRoot, explicitHost string) string {
	if norm := nodesovereignty.NormalizeHost(explicitHost); norm != "" {
		return norm
	}
	detected := nodesovereignty.DetectActiveHost(projectRoot)
	if detected != "" && detected != nodesovereignty.HostUnknown {
		return detected
	}
	if fileutil.IsRegularFile(filepath.Join(projectRoot, ".mcp.json")) {
		return nodesovereignty.HostClaudeCode
	}
	if fileutil.IsRegularFile(filepath.Join(projectRoot, ".cursor", "mcp.json")) {
		return nodesovereignty.HostCursor
	}
	return nodesovereignty.HostClaudeCode
}

func resolveDoctorConfigPath(projectRoot, homeDir, host string) string {
	if host == nodesovereignty.HostAntigravity && strings.TrimSpace(homeDir) != "" {
		cleanHome := filepath.Clean(homeDir)
		for _, candidate := range []string{
			filepath.Join(cleanHome, ".gemini", "config", "mcp_config.json"),
			filepath.Join(cleanHome, ".gemini", "antigravity", "mcp_config.json"),
		} {
			if fileutil.IsRegularFile(candidate) {
				return candidate
			}
		}
	}
	return doctorConfigPathForHost(projectRoot, host)
}

func doctorConfigPathForHost(projectRoot, host string) string {
	switch host {
	case nodesovereignty.HostClaudeCode:
		return filepath.Join(projectRoot, ".mcp.json")
	case nodesovereignty.HostCursor:
		return filepath.Join(projectRoot, ".cursor", "mcp.json")
	case "ide":
		return filepath.Join(projectRoot, ".ide", "mcp.json")
	case "cline":
		return filepath.Join(projectRoot, ".cline", "mcp_settings.json")
	case "roo_code":
		return filepath.Join(projectRoot, ".roo", "mcp.json")
	default:
		return filepath.Join(projectRoot, ".mcp.json")
	}
}

func doctorClientNameForHost(host string) string {
	switch host {
	case nodesovereignty.HostClaudeCode:
		return "claude-code"
	case nodesovereignty.HostCursor:
		return "cursor"
	case nodesovereignty.HostAntigravity:
		return "antigravity"
	default:
		return "mcp-doctor"
	}
}

func findDoctorServerEntryForProject(servers map[string]mcpServerConfig, exeName, projectRoot string) (string, mcpServerConfig) {
	if trimmedRoot := strings.TrimSpace(projectRoot); trimmedRoot != "" {
		projectKey := exeName + "-" + filepath.Base(filepath.Clean(trimmedRoot))
		if e, exists := servers[projectKey]; exists {
			return projectKey, e
		}
		prefix := exeName + "-"
		for _, k := range slices.Sorted(maps.Keys(servers)) {
			if k != exeName && !strings.HasPrefix(k, prefix) {
				continue
			}
			if pin := extractServerConfigProjectPin(servers[k]); pin != "" && sameProjectRootPath(pin, trimmedRoot) {
				return k, servers[k]
			}
		}
	}
	return findDoctorServerEntry(servers, exeName)
}

func findDoctorServerEntry(servers map[string]mcpServerConfig, exeName string) (string, mcpServerConfig) {
	if e, exists := servers[exeName]; exists {
		return exeName, e
	}
	prefix := exeName + "-"
	for _, k := range slices.Sorted(maps.Keys(servers)) {
		if strings.HasPrefix(k, prefix) {
			return k, servers[k]
		}
	}
	return "", mcpServerConfig{}
}

func validateDoctorCommand(projectRoot, exeName, cmdStr string, portable bool) DoctorCheck {
	if cmdStr == "" {
		return DoctorCheck{Name: "config_command", Status: doctorStatusFail, Detail: "command is empty"}
	}
	if portable {
		if _, lookErr := exec.LookPath(cmdStr); lookErr != nil {
			return DoctorCheck{
				Name:   "config_command",
				Status: doctorStatusFail,
				Detail: fmt.Sprintf("portable launcher shell %q not found on PATH", cmdStr),
			}
		}
		if resolvedBin, binOK := resolvePortableMCPBinary(projectRoot, exeName); binOK {
			return DoctorCheck{
				Name:   "config_command",
				Status: doctorStatusPass,
				Detail: fmt.Sprintf("portable (%s) -> %s", cmdStr, resolvedBin),
			}
		}
		return DoctorCheck{
			Name:   "config_command",
			Status: doctorStatusFail,
			Detail: fmt.Sprintf("portable .mcp.json could not resolve %s in project bin/, git-common-dir bin/, or PATH", exeName),
		}
	}
	if filepath.IsAbs(cmdStr) {
		if fileutil.IsRegularFile(cmdStr) {
			return DoctorCheck{Name: "config_command", Status: doctorStatusPass, Detail: cmdStr}
		}
		return DoctorCheck{
			Name:   "config_command",
			Status: doctorStatusFail,
			Detail: fmt.Sprintf("configured absolute command does not exist: %s", cmdStr),
		}
	}
	if resolved, lookErr := exec.LookPath(cmdStr); lookErr == nil {
		return DoctorCheck{
			Name:   "config_command",
			Status: doctorStatusPass,
			Detail: fmt.Sprintf("%s -> %s", cmdStr, resolved),
		}
	}
	return DoctorCheck{
		Name:   "config_command",
		Status: doctorStatusFail,
		Detail: fmt.Sprintf("configured command %q not found on PATH", cmdStr),
	}
}

func validateDoctorArgs(host string, args []string, portable bool) DoctorCheck {
	if portable {
		return DoctorCheck{Name: "config_args", Status: doctorStatusPass, Detail: "portable sh -c launcher -> mcp serve"}
	}
	if host == nodesovereignty.HostClaudeCode {
		if len(args) == 2 && args[0] == "mcp" && args[1] == "serve" {
			return DoctorCheck{Name: "config_args", Status: doctorStatusPass, Detail: "args=[mcp serve]"}
		}
		return DoctorCheck{
			Name:   "config_args",
			Status: doctorStatusFail,
			Detail: fmt.Sprintf("expected args=[mcp serve] for %s, got %v", host, args),
		}
	}
	if len(args) >= 2 && args[0] == "mcp" && (args[1] == "serve" || args[1] == "ide-adapter") {
		return DoctorCheck{Name: "config_args", Status: doctorStatusPass, Detail: fmt.Sprintf("args=%v", args)}
	}
	return DoctorCheck{
		Name:   "config_args",
		Status: doctorStatusFail,
		Detail: fmt.Sprintf("unexpected MCP args for %s: %v", host, args),
	}
}

func validateDoctorConfigShape(projectRoot, host, configPath string) (string, *mcpServerConfig, []DoctorCheck, bool) {
	var checks []DoctorCheck
	ok := true
	addCheck := func(name, status, detail string) {
		checks = append(checks, DoctorCheck{Name: name, Status: status, Detail: detail})
		if status == doctorStatusFail {
			ok = false
		}
	}

	if !fileutil.IsRegularFile(configPath) {
		addCheck("config_exists", doctorStatusFail, fmt.Sprintf("host config file not found: %s", configPath))
		return "", nil, checks, false
	}
	addCheck("config_exists", doctorStatusPass, configPath)

	data, err := fileutil.ReadFile(configPath)
	if err != nil {
		addCheck("config_parse", doctorStatusFail, fmt.Sprintf("failed to read config: %v", err))
		return "", nil, checks, false
	}
	var parsed mcpConfig
	if err := json.Unmarshal(data, &parsed); err != nil {
		addCheck("config_parse", doctorStatusFail, fmt.Sprintf("invalid JSON: %v", err))
		return "", nil, checks, false
	}
	if len(parsed.MCPServers) == 0 {
		addCheck("config_servers", doctorStatusFail, "mcpServers is empty or missing")
		return "", nil, checks, false
	}

	exeName := brand.ExecutableName()
	serverKey, entry := findDoctorServerEntryForProject(parsed.MCPServers, exeName, projectRoot)
	if serverKey == "" {
		addCheck("config_server_entry", doctorStatusFail, fmt.Sprintf("no %q server entry found in mcpServers", exeName))
		return "", nil, checks, false
	}
	addCheck("config_server_entry", doctorStatusPass, fmt.Sprintf("found server key %q", serverKey))

	implicitStdioAllowed := host == nodesovereignty.HostAntigravity && filepath.Base(configPath) == "mcp_config.json"
	switch {
	case entry.Type == mcpTransportStdio:
		addCheck("config_type", doctorStatusPass, "type=stdio")
	case implicitStdioAllowed && strings.TrimSpace(entry.Type) == "":
		addCheck("config_type", doctorStatusPass, "type=stdio (implicit)")
	default:
		addCheck("config_type", doctorStatusFail, fmt.Sprintf("expected type=%q, got %q", mcpTransportStdio, entry.Type))
	}

	portable := IsPortableProjectMCPJSON(configPath) && IsPortableMCPServeCommand(entry.Command, entry.Args)
	cmdCheck := validateDoctorCommand(projectRoot, exeName, strings.TrimSpace(entry.Command), portable)
	addCheck(cmdCheck.Name, cmdCheck.Status, cmdCheck.Detail)

	argsCheck := validateDoctorArgs(host, entry.Args, portable)
	addCheck(argsCheck.Name, argsCheck.Status, argsCheck.Detail)

	scopeRes := VerifyServerProjectRootScope(configPath, projectRoot, entry.Command, entry.Args, entry.Env, entry.Cwd, false)
	if scopeRes.OK {
		addCheck("config_project_root_env", doctorStatusPass, scopeRes.Detail)
	} else {
		addCheck("config_project_root_env", doctorStatusFail, scopeRes.Detail)
	}

	return serverKey, &entry, checks, ok
}

const portableBinaryProbeTimeout = 3 * time.Second

func resolvePortableMCPBinary(projectRoot, exeName string) (string, bool) {
	localBin := filepath.Join(projectRoot, "bin", exeName)
	if isRunnableMCPBinary(localBin) {
		return localBin, true
	}
	gitCmd := execwrap.Command("git", "-C", projectRoot, "rev-parse", "--git-common-dir")
	if out, err := gitCmd.Output(); err == nil {
		gdir := strings.TrimSpace(string(out))
		if gdir != "" {
			if !filepath.IsAbs(gdir) {
				gdir = filepath.Join(projectRoot, gdir)
			}
			mainRoot := filepath.Clean(filepath.Dir(gdir))
			mainBin := filepath.Join(mainRoot, "bin", exeName)
			if isRunnableMCPBinary(mainBin) {
				return mainBin, true
			}
		}
	}
	if resolved, err := exec.LookPath(exeName); err == nil && isRunnableMCPBinary(resolved) {
		return resolved, true
	}
	return "", false
}

func isRunnableMCPBinary(path string) bool {
	if !isExecutableFile(path) {
		return false
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), portableBinaryProbeTimeout)
	defer cancel()
	cmd := execwrap.CommandContext(probeCtx, path, "--version")
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run() == nil
}

func isExecutableFile(path string) bool {
	info, err := fileutil.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

type jsonRPCProbeMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type lockedDoctorBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedDoctorBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedDoctorBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func parentCancelProbeError(parentErr error, skipped bool) string {
	if errors.Is(parentErr, context.DeadlineExceeded) {
		if skipped {
			return "skipped: parent deadline exceeded"
		}
		return "parent deadline exceeded during probe"
	}
	if skipped {
		return "skipped: parent context canceled"
	}
	return "parent context canceled during probe"
}

func buildDoctorProbeEnv(projectRoot string, cfg mcpServerConfig) []string {
	baseEnv := os.Environ()
	var env []string
	portableProbe := IsPortableMCPServeCommand(cfg.Command, cfg.Args)
	for _, kv := range baseEnv {
		if portableProbe && strings.HasPrefix(kv, "CLAUDE_PROJECT_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	if portableProbe {
		env = append(env, "CLAUDE_PROJECT_DIR="+projectRoot)
	}
	for k, v := range cfg.Env {
		env = append(env, k+"="+v)
	}
	return env
}

func marshalDoctorProbePayload(clientName string) ([]byte, error) {
	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo": map[string]any{
				"name":    clientName,
				"version": "1.0.0",
			},
		},
	}
	initializedNotif := map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}
	toolsListReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	}

	var payload bytes.Buffer
	for _, msg := range []any{initReq, initializedNotif, toolsListReq} {
		b, mErr := json.Marshal(msg)
		if mErr != nil {
			return nil, mErr
		}
		payload.Write(b)
		payload.WriteByte('\n')
	}
	return payload.Bytes(), nil
}

func cleanupDoctorProbeProcess(stdin io.Closer, cmd *exec.Cmd) {
	if err := stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		logging.LogSwallowedError(err)
	}
	if cmd.Process != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			logging.LogSwallowedError(err)
		}
	}
	if err := cmd.Wait(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func handleDoctorProbeLine(line []byte, rr *doctorProbeReadResult) bool {
	var msg jsonRPCProbeMsg
	if err := json.Unmarshal(line, &msg); err != nil {
		rr.err = classifyMalformedStdioLine(line)
		rr.hasDiagnostic = true
		return true
	}
	idStr := strings.TrimSpace(string(msg.ID))
	if idStr == "" || idStr == "null" {
		return false
	}
	if msg.Error != nil {
		rr.err = fmt.Errorf("JSON-RPC error (id=%s, code=%d): %s", idStr, msg.Error.Code, msg.Error.Message)
		rr.hasDiagnostic = true
		return true
	}

	switch idStr {
	case "1":
		var initRes struct {
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		}
		if len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, &initRes); err != nil {
				logging.LogSwallowedError(err)
			}
		}
		rr.serverName = initRes.ServerInfo.Name
		rr.serverVersion = initRes.ServerInfo.Version
		rr.gotInit = true
	case "2":
		var toolsRes struct {
			Tools []json.RawMessage `json:"tools"`
		}
		if err := json.Unmarshal(msg.Result, &toolsRes); err != nil {
			rr.err = fmt.Errorf("decode tools/list result: %w", err)
			rr.hasDiagnostic = true
			return true
		}
		rr.toolCount = len(toolsRes.Tools)
		rr.schemaBytes = len(msg.Result)
		rr.gotTools = true
	}
	return rr.gotInit && rr.gotTools
}

func readDoctorProbeResponses(stdout io.Reader) doctorProbeReadResult {
	var rr doctorProbeReadResult
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, doctorScannerInitBufBytes), doctorScannerMaxBufBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if handleDoctorProbeLine(line, &rr) {
			return rr
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		rr.err = fmt.Errorf("stdout scan error: %w", err)
	} else if !rr.gotInit || !rr.gotTools {
		rr.err = fmt.Errorf("server closed stdio before completing handshake (init=%v tools=%v)", rr.gotInit, rr.gotTools)
	}
	return rr
}

func formatDoctorProbeError(ctx, probeCtx context.Context, timeout time.Duration, probeErr error, stderrBuf *lockedDoctorBuffer) string {
	if parentErr := ctx.Err(); parentErr != nil {
		return parentCancelProbeError(parentErr, false)
	}
	if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("probe timed out after %s", timeout)
	}
	errMsg := probeErr.Error()
	if se := strings.TrimSpace(stderrBuf.String()); se != "" {
		errMsg += " (stderr: " + truncateDoctorLine(se, 200) + ")"
	}
	return errMsg
}

func runPipelinedStdioProbe(ctx context.Context, probeIdx int, projectRoot, clientName string, cfg mcpServerConfig, timeout time.Duration) DoctorProbeResult {
	start := time.Now()
	res := DoctorProbeResult{ProbeIndex: probeIdx}

	if parentErr := ctx.Err(); parentErr != nil {
		res.Skipped = true
		res.Error = parentCancelProbeError(parentErr, true)
		return res
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := execwrap.CommandContext(probeCtx, cfg.Command, cfg.Args...)
	if strings.TrimSpace(cfg.Cwd) != "" {
		cmd.Dir = cfg.Cwd
	} else {
		cmd.Dir = projectRoot
	}
	cmd.Env = buildDoctorProbeEnv(projectRoot, cfg)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		res.Error = fmt.Sprintf("stdin pipe: %v", err)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		res.Error = fmt.Sprintf("stdout pipe: %v", err)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	var stderrBuf lockedDoctorBuffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		if parentErr := ctx.Err(); parentErr != nil {
			res.Skipped = true
			res.Error = parentCancelProbeError(parentErr, true)
		} else {
			res.Error = fmt.Sprintf("spawn failed: %v", err)
		}
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	defer cleanupDoctorProbeProcess(stdin, cmd)

	payloadBytes, mErr := marshalDoctorProbePayload(clientName)
	if mErr != nil {
		res.Error = fmt.Sprintf("marshal probe request: %v", mErr)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}

	var writeErr error
	if _, err := stdin.Write(payloadBytes); err != nil {
		writeErr = err
		if closeErr := stdin.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			logging.LogSwallowedError(closeErr)
		}
	}

	doneCh := make(chan doctorProbeReadResult, 1)
	goroutinelabels.NewGoroutine("mcp_doctor_probe_reader", "reading pipelined stdio MCP probe responses").StartSimple(func() {
		doneCh <- readDoctorProbeResponses(stdout)
	})

	select {
	case <-probeCtx.Done():
		if parentErr := ctx.Err(); parentErr != nil {
			res.Error = parentCancelProbeError(parentErr, false)
		} else {
			res.Error = fmt.Sprintf("probe timed out after %s", timeout)
		}
	case rr := <-doneCh:
		probeErr := resolveDoctorProbeError(writeErr, rr)
		if probeErr != nil {
			res.Error = formatDoctorProbeError(ctx, probeCtx, timeout, probeErr, &stderrBuf)
		} else {
			res.OK = true
			res.ToolCount = rr.toolCount
			res.SchemaBytes = rr.schemaBytes
			res.EstimatedTokens = rr.schemaBytes / 4
			res.ServerName = rr.serverName
			res.ServerVersion = rr.serverVersion
		}
	}

	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

type doctorProbeReadResult struct {
	gotInit       bool
	gotTools      bool
	hasDiagnostic bool
	toolCount     int
	schemaBytes   int
	serverName    string
	serverVersion string
	err           error
}

// resolveDoctorProbeError prefers explicit stdout diagnostics (such as non-JSON
// stdout pollution, interleaved JSON-RPC frames, or partial handshake drops)
// over an earlier stdin write error (e.g., EPIPE when the server exited after
// printing a banner).
func resolveDoctorProbeError(writeErr error, rr doctorProbeReadResult) error {
	if writeErr != nil && ((!rr.hasDiagnostic && !rr.gotInit && !rr.gotTools) || rr.err == nil) {
		return fmt.Errorf("write pipelined requests: %w", writeErr)
	}
	return rr.err
}

func classifyMalformedStdioLine(line []byte) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	var first, second json.RawMessage
	if dec.Decode(&first) == nil && dec.Decode(&second) == nil &&
		bytes.HasPrefix(bytes.TrimSpace(first), []byte("{")) &&
		bytes.HasPrefix(bytes.TrimSpace(second), []byte("{")) {
		return fmt.Errorf("interleaved JSON-RPC frames on single stdout line: %s", truncateDoctorLine(string(line), 160))
	}
	return fmt.Errorf("non-JSON stdout pollution: %s", truncateDoctorLine(string(line), 160))
}

func truncateDoctorLine(s string, maxLen int) string {
	return strutil.TruncateRunesWithSuffix(strings.ReplaceAll(s, "\n", " "), maxLen)
}

func runDoctorCrossRootAudit(projectRoot, homeDir string) DoctorCrossRootAudit {
	var audit DoctorCrossRootAudit

	// 1. Check all workspace configs inside projectRoot.
	seenWorkspace := make(map[string]struct{})
	for _, a := range ide.All() {
		label, cfgPath := a.WorkspaceConfig(projectRoot)
		if label == "" || cfgPath == "" || !fileutil.IsRegularFile(cfgPath) {
			continue
		}
		clean := filepath.Clean(cfgPath)
		if _, dup := seenWorkspace[clean]; dup {
			continue
		}
		seenWorkspace[clean] = struct{}{}
		pin := strings.TrimSpace(nodesovereignty.ReadGlobalMCPPin(clean))
		if pin == "" {
			continue
		}
		if !sameProjectRootPath(pin, projectRoot) {
			audit.ForeignProjectPins = append(audit.ForeignProjectPins, DoctorPinEntry{
				Scope:      "workspace",
				Label:      label,
				Path:       clean,
				PinnedRoot: pin,
				Matches:    false,
			})
		}
	}

	// 2. Check all known host-global configs.
	if homeDir != "" {
		globals := collectGlobalConfigSnapshotTargets(homeDir)
		labels := make([]string, 0, len(globals))
		for label := range globals {
			labels = append(labels, label)
		}
		sort.Strings(labels)
		for _, label := range labels {
			cfgPath := globals[label]
			if !fileutil.IsRegularFile(cfgPath) {
				continue
			}
			pin := strings.TrimSpace(nodesovereignty.ReadGlobalMCPPin(cfgPath))
			if pin == "" {
				continue
			}
			audit.HostGlobalPins = append(audit.HostGlobalPins, DoctorPinEntry{
				Scope:      "global",
				Label:      label,
				Path:       cfgPath,
				PinnedRoot: pin,
				Matches:    sameProjectRootPath(pin, projectRoot),
			})
		}
	}

	return audit
}

type globalFileSnapshot struct {
	Exists  bool
	Size    int64
	ModTime time.Time
	SHA256  string
}

func collectGlobalConfigSnapshotTargets(homeDir string) map[string]string {
	targets := ide.AllGlobalConfigPaths(homeDir)
	if strings.TrimSpace(homeDir) == "" {
		return targets
	}
	cleanHome := filepath.Clean(homeDir)
	switch runtime.GOOS {
	case "darwin":
		targets["Claude Desktop"] = filepath.Join(cleanHome, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	case "windows":
		if appData := zqkenv.OSAppData().Get(); appData != "" {
			targets["Claude Desktop"] = filepath.Join(appData, "Claude", "claude_desktop_config.json")
		}
	}
	targets["Antigravity (Global)"] = filepath.Join(cleanHome, ".gemini", "antigravity", "mcp_config.json")
	targets["Gemini (Global)"] = filepath.Join(cleanHome, ".gemini", "config", "mcp_config.json")
	targets["Windsurf (Global)"] = filepath.Join(cleanHome, ".codeium", "windsurf", "mcp_config.json")
	return targets
}

func snapshotGlobalConfigs(targets map[string]string) map[string]globalFileSnapshot {
	snap := make(map[string]globalFileSnapshot, len(targets))
	for label, p := range targets {
		st, err := fileutil.Stat(p)
		if err != nil || st.IsDir() {
			snap[label] = globalFileSnapshot{Exists: false}
			continue
		}
		data, rErr := fileutil.ReadFile(p)
		hash := ""
		if rErr == nil {
			sum := sha256.Sum256(data)
			hash = hex.EncodeToString(sum[:])
		}
		snap[label] = globalFileSnapshot{
			Exists:  true,
			Size:    st.Size(),
			ModTime: st.ModTime().UTC(),
			SHA256:  hash,
		}
	}
	return snap
}

func runDoctorSideEffects(ctx context.Context, projectRoot, homeDir string, cmdArgs []string, timeout time.Duration) *DoctorSideEffectsReport {
	targets := collectGlobalConfigSnapshotTargets(homeDir)
	before := snapshotGlobalConfigs(targets)

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := execwrap.CommandContext(runCtx, cmdArgs[0], cmdArgs[1:]...)
	cmd.Dir = projectRoot
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	runErr := cmd.Run()
	exitCode := 0
	cmdErrStr := ""
	if runErr != nil {
		cmdErrStr = runErr.Error()
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	after := snapshotGlobalConfigs(targets)

	labels := sortedStringMapKeys(targets)

	var changes []DoctorSideEffectChange
	for _, label := range labels {
		b := before[label]
		a := after[label]
		p := targets[label]
		switch {
		case !b.Exists && a.Exists:
			changes = append(changes, DoctorSideEffectChange{
				Label:      label,
				Path:       p,
				ChangeType: "created",
				AfterHash:  a.SHA256,
			})
		case b.Exists && !a.Exists:
			changes = append(changes, DoctorSideEffectChange{
				Label:      label,
				Path:       p,
				ChangeType: "deleted",
				BeforeHash: b.SHA256,
			})
		case b.Exists && a.Exists && (b.SHA256 != a.SHA256 || b.Size != a.Size || !b.ModTime.Equal(a.ModTime)):
			changes = append(changes, DoctorSideEffectChange{
				Label:      label,
				Path:       p,
				ChangeType: "modified",
				BeforeHash: b.SHA256,
				AfterHash:  a.SHA256,
			})
		}
	}

	return &DoctorSideEffectsReport{
		Command:        append([]string(nil), cmdArgs...),
		ExitCode:       exitCode,
		CommandError:   cmdErrStr,
		WatchedConfigs: len(targets),
		Changes:        changes,
		OK:             runErr == nil && len(changes) == 0,
	}
}
