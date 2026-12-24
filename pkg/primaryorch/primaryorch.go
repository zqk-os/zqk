// Package primaryorch resolves the host/project primary orchestrator and wakes
// them through pluggable vendor adapters (script, agent chat channel, inbox).
//
// Binding lives at .zqk/agent-runtime/primary_orchestrator.json — not in vendor brain dirs.
// See core-backlog.
package primaryorch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/adapters/antigravity"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SchemaVersion is the binding file schema_version.
const SchemaVersion = "1"

// ConfigFileName is the lite binding under .zqk/agent-runtime/.
const ConfigFileName = "primary_orchestrator.json"

// DefaultAgentIDFallback is the vendor-neutral agent_id when no binding file and
// no ZQK_AGENT_ID (or brand-prefixed) env is set. Project-specific seating
// belongs in primary_orchestrator.json (e.g. peer-tpm-01, peer-agent-01).
const DefaultAgentIDFallback = "primary"

// Known adapter names (vendor-specific implementations behind a stable contract).
const (
	AdapterScript      = "script"      // run argv with message as final arg (e.g. wake-agy.sh)
	AdapterAgentChat   = "agent_chat"  // append to agent chat channel JSONL
	AdapterInbox       = "inbox"       // write under .zqk/inbox/<agent_id>/
	AdapterNoop        = "noop"        // record success without I/O (tests / dry-run)
	AdapterAntigravity = "antigravity" // native agentapi wake with CSRF token & LS address
	AdapterClaudeCode  = "claude_code" // Claude Code wake via native agent feed or headless CLI
)

const (
	wakeFilePrefix          = "wake-"
	wakeFileExt             = ".txt"
	wakeFileTimestampLayout = "20060102T150405Z"
	wakeEventSender         = "primaryorch"
)

// Binding is the machine-readable primary orchestrator for this host+project.
type Binding struct {
	SchemaVersion string `json:"schema_version"`
	// AgentID is a stable identity (e.g. peer-tpm-01, peer-agent-01, human).
	AgentID string `json:"agent_id"`
	// Adapter selects the wake transport (script | agent_chat | inbox | noop | antigravity | claude_code).
	Adapter string `json:"adapter"`
	// Script is relative to project root or absolute; used when Adapter=script.
	Script string `json:"script,omitempty"`
	// InboxSubdir overrides the inbox leaf when Adapter=inbox (default: agent_id).
	InboxSubdir string `json:"inbox_subdir,omitempty"`
	// Antigravity connection parameters when Adapter=antigravity
	LSAddress      string `json:"ls_address,omitempty"`
	CSRFToken      string `json:"csrf_token,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	PID            int    `json:"pid,omitempty"`
	// Optional session/dispatch parameters consumed by CLI- or session-backed adapters such as claude_code.
	SessionID      string   `json:"session_id,omitempty"`
	DispatchMode   string   `json:"dispatch_mode,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	AllowedTools   []string `json:"allowed_tools,omitempty"`
	// Binary is an optional executable override for CLI-backed adapters (e.g., claude, cursor, custom wrapper).
	Binary string `json:"binary,omitempty"`
	Note   string `json:"note,omitempty"`
}

// WakeRequest is a TPM/attentiveness wake payload.
type WakeRequest struct {
	TaskID  string
	Persona string
	Message string
	// PlanID is the active priority_plan id (PRI-*) when known.
	PlanID string
	// TopBLIs are up to three open P0/P1 backlog briefs appended to the wake text.
	TopBLIs []BacklogBrief
}

// WakeResult records where the wake landed (for logs / audit).
type WakeResult struct {
	AgentID           string
	Adapter           string
	DeliveredTo       string
	PermissionPosture string `json:"permission_posture,omitempty"`
	Skipped           bool   `json:"skipped,omitempty"`
	SkipReason        string `json:"skip_reason,omitempty"`
}

// Adapter wakes the seated orchestrator through one transport.
type Adapter interface {
	Name() string
	Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error)
}

// ConfigPath returns .zqk/agent-runtime/primary_orchestrator.json.
func ConfigPath(projectRoot string) string {
	return paths.AgentRuntimeFile(projectRoot, ConfigFileName)
}

