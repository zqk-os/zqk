// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package primaryorch

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

const wakeSkipReasonActiveLease = "active_wake_lease"

var (
	wakeLeaseMu         sync.Mutex
	wakeLeaseAliveCheck = syscallutil.IsProcessAlive
	wakeLeaseStartTime  = process.ProcessStartTime
	wakeLeaseNow        = func() time.Time { return time.Now().UTC() }
	wakeLeaseTTL        = process.DefaultWakeLeaseTTL
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuffer) Bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]byte, l.buf.Len())
	copy(out, l.buf.Bytes())
	return out
}

// runLeasedWakeCommand enforces single-flight deduplication per (projectRoot, conversationID)
// and records a project-scoped wake lease at .zqk/agent-runtime/wake_leases/<pid>.json for the
// lifetime of cmd.
func runLeasedWakeCommand(
	ctx context.Context,
	projectRoot, conversationID, agentID, adapterName string,
	cmd *exec.Cmd,
) ([]byte, bool, int, error) {
	_ = ctx
	cleanRoot := strings.TrimSpace(projectRoot)
	convID := strings.TrimSpace(conversationID)

	var buf lockedBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	// Serialize the active-lease check + child spawn + lease write so concurrent goroutines
	// targeting the same (projectRoot, conversationID) never race past the single-flight guard.
	wakeLeaseMu.Lock()
	if cleanRoot != "" && convID != "" {
		if active, ok := process.ActiveConversationLease(cleanRoot, convID, wakeLeaseNow(), wakeLeaseAliveCheck, wakeLeaseStartTime); ok && active != nil {
			wakeLeaseMu.Unlock()
			return nil, true, active.PID, nil
		}
	}

	if err := cmd.Start(); err != nil {
		wakeLeaseMu.Unlock()
		return nil, false, 0, err
	}
	childPID := cmd.Process.Pid
	leaseWritten := false
	if cleanRoot != "" && childPID > 0 {
		now := wakeLeaseNow()
		_, writeErr := process.WriteWakeLease(cleanRoot, process.WakeLease{
			PID:            childPID,
			ProjectRoot:    cleanRoot,
			ConversationID: convID,
			AgentID:        agentID,
			Adapter:        adapterName,
			Command:        filepath.Base(cmd.Path),
			StartTime:      wakeLeaseStartTime(childPID),
			StartedAt:      now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(wakeLeaseTTL).Format(time.RFC3339Nano),
		})
		leaseWritten = writeErr == nil
	}
	wakeLeaseMu.Unlock()

	waitErr := cmd.Wait()
	if leaseWritten {
		if rmErr := process.RemoveWakeLease(cleanRoot, childPID); rmErr != nil && waitErr == nil {
			// Best-effort cleanup; expired leases are pruned on next read/reap.
			return buf.Bytes(), false, childPID, nil
		}
	}
	return buf.Bytes(), false, childPID, waitErr
}
