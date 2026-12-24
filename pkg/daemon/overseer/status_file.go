package overseer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultStatusFileWriteInterval is how often the overseer refreshes its
	// project-local heartbeat/status file so sandboxed readers can verify liveness.
	DefaultStatusFileWriteInterval = 2 * time.Second

	// DefaultStatusFileMaxAge is the maximum age of an overseer status file
	// before it is considered stale.
	DefaultStatusFileMaxAge = 15 * time.Second

	// statusFileFutureSkewTolerance allows minor clock jitter when checking freshness.
	statusFileFutureSkewTolerance = 5 * time.Second

	// defaultOverseerProbeTimeout bounds IPC status probing.
	defaultOverseerProbeTimeout = 1 * time.Second
)

// ProcessProbeState distinguishes a confirmed live process, a confirmed dead
// process (ESRCH), and a process whose liveness cannot be inspected (EPERM/sandbox).
type ProcessProbeState string

const (
	ProcessStateAlive        ProcessProbeState = "alive"
	ProcessStateDead         ProcessProbeState = "dead"
	ProcessStateUnverifiable ProcessProbeState = "unverifiable"
)

// OverseerProbeState represents the outcome of probing overseer liveness.
type OverseerProbeState string

const (
	OverseerStateRunning      OverseerProbeState = "running"
	OverseerStateStopped      OverseerProbeState = "stopped"
	OverseerStateUnverifiable OverseerProbeState = "unknown"
)

// OverseerStatusSnapshot is the lightweight atomic heartbeat/status file written
// periodically by the overseer inside the project directory (.zqk/state/daemon/overseer-status.json).
// Sandboxed readers that cannot query the host process table or dial the IPC socket
// can read this file to verify overseer liveness and daemon supervision.
type OverseerStatusSnapshot struct {
	OverseerPID  int               `json:"overseer_pid"`
	OverseerPGID int               `json:"overseer_pgid,omitempty"`
	ProjectRoot  string            `json:"project_root"`
	UpdatedAt    time.Time         `json:"updated_at"`
	Binary       BinaryFingerprint `json:"binary"`
	Daemons      []DaemonStatus    `json:"daemons"`
}

// OverseerProbeResult captures the tri-state result of probing the overseer:
// confirmed running (via IPC or fresh heartbeat file), confirmed stopped, or
// unverifiable (inspection denied by OS/sandbox).
type OverseerProbeResult struct {
	State            OverseerProbeState
	Source           string // "ipc", "heartbeat_file", "lockfile", "none"
	OverseerPID      int
	Daemons          []DaemonStatus
	IPCError         string
	InspectionDenied bool
	InspectionReason string
	HeartbeatUpdated time.Time
}

var (
	probeHooksMu     sync.RWMutex
	probeProcessHook = probeProcessOS
	ipcSendHook      = func(ctx context.Context, client *IPCClient, req IPCRequest) (*IPCResponse, error) {
		return client.Send(ctx, req)
	}
)

// ProbeProcess checks whether pid is alive, confirmed dead (ESRCH), or
// unverifiable due to OS/sandbox permissions (EPERM/EACCES).
func ProbeProcess(pid int) (ProcessProbeState, error) {
	probeHooksMu.RLock()
	fn := probeProcessHook
	probeHooksMu.RUnlock()
	return fn(pid)
}

// SetProbeProcessHookForTest overrides ProbeProcess for deterministic testing
// and returns a restore function.
func SetProbeProcessHookForTest(fn func(int) (ProcessProbeState, error)) func() {
	probeHooksMu.Lock()
	prev := probeProcessHook
	if fn != nil {
		probeProcessHook = fn
	} else {
		probeProcessHook = probeProcessOS
	}
	probeHooksMu.Unlock()
	return func() {
		probeHooksMu.Lock()
		probeProcessHook = prev
		probeHooksMu.Unlock()
	}
}

// SetIPCSendHookForTest overrides IPCClient.Send inside ProbeOverseerStatus for
// deterministic testing and returns a restore function.
func SetIPCSendHookForTest(fn func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error)) func() {
	probeHooksMu.Lock()
	prev := ipcSendHook
	if fn != nil {
		ipcSendHook = fn
	} else {
		ipcSendHook = func(ctx context.Context, client *IPCClient, req IPCRequest) (*IPCResponse, error) {
			return client.Send(ctx, req)
		}
	}
	probeHooksMu.Unlock()
	return func() {
		probeHooksMu.Lock()
		ipcSendHook = prev
		probeHooksMu.Unlock()
	}
}

