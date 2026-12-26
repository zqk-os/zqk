package specialization

import (
	"context"
	"fmt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"maps"

	"github.com/zqk-os/zqk/pkg/logging"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// MuscleHandler executes approved strategic plans and ingests data.
type MuscleHandler struct {
	store storage.ObjectStorageProvider
	spine infrastructure.SpinalSpine
}

func (h *MuscleHandler) Initialize(ctx context.Context, store storage.ObjectStorageProvider, spine infrastructure.SpinalSpine) error {
	if h == nil {
		return fmt.Errorf("muscle handler is nil")
	}
	h.store = store
	h.spine = spine
	return nil
}

func (h *MuscleHandler) Start(ctx context.Context) error {
	if h == nil || h.spine == nil {
		return fmt.Errorf("muscle handler not initialized with spine")
	}
	// Subscribe to backlog_item proposals
	return h.spine.Subscribe(ctx, objects.KindBacklogItem, h.handleBacklogProposal)
}

func (h *MuscleHandler) handleBacklogProposal(ctx context.Context, event infrastructure.Event) error {
	if event.Op == "propose" {
		title, _ := event.Payload[objects.FieldKeyTitle].(string)
		priority, _ := event.Payload[objects.FieldKeyPriorityTier].(string)

		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[MUSCLE] Received proposal: %s (Priority: %s). Validating for execution...\n", title, priority)).Log()

		// In a real scenario, this would check against security policies and resource availability
		// For now, we simulate "acceptance" and "start of work"
		if priority == "P1" {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[MUSCLE] P1 detected. Fast-tracking execution of %s\n", event.ObjectID)).Log()

			// Clone payload map so concurrent subscribers on the spine never race on event.Payload.
			clonedPayload := maps.Clone(event.Payload)
			if clonedPayload == nil {
				clonedPayload = make(map[string]any, 1)
			}
			clonedPayload[objects.FieldKeyStatus] = "in_progress"

			// Publish execution update
			execEvent := infrastructure.Event{
				ObjectID: event.ObjectID,
				Kind:     objects.KindBacklogItem,
				Op:       "execute",
				Payload:  clonedPayload,
			}
			if h.spine != nil {
				if err := h.spine.Publish(ctx, execEvent); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func (h *MuscleHandler) Stop() error {
	return nil
}
