package zqksession

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const seatSessionBindingsFile = "seat_session_bindings.json"

// SeatSessionBinding records an explicit binding between a running agent
// terminal/process session and a kernel seat (agent_id + optional persona_ref).
// Stored in .zqk/state/seat_session_bindings.json so hooks can disambiguate
// concurrent sessions that share a host session_id (#3827).
type SeatSessionBinding struct {
	AgentID       string `json:"agent_id"`
	PersonaRef    string `json:"persona_ref,omitempty"`
	HostSessionID string `json:"host_session_id,omitempty"`
	TerminalKey   string `json:"terminal_key,omitempty"`
	ProcessGroup  int    `json:"process_group,omitempty"`
	ParentPID     int    `json:"parent_pid,omitempty"`
	PID           int    `json:"pid,omitempty"`
	BoundAt       string `json:"bound_at"`
}

// SeatResolution describes the resolved seat for the current running session.
type SeatResolution struct {
	AgentID         string `json:"agent_id"`
	PersonaRef      string `json:"persona_ref,omitempty"`
	Source          string `json:"source"`
	TerminalKey     string `json:"terminal_key,omitempty"`
	ProcessGroup    int    `json:"process_group,omitempty"`
	HostSessionID   string `json:"host_session_id,omitempty"`
	Ambiguous       bool   `json:"ambiguous,omitempty"`
	AmbiguityReason string `json:"ambiguity_reason,omitempty"`
}

type seatSessionBindingsStore struct {
	Bindings []SeatSessionBinding `json:"bindings"`
}

// CurrentTerminalKey returns a stable per-terminal disambiguator from the
// process environment when available (ZQK_SEAT_TOKEN, TERM_SESSION_ID,
// ITERM_SESSION_ID, TMUX_PANE, or WT_SESSION).
func CurrentTerminalKey() string {
	for _, envKey := range []string{
		"ZQK_SEAT_TOKEN",
		"TERM_SESSION_ID",
		"ITERM_SESSION_ID",
		"TMUX_PANE",
		"WT_SESSION",
	} {
		if val := strings.TrimSpace(os.Getenv(envKey)); val != "" {
			return envKey + "=" + val
		}
	}
	return ""
}

func currentProcessGroup() int {
	pgrp := syscall.Getpgrp()
	if pgrp <= 1 {
		return 0
	}
	return pgrp
}

func seatSessionBindingsPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, seatSessionBindingsFile)
}

func loadSeatSessionBindings(projectRoot string) []SeatSessionBinding {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	data, err := fileutil.ReadFile(seatSessionBindingsPath(projectRoot))
	if err != nil {
		return nil
	}
	var store seatSessionBindingsStore
	if err := json.Unmarshal(data, &store); err != nil {
		return nil
	}
	return pruneDeadSeatBindings(store.Bindings)
}

func saveSeatSessionBindings(projectRoot string, bindings []SeatSessionBinding) error {
	if err := strutil.ErrorOnBlank(projectRoot, "project root is required"); err != nil {
		return err
	}
	p := seatSessionBindingsPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
		return err
	}
	data, err := json.MarshalIndent(seatSessionBindingsStore{Bindings: bindings}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.WriteDurableStandardFile(p, data)
}

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func pruneDeadSeatBindings(bindings []SeatSessionBinding) []SeatSessionBinding {
	live := make([]SeatSessionBinding, 0, len(bindings))
	for _, b := range bindings {
		if strings.TrimSpace(b.AgentID) == "" {
			continue
		}
		if b.ParentPID > 1 && !processAlive(b.ParentPID) {
			continue
		}
		live = append(live, b)
	}
	return live
}

