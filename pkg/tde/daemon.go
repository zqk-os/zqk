package tde

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

const defaultDaemonInterval = time.Second

// Mutator is the interface for applying high-risk mutations.
type Mutator interface {
	ApplyEnvelope(ctx context.Context, env Envelope) error
}

// Daemon runs the background loop to commit expired TDE envelopes.
type Daemon struct {
	projectRoot string
	wal         *StagingWAL
	mutator     Mutator
	interval    time.Duration
	mu          sync.Mutex
	started     bool
	stopped     bool
	stopCh      chan struct{}
	doneCh      chan struct{}
}

// NewDaemon creates a new TDE daemon.
func NewDaemon(projectRoot string, wal *StagingWAL, mutator Mutator, interval time.Duration) *Daemon {
	if interval <= 0 {
		interval = defaultDaemonInterval
	}
	return &Daemon{
		projectRoot: projectRoot,
		wal:         wal,
		mutator:     mutator,
		interval:    interval,
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
}

// Start begins the background loop.
func (d *Daemon) Start() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.started || d.stopped {
		d.mu.Unlock()
		return
	}
	if d.interval <= 0 {
		d.interval = defaultDaemonInterval
	}
	if d.stopCh == nil {
		d.stopCh = make(chan struct{})
	}
	if d.doneCh == nil {
		d.doneCh = make(chan struct{})
	}
	d.started = true
	d.mu.Unlock()

	goroutinelabels.NewGoroutine("tde.daemon_loop", "running TDE daemon commit loop").StartSimple(func() {
		d.loop()
	})
}

// Stop halts the background loop.
func (d *Daemon) Stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	d.stopped = true
	started := d.started
	if d.stopCh != nil {
		close(d.stopCh)
	}
	doneCh := d.doneCh
	d.mu.Unlock()

	if started && doneCh != nil {
		<-doneCh
	}
}

func (d *Daemon) loop() {
	defer close(d.doneCh)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()

	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.processExpired()
		}
	}
}

// ProcessExpired runs a single pass of the daemon loop (useful for testing).
func (d *Daemon) ProcessExpired(ctx context.Context) error {
	return d.processExpiredContext(ctx)
}

func (d *Daemon) processExpired() {
	if err := d.processExpiredContext(context.Background()); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		logger.Error("TDE Daemon process expired failed", err)
	}
}

func (d *Daemon) processExpiredContext(ctx context.Context) error {
	if d == nil {
		return errfmt.Errorf("tde daemon is nil")
	}
	if d.mutator == nil {
		return errfmt.Errorf("tde daemon mutator is required")
	}
	if d.wal == nil {
		return errfmt.Errorf("tde daemon staging WAL is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	active, err := LoadActive(d.projectRoot)
	if err != nil {
		return errfmt.Newf("load active envelopes").Wrap(err)
	}

	now := time.Now().UTC()
	for _, env := range active {
		if err := ctx.Err(); err != nil {
			return err
		}
		if now.After(env.ExecuteAt) || now.Equal(env.ExecuteAt) {
			// REQ-503: Hard-Block Governance (Crystalline Fortress)
			// High-risk mutations (policy, keystore, requirement) require explicit human authorization.
			if isHighRisk(env) {
				logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
				logger.Warn("ABORT: High-risk TDE envelope blocked from auto-commit. Requires manual authorization.",
					logging.String("envelope_id", env.ID),
					logging.String("kind", env.Kind))

				// Move to 'governance_block' status in pulse (simulated via log)
				logger.Info(fmt.Sprintf("⚡ [HIVE PULSE] [governance_block] system: Blocked auto-commit of %s %s (%s)\n", env.Operation, env.TargetID, env.Kind))
				continue
			}

			// Apply mutation
			if err := d.mutator.ApplyEnvelope(ctx, env); err != nil {
				logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
				logger.Error("Failed to apply TDE envelope", err, logging.String("envelope_id", env.ID))
				continue
			}

			// Mark committed
			if err := d.wal.MarkCommitted(env.ID); err != nil {
				logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
				logger.Error("Failed to mark TDE envelope committed", err, logging.String("envelope_id", env.ID))
				continue
			}
		}
	}
	return d.wal.Sync()
}

func isHighRisk(env Envelope) bool {
	highRiskKinds := map[string]bool{
		"policy":      true,
		"keystore":    true,
		"requirement": true,
		"reputation":  true,
	}

	normalizedKind := strings.ToLower(strings.TrimSpace(env.Kind))
	if highRiskKinds[normalizedKind] {
		return true
	}

	// REQ-503: Harden check by ID prefix (Defense in Depth)
	// Even if Kind is lied about, we block known system ID patterns (case- and whitespace-normalized).
	normalizedTargetID := strings.ToUpper(strings.TrimSpace(env.TargetID))
	idPrefixes := []string{"POL-", "REQ-", "GOAL-", "KEY-", "REP-"}
	for _, prefix := range idPrefixes {
		if strings.HasPrefix(normalizedTargetID, prefix) {
			return true
		}
	}

	return false
}
