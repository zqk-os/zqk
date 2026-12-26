// Package nodesovereignty detects cross-root LaunchAgent/MCP hijacks and records intentional hops.
package nodesovereignty

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

var goTestTempSegmentRe = regexp.MustCompile(`^Test[A-Z][A-Za-z0-9_]*`)

// FeedNotifier is an optional hook invoked by RecordHop to append feed events without an import cycle.
var FeedNotifier func(projectRoot, actor, message string)

// SetFeedNotifier configures the feed notification callback.
func SetFeedNotifier(fn func(projectRoot, actor, message string)) {
	FeedNotifier = fn
}

const (
	SeverityOK       = "ok"
	SeverityInfo     = "info"
	SeverityDegraded = "degraded"
	SeverityHijacked = "hijacked"

	HostClaudeCode  = "claude_code"
	HostCursor      = "cursor"
	HostAntigravity = "antigravity"
	HostUnknown     = "unknown"

	hopStateRel = "node_sovereignty/last_hop.json" // under ProjectDataDir/state
)

// Conflict is one sovereignty mismatch (MCP pin, env, cwd, etc.).
type Conflict struct {
	Code     string `json:"code"`
	Detail   string `json:"detail"`
	Severity string `json:"severity"`
}

// Report is the doctor / whats-next node_sovereignty block.
type Report struct {
	SeatedRoot string     `json:"seated_root"`
	RootID     string     `json:"root_id"`
	ActiveHost string     `json:"active_host,omitempty"`
	CWD        string     `json:"cwd,omitempty"`
	EnvRoot    string     `json:"env_root,omitempty"`
	MCPPin     string     `json:"mcp_pin,omitempty"`
	Conflicts  []Conflict `json:"conflicts,omitempty"`
	Severity   string     `json:"severity"`
	ATTN       string     `json:"attn,omitempty"`
}

// HopRecord is stamped on intentional seated-root switch / federate attach.
type HopRecord struct {
	FromRoot string `json:"from_root"`
	ToRoot   string `json:"to_root"`
	RootID   string `json:"root_id"`
	Reason   string `json:"reason"`
	Actor    string `json:"actor"`
	At       string `json:"at"`
}

// NormalizeHost canonicalizes host identifiers (e.g. "claude-code" -> "claude_code").
func NormalizeHost(host string) string {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "", "auto":
		return ""
	case "claude", "claude-code", "claude_code", "claudecode":
		return HostClaudeCode
	case "cursor":
		return HostCursor
	case "antigravity", "antigravity-cli", "antigravity_cli", "antigravity-ide", "agy", "agy-cli", "gemini", "gemini-cli":
		return HostAntigravity
	default:
		return strings.ToLower(strings.TrimSpace(host))
	}
}

// DetectActiveHost infers the active IDE/agent host from session environment variables,
// falling back to project-local config cues when no host env var is present.
func DetectActiveHost(seatedRoot string) string {
	if strings.TrimSpace(os.Getenv("CLAUDECODE")) != "" ||
		strings.TrimSpace(os.Getenv("CLAUDE_CODE_ENTRYPOINT")) != "" {
		return HostClaudeCode
	}
	if strings.TrimSpace(os.Getenv("CURSOR_TRACE_ID")) != "" ||
		strings.TrimSpace(os.Getenv("CURSOR_AGENT")) != "" ||
		strings.TrimSpace(os.Getenv("CURSOR_SESSION_ID")) != "" {
		return HostCursor
	}
	if strings.TrimSpace(os.Getenv("ANTIGRAVITY_AGENT")) != "" ||
		strings.TrimSpace(os.Getenv("ANTIGRAVITY_SESSION_ID")) != "" ||
		strings.TrimSpace(os.Getenv("GEMINI_CLI")) != "" {
		return HostAntigravity
	}
	if strings.TrimSpace(seatedRoot) != "" {
		hasClaudeProject := fileutil.IsRegularFile(filepath.Join(seatedRoot, ".mcp.json"))
		hasCursorProject := fileutil.IsRegularFile(filepath.Join(seatedRoot, ".cursor", "mcp.json"))
		if hasClaudeProject && !hasCursorProject {
			return HostClaudeCode
		}
	}
	return HostUnknown
}