// DefaultBinding is used when no config file exists.
// AgentID comes from ZQK_AGENT_ID (brand-prefixed) when set; otherwise
// DefaultAgentIDFallback. Adapter defaults to agent_chat (transport, not vendor).
// wake-agy / IDE / etc. are selected only via binding.script or project config.
func DefaultBinding() Binding {
	agentID := strings.TrimSpace(zqkenv.AgentID().Get())
	if agentID == "" {
		agentID = DefaultAgentIDFallback
	}
	return Binding{
		SchemaVersion: SchemaVersion,
		AgentID:       agentID,
		Adapter:       AdapterAgentChat,
		Note:          "default: primary via agent chat; set agent_id in primary_orchestrator.json or " + zqkenv.AgentID().Name(),
	}
}

// LoadBinding reads the project binding or returns DefaultBinding when missing.
func LoadBinding(projectRoot string) (Binding, error) {
	p := ConfigPath(projectRoot)
	b, err := fileutil.ReadFile(p)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return DefaultBinding(), nil
		}
		return Binding{}, errfmt.Newf("primaryorch: read binding").Wrap(err)
	}
	var cfg Binding
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Binding{}, errfmt.Newf("primaryorch: parse binding").Wrap(err)
	}
	if cfg.SchemaVersion == "" {
		cfg.SchemaVersion = SchemaVersion
	}
	if cfg.AgentID == "" {
		cfg.AgentID = DefaultBinding().AgentID
	}
	if cfg.Adapter == "" {
		cfg.Adapter = DefaultBinding().Adapter
	}
	return cfg, nil
}

// WriteBinding writes the binding lite file (0600).
func WriteBinding(projectRoot string, cfg Binding) error {
	if cfg.SchemaVersion == "" {
		cfg.SchemaVersion = SchemaVersion
	}
	p := ConfigPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return fileutil.WriteSecureFile(p, raw)
}

// ResolveAdapter returns the Adapter implementation for the binding.
func ResolveAdapter(b Binding) (Adapter, error) {
	switch strings.ToLower(strings.TrimSpace(b.Adapter)) {
	case AdapterScript:
		return ScriptAdapter{}, nil
	case AdapterAgentChat:
		return AgentChatAdapter{}, nil
	case AdapterInbox:
		return InboxAdapter{}, nil
	case AdapterNoop:
		return NoopAdapter{}, nil
	case AdapterAntigravity:
		return AntigravityAdapter{}, nil
	case AdapterClaudeCode:
		return ClaudeCodeAdapter{}, nil
	default:
		return nil, errfmt.Errorf("primaryorch: unknown adapter %q (want script|agent_chat|inbox|noop|antigravity|claude_code)", b.Adapter)
	}
}

// WakePrimary loads the project binding and wakes the primary orchestrator.
func WakePrimary(ctx context.Context, projectRoot string, req WakeRequest) (WakeResult, error) {
	b, err := LoadBinding(projectRoot)
	if err != nil {
		return WakeResult{}, err
	}
	ad, err := ResolveAdapter(b)
	if err != nil {
		return WakeResult{}, err
	}
	req.Message = ComposeWakeMessage(req)
	return ad.Wake(ctx, projectRoot, b, req)
}

func defaultWakeMessage(req WakeRequest) string {
	parts := []string{"Primary orchestrator wake"}
	if req.TaskID != "" {
		parts = append(parts, "task="+req.TaskID)
	}
	if req.Persona != "" {
		parts = append(parts, "persona="+req.Persona)
	}
	return strings.Join(parts, " ")
}

// ScriptAdapter runs Binding.Script with the wake message as the last argument.
type ScriptAdapter struct{}

func (ScriptAdapter) Name() string { return AdapterScript }

const (
	scriptETXTBSYMaxAttempts = 5
	scriptETXTBSYInitialWait = 10 * time.Millisecond
)

// isTextFileBusyError detects the transient Linux ETXTBSY race (golang/go#22315)
// when a newly written script is executed concurrently with another fork.
func isTextFileBusyError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "text file busy")
}