// IsInspectionDeniedError reports whether err indicates that the OS or sandbox
// denied process, socket, or system-table inspection (e.g. EPERM, EACCES,
// macOS Seatbelt restrictions, unreadable process table).
func IsInspectionDeniedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "cannot get process list") ||
		strings.Contains(msg, "sysmond service not found")
}

// StatusFilePath returns the canonical project-local path to the overseer
// atomic status/heartbeat file.
func StatusFilePath(projectRoot string) string {
	return filepath.Join(filepath.Clean(projectRoot), paths.ProjectDataDir, paths.StateDir, "daemon", "overseer-status.json")
}

// IsFresh reports whether the snapshot has a valid PID and an UpdatedAt timestamp
// within maxAge of now.
func (s *OverseerStatusSnapshot) IsFresh(now time.Time, maxAge time.Duration) bool {
	if s == nil || s.OverseerPID <= 0 || s.UpdatedAt.IsZero() {
		return false
	}
	if maxAge <= 0 {
		maxAge = DefaultStatusFileMaxAge
	}
	age := now.Sub(s.UpdatedAt)
	return age >= -statusFileFutureSkewTolerance && age <= maxAge
}

// WriteOverseerStatusFile atomically persists snap to StatusFilePath(projectRoot).
func WriteOverseerStatusFile(projectRoot string, snap OverseerStatusSnapshot) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	statusPath := StatusFilePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(statusPath)); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(statusPath, data, paths.FilePerm644)
}

// RemoveOverseerStatusFile removes the overseer status file if present.
func RemoveOverseerStatusFile(projectRoot string) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	err := fileutil.Remove(StatusFilePath(projectRoot))
	if err != nil && !fileutil.IsNotExist(err) {
		return err
	}
	return nil
}

// ReadOverseerStatusFile reads and decodes the overseer status file for projectRoot.
func ReadOverseerStatusFile(projectRoot string) (*OverseerStatusSnapshot, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, os.ErrNotExist
	}
	data, err := fileutil.ReadFile(StatusFilePath(projectRoot))
	if err != nil {
		return nil, err
	}
	var snap OverseerStatusSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// ProbeOverseerStatus queries overseer state using a sandbox-aware cascade:
//  1. Live overseer IPC socket.
//  2. Fresh project-local overseer heartbeat/status file (unless its PID is confirmed ESRCH).
//  3. Overseer lockfile + process/socket permission checks to distinguish
//     inspection-denied ("unknown") from confirmed stopped ("stopped").
func ProbeOverseerStatus(ctx context.Context, projectRoot, target string) OverseerProbeResult {
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. Live IPC socket probe
	res, ipcErr, ok := probeOverseerViaIPC(ctx, projectRoot, target)
	if ok {
		return res
	}

	ipcDenied := IsInspectionDeniedError(ipcErr)

	// 2. Fresh overseer heartbeat/status file inside the project directory
	if hbRes, hbOK := probeOverseerViaHeartbeat(projectRoot, target, ipcDenied, ipcErr); hbOK {
		return hbRes
	}

	// 3. Check overseer singleton lockfile & OS inspection permissions
	return probeOverseerViaLockfile(projectRoot, ipcDenied, ipcErr)
}

func probeOverseerViaIPC(ctx context.Context, projectRoot, target string) (OverseerProbeResult, error, bool) {
	client := NewIPCClient(SocketPath(projectRoot))
	reqCtx, cancel := context.WithTimeout(ctx, defaultOverseerProbeTimeout)
	probeHooksMu.RLock()
	sendFn := ipcSendHook
	probeHooksMu.RUnlock()
	resp, ipcErr := sendFn(reqCtx, client, IPCRequest{Action: "status", Target: target})
	cancel()

	if ipcErr != nil || resp == nil {
		return OverseerProbeResult{}, ipcErr, false
	}
	if resp.Success {
		return OverseerProbeResult{
			State:   OverseerStateRunning,
			Source:  "ipc",
			Daemons: resp.Daemons,
		}, nil, true
	}
	return OverseerProbeResult{
		State:    OverseerStateRunning,
		Source:   "ipc",
		IPCError: resp.Error,
	}, nil, true
}