// Assess compares seated root vs cwd, env, and the active host's MCP pin when present.
func Assess(seatedRoot string) Report {
	return AssessForHost(seatedRoot, "")
}

// AssessForHost compares seated root vs cwd, env, and host-scoped MCP pins.
// Unrelated hosts' global MCP pins are recorded as informational advisories (SeverityInfo)
// rather than escalating to SeverityHijacked (#1336).
func AssessForHost(seatedRoot, explicitHost string) Report {
	abs := filepath.Clean(strings.TrimSpace(seatedRoot))
	activeHost := NormalizeHost(explicitHost)
	if activeHost == "" {
		activeHost = DetectActiveHost(abs)
	}

	rep := Report{
		SeatedRoot: abs,
		RootID:     hostservice.RootID(abs),
		ActiveHost: activeHost,
		Severity:   SeverityOK,
		EnvRoot:    strings.TrimSpace(zqkenv.ProjectRoot().Get()),
	}
	if cwd, err := fileutil.Getwd(); err == nil {
		rep.CWD = filepath.Clean(cwd)
	}

	assessEnvRootMismatch(&rep, abs)
	probeGlobal := shouldProbeGlobalMCP(abs)
	assessHostMCPPins(&rep, abs, activeHost, probeGlobal)
	assessCWDOutsideRoot(&rep, abs, probeGlobal)
	formatReportATTN(&rep, abs)
	return rep
}

func addReportConflict(rep *Report, code, detail, sev string) {
	rep.Conflicts = append(rep.Conflicts, Conflict{Code: code, Detail: detail, Severity: sev})
	if sev == SeverityHijacked || (sev == SeverityDegraded && rep.Severity != SeverityHijacked) {
		rep.Severity = sev
	}
}

func assessEnvRootMismatch(rep *Report, abs string) {
	if rep.EnvRoot == "" {
		return
	}
	envAbs, err := filepath.Abs(rep.EnvRoot)
	if err != nil {
		return
	}
	envAbs = filepath.Clean(envAbs)
	rep.EnvRoot = envAbs
	if envAbs != abs {
		addReportConflict(rep, "env_project_root_mismatch", "ZQK_PROJECT_ROOT="+envAbs+" seated="+abs, SeverityHijacked)
	}
}

func assessProjectMCPPin(rep *Report, abs, cfgPath, code, label string) {
	if !fileutil.IsRegularFile(cfgPath) {
		return
	}
	pin := normalizePinAbs(ReadGlobalMCPPin(cfgPath))
	if pin == "" {
		return
	}
	rep.MCPPin = pin
	if pin != abs {
		addReportConflict(rep, code, label+" pins "+pin+" but seated root is "+abs, SeverityHijacked)
	}
}

func assessHostMCPPins(rep *Report, abs, activeHost string, probeGlobal bool) {
	switch activeHost {
	case HostClaudeCode, HostAntigravity:
		// Active host uses project-local .mcp.json as authoritative MCP config;
		// unrelated host global MCP pins (e.g. ~/.cursor/mcp.json) are advisory only.
		assessProjectMCPPin(rep, abs, filepath.Join(abs, ".mcp.json"), "project_mcp_pin_mismatch", "project .mcp.json")
		if probeGlobal {
			for _, gp := range detectAllGlobalMCPPins() {
				if gp.pin != "" && gp.pin != abs {
					addReportConflict(rep, "other_host_global_mcp_pin", "unrelated host ("+gp.vendor+") global mcp config pins "+gp.pin+" (advisory only for "+activeHost+")", SeverityInfo)
				}
			}
		}

	case HostCursor:
		// Active host is Cursor: check project .cursor/mcp.json and global ~/.cursor/mcp.json.
		assessProjectMCPPin(rep, abs, filepath.Join(abs, ".cursor", "mcp.json"), "workspace_mcp_pin_mismatch", "project .cursor/mcp.json")
		if probeGlobal {
			assessCursorGlobalPins(rep, abs)
		}

	default:
		if probeGlobal {
			if pin := normalizePinAbs(detectGlobalMCPPin()); pin != "" {
				rep.MCPPin = pin
				if pin != abs {
					addReportConflict(rep, "global_mcp_pin_mismatch", "global mcp.json pins "+pin+" but seated root is "+abs, SeverityHijacked)
				}
			}
		}
	}
}

