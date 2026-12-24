package hivemind

import (
	"context"
	"encoding/json"
	"fmt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"slices"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// HiveEvent represents a signed, high-level signal of collective intelligence.
type HiveEvent struct {
	Timestamp string         `json:"timestamp"`
	Source    string         `json:"source"`
	Category  string         `json:"category"` // e.g., "fission", "economy", "specialization", "transfer"
	Message   string         `json:"message"`
	Metadata  map[string]any `json:"metadata"`
	Signature string         `json:"signature,omitempty"`
	PublicKey string         `json:"public_key,omitempty"`
}

// ActivityLog is the 'Black Box' for the Hive Mind.
type ActivityLog struct {
	spine  infrastructure.SpinalSpine
	signer crypto.Signer
	mu     sync.Mutex
	logs   []HiveEvent
}

func NewActivityLog(spine infrastructure.SpinalSpine, signer crypto.Signer) *ActivityLog {
	return &ActivityLog{
		spine:  spine,
		signer: signer,
	}
}

// Pulse broadcasts a signed, high-fidelity event to the hive and persists it locally.
func (l *ActivityLog) Pulse(ctx context.Context, source, category, message string, metadata map[string]any) {
	if l == nil {
		return
	}
	event := HiveEvent{
		Timestamp: zqktime.NowRFC3339UTC(),
		Source:    source,
		Category:  category,
		Message:   message,
		Metadata:  metadata,
	}

	// Sign the event if a signer is available
	l.signEvent(&event)

	l.mu.Lock()
	l.logs = append(l.logs, event)
	if len(l.logs) > 1000 {
		copy(l.logs, l.logs[1:])
		l.logs[len(l.logs)-1] = HiveEvent{}
		l.logs = l.logs[:1000]
	}
	l.mu.Unlock()

	// Convert to infrastructure.Event for the Industrial Spine
	spineEvent := infrastructure.Event{
		ObjectID: fmt.Sprintf("HIVE-EVT-%d", time.Now().UnixNano()),
		Kind:     "hive_activity",
		Op:       "pulse",
		Payload: map[string]any{
			objects.FieldKeySource:    source,
			objects.FieldKeyCategory:  category,
			"message":                 message,
			objects.FieldKeyMetadata:  metadata,
			objects.FieldKeySignature: event.Signature,
			objects.FieldKeyPublicKey: event.PublicKey,
		},
	}

	if l.spine != nil {
		if err := l.spine.Publish(ctx, spineEvent); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn(fmt.Sprintf("hive pulse publish failed: %v", err)).Log()
		}
	}

	sigStatus := "unsigned"
	if event.Signature != "" {
		preview := event.Signature
		if len(preview) > 8 {
			preview = preview[:8]
		}
		sigStatus = "signed:" + preview
	}
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("⚡ [HIVE PULSE] [%s] [%s] %s: %s\n", category, sigStatus, source, message)).Log()
}

func (l *ActivityLog) signEvent(event *HiveEvent) {
	if l.signer == nil {
		return
	}
	data, err := json.Marshal(event)
	if err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn(fmt.Sprintf("hive pulse marshal failed: %v", err)).Log()
		return
	}
	sig, err := l.signer.Sign(data)
	if err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn(fmt.Sprintf("hive pulse signing failed: %v", err)).Log()
		return
	}
	event.Signature = sig
	event.PublicKey = l.signer.PublicKey()
}

// GetRecent returns a defensive copy of the last N events.
func (l *ActivityLog) GetRecent(n int) []HiveEvent {
	if l == nil || n <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.logs) {
		n = len(l.logs)
	}
	return slices.Clone(l.logs[len(l.logs)-n:])
}
