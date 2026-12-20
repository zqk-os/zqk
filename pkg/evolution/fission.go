package evolution

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/logging"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// FissionController manages the autonomous division of a kernel node.
type FissionController struct {
	store  storage.ObjectStorageProvider
	spine  infrastructure.SpinalSpine
	signer crypto.Signer

	mu              sync.Mutex
	lastFissionTime time.Time
	isDividing      bool
}

// NewFissionController creates a new FissionController.
func NewFissionController(store storage.ObjectStorageProvider, spine infrastructure.SpinalSpine, signer crypto.Signer) *FissionController {
	return &FissionController{
		store:  store,
		spine:  spine,
		signer: signer,
	}
}

// Monitor checks resource availability and triggers fission if saturation thresholds are met.
func (c *FissionController) Monitor(ctx context.Context) error {
	if c == nil || c.store == nil {
		return errors.New("fission controller store is nil")
	}

	res := metrics.GetResourceAvailability()
	if res.TotalGoroutines <= 0 {
		return nil
	}

	// Autonomous Governance: Trigger fission if saturation > 85% and system integrity (PCS) > 80
	vitality, err := c.store.Read(ctx, nil, "system_vitality")
	if err != nil {
		logging.LogSwallowedError(err)
		return nil // Waiting for vitality signals
	}

	pcs, _ := vitality[objects.FieldKeyProjectConfidenceScore].(int)

	computeSaturation := float64(res.UsedGoroutines) / float64(res.TotalGoroutines)

	if computeSaturation > 0.85 && pcs > 80 {
		return c.Trigger(ctx)
	}

	return nil
}

// Trigger initiates the fission protocol.
func (c *FissionController) Trigger(ctx context.Context) error {
	if c == nil || c.spine == nil {
		return errors.New("fission controller spine is nil")
	}

	c.mu.Lock()
	if c.isDividing {
		c.mu.Unlock()
		return nil
	}
	c.isDividing = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.isDividing = false
		c.mu.Unlock()
	}()

	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info("[FISSION] Autonomous resource saturation detected. Initiating Cellular Fission...").Log()

	// 1. Create State Snapshot
	snapshotID := fmt.Sprintf("SNP-%d", time.Now().Unix())

	event := infrastructure.Event{
		ObjectID: snapshotID,
		Kind:     "fission_event",
		Op:       "initiated",
		Payload: map[string]any{
			objects.FieldKeyParentNodeID: "kernel-001",
			objects.FieldKeySnapshotID:   snapshotID,
			objects.FieldKeyReason:       "autonomous_saturation_fission",
		},
	}

	// 2. Sign Pulse
	sigStatus := "unsigned"
	if c.signer != nil {
		sig, sigErr := c.signer.Sign([]byte(fmt.Sprintf("fission:%s", snapshotID)))
		if sigErr == nil {
			sigPrefix := sig
			if len(sigPrefix) > 8 {
				sigPrefix = sigPrefix[:8]
			}
			sigStatus = "signed:" + sigPrefix
		}
	}

	// 3. Publish to Spine
	if err := c.spine.Publish(ctx, event); err != nil {
		return err
	}

	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("⚡ [HIVE PULSE] [fission] [%s] kernel-001: Initiated autonomous cellular division to node %s\n", sigStatus, snapshotID)).Log()
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[FISSION] Fission event %s published. Waiting for child peer registration...\n", snapshotID)).Log()

	c.mu.Lock()
	c.lastFissionTime = time.Now()
	c.mu.Unlock()

	return nil
}