func assessCursorGlobalPins(rep *Report, abs string) {
	for _, gp := range detectAllGlobalMCPPins() {
		if gp.pin == "" {
			continue
		}
		if strings.EqualFold(gp.vendor, HostCursor) {
			rep.MCPPin = gp.pin
			if gp.pin != abs {
				addReportConflict(rep, "global_mcp_pin_mismatch", "global mcp.json pins "+gp.pin+" but seated root is "+abs, SeverityHijacked)
			}
		} else if gp.pin != abs {
			addReportConflict(rep, "other_host_global_mcp_pin", "unrelated host ("+gp.vendor+") global mcp config pins "+gp.pin+" (advisory only for "+HostCursor+")", SeverityInfo)
		}
	}
}

func assessCWDOutsideRoot(rep *Report, abs string, probeGlobal bool) {
	if rep.CWD == "" || rep.CWD == abs || !probeGlobal {
		return
	}
	// cwd often is a worktree or subdir — degraded, not hijacked, unless env also diverges.
	// Skip under Go test TempDir seated roots (cwd is the package under test).
	if !strings.HasPrefix(rep.CWD, abs+string(os.PathSeparator)) {
		sev := SeverityDegraded
		if rep.Severity == SeverityHijacked {
			sev = SeverityHijacked
		}
		addReportConflict(rep, "cwd_outside_seated_root", "cwd="+rep.CWD+" seated="+abs, sev)
	}
}

func formatReportATTN(rep *Report, abs string) {
	if rep.Severity == SeverityOK {
		return
	}
	rep.ATTN = "ATTN NODE " + strings.ToUpper(rep.Severity) + ": seated_root=" + abs + " root_id=" + rep.RootID
	if rep.MCPPin != "" && rep.MCPPin != abs {
		rep.ATTN += " mcp_pin=" + rep.MCPPin
	}
	if rep.EnvRoot != "" && rep.EnvRoot != abs {
		rep.ATTN += " env_root=" + rep.EnvRoot
	}
}

type globalHostPin struct {
	vendor string
	path   string
	pin    string
}

func normalizePinAbs(pin string) string {
	pin = strings.TrimSpace(pin)
	if pin == "" {
		return ""
	}
	pinAbs, err := filepath.Abs(pin)
	if err != nil {
		return ""
	}
	return filepath.Clean(pinAbs)
}

func detectAllGlobalMCPPins() []globalHostPin {
	adapters := snapshotIDEPinAdapters()

	var out []globalHostPin
	seen := make(map[string]struct{})
	for _, a := range adapters {
		cfgPath := a.GlobalConfigPath()
		if cfgPath == "" || !fileutil.IsRegularFile(cfgPath) {
			continue
		}
		clean := filepath.Clean(cfgPath)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		if pin := normalizePinAbs(a.ReadPin(cfgPath)); pin != "" {
			out = append(out, globalHostPin{vendor: a.Vendor(), path: clean, pin: pin})
		}
	}
	home, err := fileutil.UserHomeDir()
	if err == nil && home != "" {
		idePath := filepath.Clean(filepath.Join(home, ".ide", "mcp.json"))
		if _, dup := seen[idePath]; !dup && fileutil.IsRegularFile(idePath) {
			if pin := normalizePinAbs(ReadGlobalMCPPin(idePath)); pin != "" {
				out = append(out, globalHostPin{vendor: "ide", path: idePath, pin: pin})
			}
		}
	}
	return out
}

