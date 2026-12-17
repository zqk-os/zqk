// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// WakeLeaseSchemaVersion is the current schema version for project-scoped wake lease files.
	WakeLeaseSchemaVersion = "1"
	// DefaultWakeLeaseTTL is the maximum lifetime before an uncompleted headless wake is considered stale.
	DefaultWakeLeaseTTL = 10 * time.Minute
	wakeLeaseFileExt    = ".json"
)

// WakeLease records a project-scoped headless wake subprocess under
// .zqk/agent-runtime/wake_leases/<pid>.json for single-flight deduplication
// and authority-safe stale PID reaping.
type WakeLease struct {
	SchemaVersion  string `json:"schema_version"`
	PID            int    `json:"pid"`
	ProjectRoot    string `json:"project_root"`
	ConversationID string `json:"conversation_id,omitempty"`
	AgentID        string `json:"agent_id,omitempty"`
	Adapter        string `json:"adapter,omitempty"`
	Command        string `json:"command,omitempty"`
	StartTime      string `json:"start_time"`
	StartedAt      string `json:"started_at"`
	ExpiresAt      string `json:"expires_at"`
}

// CanonicalProjectRoot normalizes a project root path for exact project-authority equality checks,
// resolving symlinks when the path exists on disk.
func CanonicalProjectRoot(root string) string {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err == nil {
		trimmed = abs
	}
	cleaned := filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return cleaned
}

// SameCanonicalProjectRoot reports whether a and b resolve to the exact same canonical project root.
// Returns false when either path is empty.
func SameCanonicalProjectRoot(a, b string) bool {
	ca := CanonicalProjectRoot(a)
	cb := CanonicalProjectRoot(b)
	if ca == "" || cb == "" {
		return false
	}
	return ca == cb
}

// WriteWakeLease atomically persists a project-scoped wake lease under
// <projectRoot>/.zqk/agent-runtime/wake_leases/<pid>.json with 0600 permissions.
func WriteWakeLease(projectRoot string, lease WakeLease) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("wake lease requires non-empty project_root")
	}
	if lease.PID <= 0 {
		return "", errfmt.Errorf("wake lease requires positive pid, got %d", lease.PID)
	}
	now := time.Now().UTC()
	if strings.TrimSpace(lease.SchemaVersion) == "" {
		lease.SchemaVersion = WakeLeaseSchemaVersion
	}
	if strings.TrimSpace(lease.ProjectRoot) == "" {
		lease.ProjectRoot = CanonicalProjectRoot(projectRoot)
	} else {
		lease.ProjectRoot = CanonicalProjectRoot(lease.ProjectRoot)
	}
	lease.ConversationID = strings.TrimSpace(lease.ConversationID)
	lease.AgentID = strings.TrimSpace(lease.AgentID)
	lease.Adapter = strings.TrimSpace(lease.Adapter)
	lease.Command = strings.TrimSpace(lease.Command)
	lease.StartTime = NormalizeStartTimeToken(lease.StartTime)
	if strings.TrimSpace(lease.StartedAt) == "" {
		lease.StartedAt = now.Format(time.RFC3339Nano)
	}
	if strings.TrimSpace(lease.ExpiresAt) == "" {
		lease.ExpiresAt = now.Add(DefaultWakeLeaseTTL).Format(time.RFC3339Nano)
	}

	leasePath := paths.WakeLeasePath(projectRoot, lease.PID)
	if err := fileutil.EnsureDir(filepath.Dir(leasePath)); err != nil {
		return "", errfmt.Newf("ensure wake_leases dir").Wrap(err)
	}
	raw, err := json.MarshalIndent(lease, "", "  ")
	if err != nil {
		return "", errfmt.Newf("marshal wake lease").Wrap(err)
	}
	raw = append(raw, '\n')
	if err := fileutil.WriteSecureFile(leasePath, raw); err != nil {
		return "", errfmt.Newf("write wake lease %s", leasePath).Wrap(err)
	}
	return leasePath, nil
}

// ReadWakeLease loads and parses a single wake lease JSON file.
func ReadWakeLease(path string) (WakeLease, error) {
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		return WakeLease{}, err
	}
	var lease WakeLease
	if err := json.Unmarshal(raw, &lease); err != nil {
		return WakeLease{}, errfmt.Newf("parse wake lease %s", path).Wrap(err)
	}
	return lease, nil
}

// RemoveWakeLease deletes .zqk/agent-runtime/wake_leases/<pid>.json if present.
func RemoveWakeLease(projectRoot string, pid int) error {
	if strings.TrimSpace(projectRoot) == "" || pid <= 0 {
		return nil
	}
	err := fileutil.Remove(paths.WakeLeasePath(projectRoot, pid))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ListWakeLeases returns all parseable wake lease files under <projectRoot>/.zqk/agent-runtime/wake_leases/.
func ListWakeLeases(projectRoot string) ([]WakeLease, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	dir := paths.WakeLeasesDir(projectRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("read wake_leases dir").Wrap(err)
	}
	leases := make([]WakeLease, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), wakeLeaseFileExt) {
			continue
		}
		lease, readErr := ReadWakeLease(filepath.Join(dir, entry.Name()))
		if readErr != nil || lease.PID <= 0 {
			continue
		}
		leases = append(leases, lease)
	}
	return leases, nil
}

// IsLeaseExpired reports whether lease has passed its ExpiresAt timestamp at time now.
// Malformed or missing ExpiresAt timestamps are treated as expired so corrupt leases do not wedge wakes.
func IsLeaseExpired(lease WakeLease, now time.Time) bool {
	expStr := strings.TrimSpace(lease.ExpiresAt)
	if expStr == "" {
		return true
	}
	exp, err := time.Parse(time.RFC3339Nano, expStr)
	if err != nil {
		exp, err = time.Parse(time.RFC3339, expStr)
		if err != nil {
			return true
		}
	}
	return !now.Before(exp)
}

// ActiveConversationLease returns an active, non-expired wake lease owned by projectRoot
// for conversationID whose recorded PID is still alive and matches its recorded start time.
//
// Dead or PID-recycled lease files matching conversationID are pruned automatically so they
// never permanently block subsequent wakes.
func ActiveConversationLease(
	projectRoot, conversationID string,
	now time.Time,
	isAlive func(int) bool,
	startTimeFn func(int) string,
) (*WakeLease, bool) {
	conv := strings.TrimSpace(conversationID)
	if strings.TrimSpace(projectRoot) == "" || conv == "" {
		return nil, false
	}
	leases, err := ListWakeLeases(projectRoot)
	if err != nil || len(leases) == 0 {
		return nil, false
	}
	for _, lease := range leases {
		if strings.TrimSpace(lease.ConversationID) != conv {
			continue
		}
		if !SameCanonicalProjectRoot(lease.ProjectRoot, projectRoot) {
			continue
		}
		alive := isAlive != nil && isAlive(lease.PID)
		if !alive {
			if rmErr := RemoveWakeLease(projectRoot, lease.PID); rmErr != nil {
				continue
			}
			continue
		}
		if lease.StartTime != "" && startTimeFn != nil {
			liveStart := startTimeFn(lease.PID)
			if !SameProcessStartTime(lease.StartTime, liveStart) {
				if rmErr := RemoveWakeLease(projectRoot, lease.PID); rmErr != nil {
					continue
				}
				continue
			}
		}
		if IsLeaseExpired(lease, now) {
			continue
		}
		found := lease
		return &found, true
	}
	return nil, false
}