func probeOverseerViaHeartbeat(projectRoot, target string, ipcDenied bool, ipcErr error) (OverseerProbeResult, bool) {
	snap, snapErr := ReadOverseerStatusFile(projectRoot)
	if snapErr != nil || snap == nil ||
		singleton.IsForeignLock(snap.ProjectRoot, projectRoot) ||
		!snap.IsFresh(time.Now(), DefaultStatusFileMaxAge) {
		return OverseerProbeResult{}, false
	}
	procState, procErr := ProbeProcess(snap.OverseerPID)
	if procState == ProcessStateDead {
		return OverseerProbeResult{}, false
	}
	daemons := filterSnapshotDaemons(snap.Daemons, target)
	denied := ipcDenied || procState == ProcessStateUnverifiable
	var reason string
	switch {
	case ipcDenied && ipcErr != nil:
		reason = ipcErr.Error()
	case procState == ProcessStateUnverifiable && procErr != nil:
		reason = procErr.Error()
	}
	return OverseerProbeResult{
		State:            OverseerStateRunning,
		Source:           "heartbeat_file",
		OverseerPID:      snap.OverseerPID,
		Daemons:          daemons,
		InspectionDenied: denied,
		InspectionReason: reason,
		HeartbeatUpdated: snap.UpdatedAt,
	}, true
}

func probeOverseerViaLockfile(projectRoot string, ipcDenied bool, ipcErr error) OverseerProbeResult {
	lockPath := singleton.LockFilePath(projectRoot, "overseer")
	meta, metaErr := singleton.ReadLockMetadata(lockPath)
	if metaErr != nil || (meta != nil && singleton.IsForeignLock(meta.ProjectRoot, projectRoot)) {
		meta = nil
	}
	lockHeld, heldPID, lockErr := singleton.IsDaemonRunning(projectRoot, "overseer")

	if meta != nil && meta.PID > 0 {
		procState, procErr := ProbeProcess(meta.PID)
		if procState == ProcessStateUnverifiable {
			reason := fmt.Sprintf("pid %d recorded in the lock file; liveness not checkable here", meta.PID)
			if procErr != nil {
				reason = fmt.Sprintf("%s (%v)", reason, procErr)
			}
			return OverseerProbeResult{
				State:            OverseerStateUnverifiable,
				Source:           "lockfile",
				OverseerPID:      meta.PID,
				InspectionDenied: true,
				InspectionReason: reason,
			}
		}
		if ipcDenied && (lockHeld || procState == ProcessStateAlive) {
			pid := meta.PID
			if heldPID > 0 {
				pid = heldPID
			}
			return OverseerProbeResult{
				State:            OverseerStateUnverifiable,
				Source:           "lockfile",
				OverseerPID:      pid,
				InspectionDenied: true,
				InspectionReason: fmt.Sprintf("overseer socket inaccessible (%v); pid %d recorded in the lock file", ipcErr, pid),
			}
		}
	}

	if ipcDenied {
		return OverseerProbeResult{
			State:            OverseerStateUnverifiable,
			Source:           "none",
			InspectionDenied: true,
			InspectionReason: fmt.Sprintf("overseer socket inaccessible (%v)", ipcErr),
		}
	}
	if IsInspectionDeniedError(metaErr) {
		return OverseerProbeResult{
			State:            OverseerStateUnverifiable,
			Source:           "lockfile",
			InspectionDenied: true,
			InspectionReason: fmt.Sprintf("overseer lock file unreadable (%v)", metaErr),
		}
	}
	if IsInspectionDeniedError(lockErr) {
		return OverseerProbeResult{
			State:            OverseerStateUnverifiable,
			Source:           "lockfile",
			InspectionDenied: true,
			InspectionReason: fmt.Sprintf("overseer lock probe denied (%v)", lockErr),
		}
	}

	return OverseerProbeResult{
		State:  OverseerStateStopped,
		Source: "none",
	}
}

func filterSnapshotDaemons(daemons []DaemonStatus, target string) []DaemonStatus {
	out := make([]DaemonStatus, 0, len(daemons))
	for _, d := range daemons {
		if target != "" && d.Name != target {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}