// runWithTextFileBusyRetry executes fn, retrying with bounded exponential backoff
// only on transient ETXTBSY ("text file busy") errors while honoring ctx cancellation.
func runWithTextFileBusyRetry(ctx context.Context, fn func() error) error {
	wait := scriptETXTBSYInitialWait
	var err error
	for attempt := 1; attempt <= scriptETXTBSYMaxAttempts; attempt++ {
		err = fn()
		if err == nil || !isTextFileBusyError(err) || attempt == scriptETXTBSYMaxAttempts {
			return err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		wait *= 2
	}
	return err
}

func (ScriptAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	script := strings.TrimSpace(b.Script)
	if script == "" {
		return WakeResult{}, errfmt.Errorf("primaryorch: script adapter requires binding.script")
	}
	if !filepath.IsAbs(script) {
		cleanRoot := strings.TrimSpace(projectRoot)
		if cleanRoot == "" {
			return WakeResult{}, errfmt.Errorf("primaryorch: script adapter requires project root for relative script %q", script)
		}
		cleanRoot = filepath.Clean(cleanRoot)
		joined := filepath.Join(cleanRoot, script)
		rel, err := filepath.Rel(cleanRoot, joined)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return WakeResult{}, errfmt.Errorf("primaryorch: script path %q escapes project root", script)
		}
		script = joined
	}
	err := runWithTextFileBusyRetry(ctx, func() error {
		cmd := execwrap.CommandContext(ctx, script, req.Message)
		cmd.Dir = projectRoot
		return cmd.Run()
	})
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: script %s", script).Wrap(err)
	}
	return WakeResult{AgentID: b.AgentID, Adapter: AdapterScript, DeliveredTo: "script:" + script}, nil
}

// AgentChatAdapter appends a wake event to the agent chat channel JSONL.
type AgentChatAdapter struct{}

func (AgentChatAdapter) Name() string { return AdapterAgentChat }

func (AgentChatAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	_ = ctx
	if strings.TrimSpace(projectRoot) == "" {
		return WakeResult{}, errfmt.Errorf("primaryorch: agent_chat adapter requires project root")
	}
	if err := datacell.EnsureAgentChatChannelEventsDir(projectRoot); err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: agent_chat mkdir").Wrap(err)
	}
	eventPath := datacell.AgentChatChannelEventsJSONLPath(projectRoot)
	f, err := fileutil.OpenFile(eventPath, fileutil.O_APPEND|fileutil.O_CREATE|fileutil.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: agent_chat open").Wrap(err)
	}
	defer f.Close()

	event := map[string]any{
		"timestamp":             time.Now().UTC().Format(time.RFC3339),
		"sender":                wakeEventSender,
		objects.FieldKeyAgentID: b.AgentID,
		"task_id":               req.TaskID,
		"persona":               req.Persona,
		"message":               req.Message,
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return WakeResult{}, err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: agent_chat write").Wrap(err)
	}
	return WakeResult{AgentID: b.AgentID, Adapter: AdapterAgentChat, DeliveredTo: "agent_chat:" + eventPath}, nil
}

// InboxAdapter writes a wake note under .zqk/inbox/<agent_id>/.
type InboxAdapter struct{}

func (InboxAdapter) Name() string { return AdapterInbox }

func (InboxAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	_ = ctx
	if strings.TrimSpace(projectRoot) == "" {
		return WakeResult{}, errfmt.Errorf("primaryorch: inbox adapter requires project root")
	}
	leaf := strings.TrimSpace(b.InboxSubdir)
	if leaf == "" {
		leaf = b.AgentID
	}
	leaf = sanitizePathSegment(leaf)
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.InboxSubdir, leaf)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return WakeResult{}, err
	}
	name := wakeFilePrefix + time.Now().UTC().Format(wakeFileTimestampLayout) + wakeFileExt
	if req.TaskID != "" {
		name = wakeFilePrefix + sanitizePathSegment(req.TaskID) + wakeFileExt
	}
	path := filepath.Join(dir, name)
	body := req.Message + "\n"
	if err := fileutil.WriteFileAtomic(path, []byte(body), paths.FilePerm600); err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: inbox write").Wrap(err)
	}
	return WakeResult{AgentID: b.AgentID, Adapter: AdapterInbox, DeliveredTo: "inbox:" + path}, nil
}

// NoopAdapter succeeds without side effects.
type NoopAdapter struct{}

func (NoopAdapter) Name() string { return AdapterNoop }

func (NoopAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	_ = ctx
	_ = projectRoot
	_ = req
	return WakeResult{AgentID: b.AgentID, Adapter: AdapterNoop, DeliveredTo: "noop"}, nil
}

