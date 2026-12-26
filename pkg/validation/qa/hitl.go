package qa

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
)

const (
	disparityInterruptProfile      = "policy"
	disparityAutoAckSteeringAction = "auto-resolved on verified proof"
	disparityDefaultResolveReason  = "qa_auditor_pass"
)

// InterruptEmitter handles the emission of policy interrupts for QA disparities.
type InterruptEmitter struct {
	projectRoot string

	mu            sync.Mutex
	lastDisparity map[string]string
}

func NewInterruptEmitter(projectRoot string) *InterruptEmitter {
	return &InterruptEmitter{projectRoot: projectRoot}
}

// ProjectRoot returns the configured project root directory.
func (e *InterruptEmitter) ProjectRoot() string {
	if e == nil {
		return ""
	}
	return e.projectRoot
}

// EmitDisparityInterrupt triggers a high-severity policy interrupt for a structural disparity.
func (e *InterruptEmitter) EmitDisparityInterrupt(ctx context.Context, itemID string, reason string) error {
	e.recordDisparity(itemID, reason)
	record := policyinterrupt.InterruptRecord{
		Ts:          time.Now(),
		Profile:     disparityInterruptProfile,
		Severity:    policyinterrupt.SeverityCritical,
		AckRequired: true,
		DedupeKey:   DisparityDedupeKey(itemID),
		Message:     fmt.Sprintf("QA Disparity Detected for %s: %s", itemID, reason),
	}
	return policyinterrupt.AppendInterrupt(e.projectRoot, record)
}

// DisparityDedupeKey is the policy-interrupt dedupe key for a QA disparity on itemID.
func DisparityDedupeKey(itemID string) string {
	return fmt.Sprintf("qa-disparity-%s", itemID)
}

func (e *InterruptEmitter) recordDisparity(itemID, reason string) {
	if e == nil {
		return
	}
	concurrency.DoLocked(&e.mu, func() {
		if e.lastDisparity == nil {
			e.lastDisparity = make(map[string]string)
		}
		e.lastDisparity[itemID] = reason
	})
}

// LastDisparity returns the most recent disparity reason emitted for itemID by
// this emitter instance, so one-shot callers can explain a withheld QASuccess.
func (e *InterruptEmitter) LastDisparity(itemID string) (string, bool) {
	if e == nil {
		return "", false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	reason, ok := e.lastDisparity[itemID]
	return reason, ok
}

// ResolveDisparityInterrupt acknowledges a pending qa-disparity-<itemID> policy
// interrupt after verified proof (such as QASuccess issuance or a passing CRIT
// test run). It is an idempotent no-op when no pending interrupt exists.
func ResolveDisparityInterrupt(projectRoot, itemID, reason string) error {
	root := strings.TrimSpace(projectRoot)
	id := strings.TrimSpace(itemID)
	if root == "" || id == "" {
		return nil
	}
	dedupeKey := DisparityDedupeKey(id)
	pending, err := policyinterrupt.HasPendingCriticalInterrupt(root, disparityInterruptProfile, dedupeKey)
	if err != nil {
		return err
	}
	if !pending {
		return nil
	}
	ackReason := strings.TrimSpace(reason)
	if ackReason == "" {
		ackReason = disparityDefaultResolveReason
	}
	return policyinterrupt.AppendAck(root, policyinterrupt.AckRecord{
		Profile:        disparityInterruptProfile,
		DedupeKey:      dedupeKey,
		AckedBy:        objects.DefaultSystemAccountID,
		Reason:         ackReason,
		SteeringAction: disparityAutoAckSteeringAction,
	})
}

// AckDisparityOnPass acknowledges any pending qa-disparity interrupt for itemID after a clean audit.
// Best-effort: never fails the caller's audit success path.
func (e *InterruptEmitter) AckDisparityOnPass(itemID string) {
	if e == nil || strings.TrimSpace(itemID) == "" || strings.TrimSpace(e.projectRoot) == "" {
		return
	}
	if err := ResolveDisparityInterrupt(e.projectRoot, itemID, disparityDefaultResolveReason); err != nil {
		logging.LogSwallowedError(err)
	}
}