func sameSessionAnchor(a, b SeatSessionBinding) bool {
	if a.TerminalKey != "" && b.TerminalKey != "" {
		return a.TerminalKey == b.TerminalKey
	}
	if a.ProcessGroup > 1 && b.ProcessGroup > 1 && a.ProcessGroup == b.ProcessGroup {
		return true
	}
	if a.ParentPID > 1 && b.ParentPID > 1 && a.ParentPID == b.ParentPID {
		return true
	}
	if a.TerminalKey == "" && b.TerminalKey == "" && a.HostSessionID != "" && a.HostSessionID == b.HostSessionID {
		return true
	}
	return false
}

// BindSessionSeat binds the current terminal/process session (and optional
// hostSessionID) to agentID and personaRef in .zqk/state/seat_session_bindings.json.
func BindSessionSeat(projectRoot, agentID, personaRef, hostSessionID string) (SeatSessionBinding, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return SeatSessionBinding{}, fmt.Errorf("agent_id is required")
	}
	entry := SeatSessionBinding{
		AgentID:       agentID,
		PersonaRef:    strings.TrimSpace(personaRef),
		HostSessionID: strings.TrimSpace(hostSessionID),
		TerminalKey:   CurrentTerminalKey(),
		ProcessGroup:  currentProcessGroup(),
		ParentPID:     os.Getppid(),
		PID:           os.Getpid(),
		BoundAt:       time.Now().UTC().Format(time.RFC3339),
	}

	existing := loadSeatSessionBindings(projectRoot)
	updated := make([]SeatSessionBinding, 0, len(existing))
	replaced := false
	for _, b := range existing {
		if sameSessionAnchor(b, entry) {
			if !replaced {
				updated = append(updated, entry)
				replaced = true
			}
			continue
		}
		updated = append(updated, b)
	}
	if !replaced {
		updated = append(updated, entry)
	}
	if err := saveSeatSessionBindings(projectRoot, updated); err != nil {
		return SeatSessionBinding{}, err
	}
	return entry, nil
}

// ResolveSessionSeat resolves the active seat for the current session without
// relying solely on host_session_id, and flags ambiguity when two live sessions
// collide on a seat or host session_id (#3827).
func ResolveSessionSeat(projectRoot, flagAgentID, hostSessionID string) SeatResolution {
	termKey := CurrentTerminalKey()
	pgrp := currentProcessGroup()
	ppid := os.Getppid()
	hostSessionID = strings.TrimSpace(hostSessionID)

	res := SeatResolution{
		TerminalKey:   termKey,
		ProcessGroup:  pgrp,
		HostSessionID: hostSessionID,
	}

	if id := strings.TrimSpace(flagAgentID); id != "" {
		res.AgentID = id
		res.PersonaRef = strings.TrimSpace(os.Getenv("ZQK_PERSONA_REF"))
		res.Source = "flag"
		return res
	}
	if id := strings.TrimSpace(os.Getenv("ZQK_AGENT_ID")); id != "" {
		res.AgentID = id
		res.PersonaRef = strings.TrimSpace(os.Getenv("ZQK_PERSONA_REF"))
		res.Source = "env:ZQK_AGENT_ID"
		return res
	}
	if id := strings.TrimSpace(os.Getenv("ZQK_SEAT_ID")); id != "" {
		res.AgentID = id
		res.PersonaRef = strings.TrimSpace(os.Getenv("ZQK_PERSONA_REF"))
		res.Source = "env:ZQK_SEAT_ID"
		return res
	}

	bindings := loadSeatSessionBindings(projectRoot)
	if len(bindings) == 0 {
		return res
	}
	return resolveSeatFromBindings(res, bindings, termKey, pgrp, ppid, hostSessionID)
}