// sanitizePathSegment makes agent ids / task ids safe as a single path element.
func sanitizePathSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unnamed"
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "unnamed"
	}
	return out
}

// AntigravityAdapter dispatches wakes natively via agentapi send-message with
// ANTIGRAVITY_CSRF_TOKEN and ANTIGRAVITY_LS_ADDRESS injected into the process environment.
type AntigravityAdapter struct {
	AgentAPIBin string
}

func (AntigravityAdapter) Name() string { return AdapterAntigravity }

type antigravityConnParams struct {
	lsAddr string
	csrf   string
	convID string
	pid    int
}

func (p *antigravityConnParams) incomplete() bool {
	return p.lsAddr == "" || p.csrf == "" || p.convID == "" || p.pid <= 0
}

func applyPeerSeatEntry(p *antigravityConnParams, seat peerSeatEntry) {
	if p.lsAddr == "" {
		p.lsAddr = strings.TrimSpace(seat.LSAddress)
	}
	if p.csrf == "" {
		p.csrf = strings.TrimSpace(seat.CSRFToken)
	}
	if p.convID == "" {
		p.convID = strings.TrimSpace(seat.Conversation)
	}
	if p.pid <= 0 && seat.PID > 0 {
		p.pid = seat.PID
	}
}

func resolveAntigravityConnParams(projectRoot string, b Binding) (antigravityConnParams, error) {
	params := antigravityConnParams{
		lsAddr: strings.TrimSpace(zqkenv.Get("ANTIGRAVITY_LS_ADDRESS").OrDefault(b.LSAddress)),
		csrf:   strings.TrimSpace(zqkenv.Get("ANTIGRAVITY_CSRF_TOKEN").OrDefault(b.CSRFToken)),
		convID: strings.TrimSpace(zqkenv.Get("ANTIGRAVITY_CONVERSATION_ID").OrDefault(b.ConversationID)),
		pid:    b.PID,
	}
	if pidStr := strings.TrimSpace(zqkenv.Get("ANTIGRAVITY_PID").OrDefault("")); pidStr != "" {
		if parsed, err := strconv.Atoi(pidStr); err == nil && parsed > 0 {
			params.pid = parsed
		}
	}

	if params.incomplete() {
		fillAntigravityParamsFromPeerSeats(projectRoot, b.AgentID, &params)
	}
	if params.convID == "" {
		params.convID = strings.TrimSpace(zqkenv.Get("AGY_CONVERSATION_ID").OrDefault(""))
	}

	if params.lsAddr == "" {
		return antigravityConnParams{}, errfmt.Errorf("primaryorch: antigravity adapter: missing LS address (set ANTIGRAVITY_LS_ADDRESS or ls_address in binding)")
	}
	if params.csrf == "" {
		return antigravityConnParams{}, errfmt.Errorf("primaryorch: antigravity adapter: missing CSRF token (set ANTIGRAVITY_CSRF_TOKEN or csrf_token in binding)")
	}
	if params.convID == "" {
		return antigravityConnParams{}, errfmt.Errorf("primaryorch: antigravity adapter: missing conversation ID (set ANTIGRAVITY_CONVERSATION_ID or conversation_id in binding)")
	}
	return params, nil
}

func fillAntigravityParamsFromPeerSeats(projectRoot, agentID string, params *antigravityConnParams) {
	peerSeats := loadPeerSeatsConfig(projectRoot)
	if seat, ok := peerSeats[agentID]; ok {
		applyPeerSeatEntry(params, seat)
	}
	if !params.incomplete() {
		return
	}
	seatKeys := make([]string, 0, len(peerSeats))
	for k := range peerSeats {
		seatKeys = append(seatKeys, k)
	}
	sort.Strings(seatKeys)
	for _, k := range seatKeys {
		applyPeerSeatEntry(params, peerSeats[k])
	}
}

func resolveAntigravityBinary(customBin string) (string, error) {
	if customBin == "" {
		return resolveAgentAPIBin()
	}
	if p := findExecutable(customBin); p == "" {
		return "", errfmt.Errorf("primaryorch: antigravity adapter: agentapi executable not found: %s", customBin)
	}
	return customBin, nil
}