// shouldProbeGlobalMCP skips reading the operator's real host-global mcp.json when the
// seated root is a Go testing.TempDir (avoids false hijack in unit tests).
func shouldProbeGlobalMCP(seatedRoot string) bool {
	if !testing.Testing() {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(seatedRoot), "/") {
		if goTestTempSegmentRe.MatchString(seg) {
			return false
		}
	}
	return true
}

func detectGlobalMCPPin() string {
	pins := detectAllGlobalMCPPins()
	if len(pins) > 0 {
		return pins[0].pin
	}
	return ""
}

func looksLikeZqkRoot(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if st, err := fileutil.Stat(filepath.Join(p, paths.ProjectDataDir)); err == nil && st.IsDir() {
		return true
	}
	return false
}

func hopStatePath(projectRoot string) string {
	return filepath.Join(paths.StateDirPath(projectRoot), hopStateRel)
}

// RecordHop persists hop evidence under the destination root and stamps the agent feed.
func RecordHop(fromRoot, toRoot, reason, actor string) error {
	toAbs, err := filepath.Abs(strings.TrimSpace(toRoot))
	if err != nil {
		return errfmt.Newf("node hop abs to_root").Wrap(err)
	}
	toAbs = filepath.Clean(toAbs)
	fromAbs := strings.TrimSpace(fromRoot)
	if fromAbs != "" {
		if a, aerr := filepath.Abs(fromAbs); aerr == nil {
			fromAbs = filepath.Clean(a)
		}
	}
	rec := HopRecord{
		FromRoot: fromAbs,
		ToRoot:   toAbs,
		RootID:   hostservice.RootID(toAbs),
		Reason:   strings.TrimSpace(reason),
		Actor:    strings.TrimSpace(actor),
		At:       time.Now().UTC().Format(time.RFC3339),
	}
	if rec.Reason == "" {
		rec.Reason = "explicit_use"
	}
	if rec.Actor == "" {
		rec.Actor = "cli"
	}
	dir := filepath.Dir(hopStatePath(toAbs))
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("node hop state dir").Wrap(err)
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := fileutil.WriteFile(hopStatePath(toAbs), append(b, '\n'), paths.FilePerm644); err != nil {
		return errfmt.Newf("write node hop state").Wrap(err)
	}
	msg := "NODE_HOP from=" + fromAbs + " to=" + toAbs + " root_id=" + rec.RootID + " reason=" + rec.Reason
	if FeedNotifier != nil {
		FeedNotifier(toAbs, rec.Actor, msg)
	}
	return nil
}

// HasRecentHop reports whether an intentional hop to seatedRoot was recorded recently.
func HasRecentHop(seatedRoot string, maxAge time.Duration) bool {
	abs, err := filepath.Abs(seatedRoot)
	if err != nil {
		return false
	}
	b, err := fileutil.ReadFile(hopStatePath(filepath.Clean(abs)))
	if err != nil {
		return false
	}
	var rec HopRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return false
	}
	if filepath.Clean(rec.ToRoot) != filepath.Clean(abs) {
		return false
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	if err != nil {
		return false
	}
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	return time.Since(at) <= maxAge
}

// RefuseCrossRootMutate fails closed when env root disagrees with session project without a hop stamp.
func RefuseCrossRootMutate(sessionProjectRoot string) error {
	env := strings.TrimSpace(zqkenv.ProjectRoot().Get())
	if env == "" {
		return nil
	}
	envAbs, err := filepath.Abs(env)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	sess, err := filepath.Abs(sessionProjectRoot)
	if err != nil {
		return errfmt.Newf("session project root").Wrap(err)
	}
	envAbs = filepath.Clean(envAbs)
	sess = filepath.Clean(sess)
	if envAbs == sess {
		return nil
	}
	if HasRecentHop(sess, 24*time.Hour) || HasRecentHop(envAbs, 24*time.Hour) {
		return nil
	}
	hint := paths.RewriteCanonicalCLIInvocations("run " + paths.CLIUsage("use") + " / record node_hop first")
	return errfmt.Errorf("cross-root mutate refused: ZQK_PROJECT_ROOT=%s session=%s (%s)", envAbs, sess, hint)
}