func resolveSeatFromBindings(res SeatResolution, bindings []SeatSessionBinding, termKey string, pgrp, ppid int, hostSessionID string) SeatResolution {

	// 1. Terminal key match (strongest per-session disambiguator).
	if termKey != "" {
		for i := len(bindings) - 1; i >= 0; i-- {
			if bindings[i].TerminalKey == termKey {
				res.AgentID = bindings[i].AgentID
				res.PersonaRef = bindings[i].PersonaRef
				res.Source = "binding:terminal"
				applySeatAmbiguityCheck(&res, bindings, bindings[i])
				return res
			}
		}
	}

	// 2. Process group match.
	if pgrp > 1 {
		for i := len(bindings) - 1; i >= 0; i-- {
			if bindings[i].ProcessGroup == pgrp {
				res.AgentID = bindings[i].AgentID
				res.PersonaRef = bindings[i].PersonaRef
				res.Source = "binding:process_group"
				applySeatAmbiguityCheck(&res, bindings, bindings[i])
				return res
			}
		}
	}

	// 3. Parent PID match.
	if ppid > 1 {
		for i := len(bindings) - 1; i >= 0; i-- {
			if bindings[i].ParentPID == ppid {
				res.AgentID = bindings[i].AgentID
				res.PersonaRef = bindings[i].PersonaRef
				res.Source = "binding:ppid"
				applySeatAmbiguityCheck(&res, bindings, bindings[i])
				return res
			}
		}
	}

	// 4. Host session_id fallback — refuse/flag ambiguity if multiple distinct seats share it.
	if hostSessionID != "" {
		var matches []SeatSessionBinding
		for _, b := range bindings {
			if b.HostSessionID == hostSessionID {
				matches = append(matches, b)
			}
		}
		if len(matches) == 1 {
			res.AgentID = matches[0].AgentID
			res.PersonaRef = matches[0].PersonaRef
			res.Source = "binding:host_session_id"
			applySeatAmbiguityCheck(&res, bindings, matches[0])
			return res
		}
		if len(matches) > 1 {
			seats := make([]string, 0, len(matches))
			for _, m := range matches {
				seats = append(seats, m.AgentID)
			}
			slices.Sort(seats)
			seats = slices.Compact(seats)
			res.Ambiguous = true
			res.Source = "binding:ambiguous"
			res.AmbiguityReason = fmt.Sprintf(
				"host session_id %q is shared by multiple seat bindings (%s); bind each terminal with '%s' or set ZQK_AGENT_ID",
				hostSessionID, strings.Join(seats, ", "),
				paths.CLIUsage("agent", "seat", "bind", "--agent-id", "<seat>"),
			)
			return res
		}
	}

	return res
}

func applySeatAmbiguityCheck(res *SeatResolution, all []SeatSessionBinding, matched SeatSessionBinding) {
	if res == nil {
		return
	}
	count := 0
	for _, b := range all {
		if strings.EqualFold(b.AgentID, matched.AgentID) {
			count++
		}
	}
	if count > 1 {
		res.Ambiguous = true
		res.AmbiguityReason = fmt.Sprintf(
			"multiple live sessions (%d) are bound to seat %q; ensure each session binds a distinct --agent-id",
			count, matched.AgentID,
		)
	}
}

// DetectSeatBindingAmbiguities inspects live seat_session_bindings.json and
// returns human-readable diagnostics for any duplicate seat or shared host session_id.
func DetectSeatBindingAmbiguities(projectRoot string) []string {
	bindings := loadSeatSessionBindings(projectRoot)
	if len(bindings) < 2 {
		return nil
	}
	var findings []string
	bySeat := make(map[string]int)
	byHostSess := make(map[string][]string)
	for _, b := range bindings {
		bySeat[strings.ToLower(b.AgentID)]++
		if b.HostSessionID != "" {
			byHostSess[b.HostSessionID] = append(byHostSess[b.HostSessionID], b.AgentID)
		}
	}
	for seat, n := range bySeat {
		if n > 1 {
			findings = append(findings, fmt.Sprintf("seat %q has %d live session bindings", seat, n))
		}
	}
	for sessID, seats := range byHostSess {
		if len(seats) > 1 {
			slices.Sort(seats)
			findings = append(findings, fmt.Sprintf("host session_id %q is shared by %d bindings (%s)", sessID, len(seats), strings.Join(seats, ", ")))
		}
	}
	slices.Sort(findings)
	return findings
}