func buildAntigravityWakeCmd(ctx context.Context, projectRoot, agentapiBin string, params antigravityConnParams, msg string) *exec.Cmd {
	args := antigravityWakeArgs(agentapiBin, params.convID, msg)
	cmd := execwrap.CommandContext(ctx, agentapiBin, args...)
	if projectRoot != "" {
		cmd.Dir = projectRoot
	}
	cmd.Env = append(os.Environ(),
		"ANTIGRAVITY_LS_ADDRESS="+params.lsAddr,
		"ANTIGRAVITY_CSRF_TOKEN="+params.csrf,
		"ANTIGRAVITY_CONVERSATION_ID="+params.convID,
	)
	if params.pid > 0 {
		cmd.Env = append(cmd.Env, fmt.Sprintf("ANTIGRAVITY_PID=%d", params.pid))
	}
	return cmd
}

func (a AntigravityAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params, err := resolveAntigravityConnParams(projectRoot, b)
	if err != nil {
		return WakeResult{}, err
	}
	agentapiBin, err := resolveAntigravityBinary(a.AgentAPIBin)
	if err != nil {
		return WakeResult{}, err
	}

	msg := req.Message
	if strings.TrimSpace(msg) == "" {
		msg = defaultWakeMessage(req)
	}

	cmd := buildAntigravityWakeCmd(ctx, projectRoot, agentapiBin, params, msg)
	out, skipped, activePID, err := runLeasedWakeCommand(ctx, projectRoot, params.convID, b.AgentID, AdapterAntigravity, cmd)
	if skipped {
		return WakeResult{
			AgentID:     b.AgentID,
			Adapter:     AdapterAntigravity,
			DeliveredTo: fmt.Sprintf("antigravity:%s:deduped(pid=%d)", params.convID, activePID),
			Skipped:     true,
			SkipReason:  wakeSkipReasonActiveLease,
		}, nil
	}
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: antigravity agentapi send-message failed: %s", strings.TrimSpace(string(out))).Wrap(err)
	}
	if strings.Contains(string(out), `"error"`) {
		return WakeResult{}, errfmt.Errorf("primaryorch: antigravity agentapi response error: %s", strings.TrimSpace(string(out)))
	}

	return WakeResult{
		AgentID:     b.AgentID,
		Adapter:     AdapterAntigravity,
		DeliveredTo: "antigravity:" + params.convID,
	}, nil
}

type peerSeatEntry struct {
	PID          int    `json:"pid"`
	Conversation string `json:"conversation"`
	LSAddress    string `json:"ls_address"`
	CSRFToken    string `json:"csrf_token"`
}

type peerSeatsDoc struct {
	Seats map[string]peerSeatEntry `json:"seats"`
}

func loadPeerSeatsConfig(projectRoot string) map[string]peerSeatEntry {
	if projectRoot == "" {
		return nil
	}
	p := paths.PeerSeatsPath(projectRoot)
	raw, err := fileutil.ReadFile(p)
	if err != nil {
		return nil
	}
	var doc peerSeatsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return doc.Seats
}

func antigravityWakeArgs(binPath, convID, msg string) []string {
	base := strings.ToLower(filepath.Base(binPath))
	if base == "agy" || base == "agy.exe" {
		if strings.TrimSpace(convID) != "" {
			return []string{"--conversation", convID, "--print", msg}
		}
		return []string{"--print", msg}
	}
	return []string{"send-message", convID, msg}
}

func resolveAgentAPIBin() (string, error) {
	if bin := strings.TrimSpace(zqkenv.Get("AGENTAPI").OrDefault("")); bin != "" {
		if p := findExecutable(bin); p != "" {
			return p, nil
		}
	}
	if bin := strings.TrimSpace(zqkenv.Get("ANTIGRAVITY_AGENTAPI_EXE").OrDefault("")); bin != "" {
		if p := findExecutable(bin); p != "" {
			return p, nil
		}
	}
	if p := antigravity.LookPathAgentAPI(); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath("agy"); err == nil {
		return p, nil
	}
	return "", errfmt.Errorf("primaryorch: antigravity adapter: agentapi executable not found")
}

func findExecutable(pathOrName string) string {
	s := strings.TrimSpace(pathOrName)
	if s == "" {
		return ""
	}
	if fileutil.IsRegularFile(s) {
		return s
	}
	if p, err := exec.LookPath(s); err == nil {
		return p
	}
	return ""
}
