package liveness

import (
	"context"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// HolonVitality captures the real-time metabolic status of a monitored holon or worker.
type HolonVitality struct {
	HolonID       string            `json:"holon_id"`
	PID           int               `json:"pid"`
	CadenceMS     int               `json:"cadence_ms"`
	Phase         string            `json:"phase"`
	LastSeenAgoMS int64             `json:"last_seen_ago_ms"`
	Ischemic      bool              `json:"ischemic"`
	PulseCount    int64             `json:"pulse_count"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// HolonRecord stores in-memory state and decay deadlines for a holon.
type HolonRecord struct {
	LastPacket *PulsePacket
	ReceivedAt time.Time
	Deadline   time.Time
	PulseCount int64
	Ischemic   bool
}

// IschemiaHandler is invoked when a holon misses its pulse deadline.
type IschemiaHandler func(record *HolonRecord)

// ReperfusionHandler is invoked when an ischemic holon resumes pulsing.
type ReperfusionHandler func(record *HolonRecord)

// DecayTracker manages in-memory decay state and dead-mans-switch detection.
type DecayTracker struct {
	mu            sync.RWMutex
	records       map[string]*HolonRecord
	onIschemia    IschemiaHandler
	onReperfusion ReperfusionHandler
}

// NewDecayTracker initializes a thread-safe decay tracker.
func NewDecayTracker(onIschemia IschemiaHandler, onReperfusion ReperfusionHandler) *DecayTracker {
	return &DecayTracker{
		records:       make(map[string]*HolonRecord),
		onIschemia:    onIschemia,
		onReperfusion: onReperfusion,
	}
}

func clonePulsePacket(p *PulsePacket) *PulsePacket {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Metadata != nil {
		cp.Metadata = maps.Clone(p.Metadata)
	}
	return &cp
}

func cloneHolonRecord(rec *HolonRecord) *HolonRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	cp.LastPacket = clonePulsePacket(rec.LastPacket)
	return &cp
}

// RecordPulse ingests an incoming PulsePacket, updating the holon's decay deadline.
func (dt *DecayTracker) RecordPulse(p *PulsePacket) {
	if dt == nil || p == nil || p.HolonID == "" {
		return
	}

	cloned := clonePulsePacket(p)

	dt.mu.Lock()
	defer dt.mu.Unlock()

	if dt.records == nil {
		dt.records = make(map[string]*HolonRecord)
	}

	now := time.Now()
	cadenceMS := cloned.CadenceMS
	if cadenceMS <= 0 {
		cadenceMS = DefaultCadenceMS
	}
	timeoutDur := time.Duration(cadenceMS*DefaultIschemicMultiplier) * time.Millisecond
	deadline := now.Add(timeoutDur)

	rec, exists := dt.records[cloned.HolonID]
	if !exists {
		dt.records[cloned.HolonID] = &HolonRecord{
			LastPacket: cloned,
			ReceivedAt: now,
			Deadline:   deadline,
			PulseCount: 1,
			Ischemic:   false,
		}
		return
	}

	wasIschemic := rec.Ischemic
	rec.LastPacket = cloned
	rec.ReceivedAt = now
	rec.Deadline = deadline
	rec.PulseCount++
	rec.Ischemic = false

	if wasIschemic && dt.onReperfusion != nil {
		recCopy := cloneHolonRecord(rec)
		goroutinelabels.NewGoroutine("liveness_reperfusion", "handle holon reperfusion").StartSimple(func() { dt.onReperfusion(recCopy) })
	}
}

// Sweep checks all tracked holons against their deadlines and fires ischemia handlers for breaches.
func (dt *DecayTracker) Sweep(now time.Time) []string {
	if dt == nil {
		return nil
	}
	dt.mu.Lock()
	defer dt.mu.Unlock()

	var ischemicIDs []string
	for id, rec := range dt.records {
		if !rec.Ischemic && now.After(rec.Deadline) {
			rec.Ischemic = true
			ischemicIDs = append(ischemicIDs, id)
			if dt.onIschemia != nil {
				recCopy := cloneHolonRecord(rec)
				goroutinelabels.NewGoroutine("liveness_ischemia", "handle holon ischemia").StartSimple(func() { dt.onIschemia(recCopy) })
			}
		}
	}
	sort.Strings(ischemicIDs)
	return ischemicIDs
}

// VitalitySnapshot returns a point-in-time slice of vitality metrics across all tracked holons.
func (dt *DecayTracker) VitalitySnapshot() []HolonVitality {
	if dt == nil {
		return nil
	}
	dt.mu.RLock()
	defer dt.mu.RUnlock()

	now := time.Now()
	res := make([]HolonVitality, 0, len(dt.records))
	for id, rec := range dt.records {
		if rec == nil || rec.LastPacket == nil {
			continue
		}
		v := HolonVitality{
			HolonID:       id,
			PID:           rec.LastPacket.PID,
			CadenceMS:     rec.LastPacket.CadenceMS,
			Phase:         rec.LastPacket.Phase,
			LastSeenAgoMS: now.Sub(rec.ReceivedAt).Milliseconds(),
			Ischemic:      rec.Ischemic,
			PulseCount:    rec.PulseCount,
			Metadata:      maps.Clone(rec.LastPacket.Metadata),
		}
		res = append(res, v)
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].HolonID < res[j].HolonID
	})
	return res
}

// Remove cleans up a terminated or completed holon from the decay table.
func (dt *DecayTracker) Remove(holonID string) {
	if dt == nil {
		return
	}
	dt.mu.Lock()
	delete(dt.records, holonID)
	dt.mu.Unlock()
}

// PulseListener hosts the Unix domain datagram socket and routes received pulses to the decay tracker.
type PulseListener struct {
	socketPath string
	tracker    *DecayTracker
	conn       net.PacketConn
	mu         sync.Mutex
	started    bool
	stopped    bool
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

// NewPulseListener creates a pulse listener bound to socketPath.
func NewPulseListener(socketPath string, tracker *DecayTracker) *PulseListener {
	if tracker == nil {
		tracker = NewDecayTracker(nil, nil)
	}
	return &PulseListener{
		socketPath: socketPath,
		tracker:    tracker,
		stopCh:     make(chan struct{}),
	}
}

// Start begins listening on the Unix domain datagram socket and starts background decay sweeping.
func (pl *PulseListener) Start(ctx context.Context) error {
	if pl == nil {
		return errfmt.Errorf("cannot start nil pulse listener")
	}
	if err := strutil.ErrorOnBlank(pl.socketPath, "liveness socket path is required"); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	pl.mu.Lock()
	defer pl.mu.Unlock()

	if pl.started {
		return errfmt.Errorf("pulse listener already started")
	}
	if pl.stopped {
		return errfmt.Errorf("pulse listener already stopped")
	}

	// Ensure parent directory exists
	if paths.IsShortRuntimeSocketPath(pl.socketPath) {
		if err := paths.EnsureUnixSocketDir(pl.socketPath); err != nil {
			return errfmt.Errorf("create socket directory: %w", err)
		}
	} else {
		dir := filepath.Dir(pl.socketPath)
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			return errfmt.Errorf("create socket directory: %w", err)
		}
	}

	// Refuse to remove an existing non-socket file at socketPath (fail closed).
	if info, statErr := fileutil.Lstat(pl.socketPath); statErr == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errfmt.Errorf("refusing to remove non-socket path %q", pl.socketPath)
		}
		if rmErr := fileutil.Remove(pl.socketPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			return errfmt.Errorf("remove stale socket %q: %w", pl.socketPath, rmErr)
		}
	} else if !fileutil.IsNotExist(statErr) {
		return errfmt.Errorf("stat socket path %q: %w", pl.socketPath, statErr)
	}

	addr := &net.UnixAddr{Name: pl.socketPath, Net: "unixgram"}
	conn, err := net.ListenUnixgram("unixgram", addr)
	if err != nil {
		return paths.WrapUnixSocketBindError(pl.socketPath, err)
	}

	// Set socket file permissions
	if chErr := fileutil.Chmod(pl.socketPath, paths.SocketPerm666); chErr != nil {
		// Non-fatal if environment denies chmod
		logging.LogSwallowedError(chErr)
	}

	pl.conn = conn
	pl.started = true

	pl.wg.Add(2)
	goroutinelabels.NewGoroutine("liveness_read_loop", "read incoming liveness datagrams").StartSimple(func() { pl.readLoop(conn) })
	goroutinelabels.NewGoroutine("liveness_sweep_loop", "sweep decay table for ischemic holons").StartSimple(func() { pl.sweepLoop(ctx) })
	return nil
}

// Tracker returns the underlying DecayTracker.
func (pl *PulseListener) Tracker() *DecayTracker {
	if pl == nil {
		return nil
	}
	return pl.tracker
}

// Stop cleanly unbinds the socket and terminates processing loops.
func (pl *PulseListener) Stop() error {
	if pl == nil {
		return nil
	}
	pl.mu.Lock()
	if pl.stopped {
		pl.mu.Unlock()
		return nil
	}
	pl.stopped = true
	started := pl.started
	conn := pl.conn
	pl.conn = nil
	close(pl.stopCh)
	pl.mu.Unlock()

	if conn != nil {
		if closeErr := conn.Close(); closeErr != nil {
			// Best-effort socket close.
			logging.LogSwallowedError(closeErr)
		}
	}
	if started {
		pl.wg.Wait()
		if info, statErr := fileutil.Lstat(pl.socketPath); statErr == nil && info.Mode()&os.ModeSocket != 0 {
			if rmErr := fileutil.Remove(pl.socketPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				// Cleanup is best-effort.
				logging.LogSwallowedError(rmErr)
			}
		}
	}
	return nil
}

func (pl *PulseListener) readLoop(conn net.PacketConn) {
	defer pl.wg.Done()
	if conn == nil {
		return
	}
	buf := make([]byte, MaxPulsePacketBytes)

	for {
		select {
		case <-pl.stopCh:
			return
		default:
		}

		if dlErr := conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); dlErr != nil {
			return
		}
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			select {
			case <-pl.stopCh:
				return
			default:
				// transient read error; continue listening
				continue
			}
		}

		if n <= 0 {
			continue
		}

		pkt, err := DecodePulsePacket(buf[:n])
		if err != nil {
			// discard malformed datagrams cleanly
			continue
		}

		pl.tracker.RecordPulse(pkt)
	}
}

func (pl *PulseListener) sweepLoop(ctx context.Context) {
	defer pl.wg.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-pl.stopCh:
			return
		case t := <-ticker.C:
			pl.tracker.Sweep(t)
		}
	}
}

// NewProjectPulseListener creates a pulse listener wired to the project's canonical socket path.
func NewProjectPulseListener(projectRoot string, tracker *DecayTracker) *PulseListener {
	return NewPulseListener(paths.LivenessSocketPath(projectRoot), tracker)
}
