package observer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/featureflags"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// Stream observer hook identifiers emitted to .zqk/streams/observer/events.jsonl.
	StreamHookSessionStart = "session_start"
	StreamHookPreCommand   = "pre_command"
	StreamHookPreEdit      = "pre_edit"
	StreamHookContinuation = "continuation"

	streamObserverEnvKey       = "ZQK_STREAM_OBSERVER"
	streamTeeGoroutineName     = "observer_stream_tee_writer"
	streamTeeGoroutinePurpose  = "writing redacted observer hook stream events"
	defaultStreamTeeBufferSize = 256
	defaultStreamTeeMaxEvents  = 5000
	defaultStreamTeeMaxAge     = 7 * 24 * time.Hour
	streamTeeScannerInitBytes  = 64 * 1024
	streamTeeScannerMaxBytes   = 4 * 1024 * 1024
)

// StreamEvent represents a single hook observation event persisted as redacted JSONL.
type StreamEvent struct {
	Seq       uint64    `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	StreamEventCommon
	SessionID   string `json:"session_id,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	ProjectRoot string `json:"project_root,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// StreamTeeConfig configures a bounded non-blocking StreamTee.
type StreamTeeConfig struct {
	ProjectRoot string
	EventsPath  string
	Enabled     bool
	BufferSize  int
	MaxEvents   int
	MaxAge      time.Duration
	Now         func() time.Time
}

// StreamTeeSnapshot exposes atomic ring/writer counters and buffer state.
type StreamTeeSnapshot struct {
	Enabled       bool   `json:"enabled"`
	Enqueued      uint64 `json:"enqueued"`
	Written       uint64 `json:"written"`
	DroppedOldest uint64 `json:"dropped_oldest"`
	WriteErrors   uint64 `json:"write_errors"`
	PrunedEvents  uint64 `json:"pruned_events"`
	Buffered      int    `json:"buffered"`
	Capacity      int    `json:"capacity"`
	LastSeq       uint64 `json:"last_seq"`
	EventsPath    string `json:"events_path,omitempty"`
}

// StreamTee buffers hook events in a bounded non-blocking ring and flushes
// redacted JSONL records asynchronously on a labeled background goroutine.
type StreamTee struct {
	eventsPath string
	maxEvents  int
	maxAge     time.Duration
	now        func() time.Time

	enabled       atomic.Bool
	enqueued      atomic.Uint64
	written       atomic.Uint64
	droppedOldest atomic.Uint64
	writeErrors   atomic.Uint64
	prunedEvents  atomic.Uint64
	lastSeq       atomic.Uint64

	mu         sync.Mutex
	ring       []StreamEvent
	head       int
	count      int
	started    bool
	closed     bool
	notifyCh   chan struct{}
	stopCh     chan struct{}
	flushReqCh chan chan error
	wg         sync.WaitGroup

	// Writer-goroutine exclusive state.
	writerInit bool
	nextSeq    uint64
	lineCount  int
	oldestTS   time.Time

	// Test hook invoked inside the writer goroutine before persisting a drained batch.
	beforeWriteHook func()
}

var (
	featureFlagStreamObserverMemo stampmemo.Table[bool]

	defaultStreamTeesMu     sync.Mutex
	defaultStreamTees       = make(map[string]*StreamTee)
	defaultStreamTeesActive atomic.Bool
)

// NewStreamTee constructs a bounded non-blocking stream tee.
// When cfg.Enabled is false, no goroutine is started and Tee returns immediately.
func NewStreamTee(cfg StreamTeeConfig) *StreamTee {
	eventsPath := strings.TrimSpace(cfg.EventsPath)
	if eventsPath == "" && strings.TrimSpace(cfg.ProjectRoot) != "" {
		eventsPath = paths.ObserverStreamEventsPath(strings.TrimSpace(cfg.ProjectRoot))
	}

	bufSize := cfg.BufferSize
	if bufSize <= 0 {
		bufSize = defaultStreamTeeBufferSize
	}
	maxEvents := cfg.MaxEvents
	if maxEvents == 0 {
		maxEvents = defaultStreamTeeMaxEvents
	}
	maxAge := cfg.MaxAge
	if maxAge == 0 {
		maxAge = defaultStreamTeeMaxAge
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	tee := &StreamTee{
		eventsPath: eventsPath,
		maxEvents:  maxEvents,
		maxAge:     maxAge,
		now:        nowFn,
	}
	if cfg.Enabled && eventsPath != "" {
		tee.enabled.Store(true)
		tee.ring = make([]StreamEvent, bufSize)
		tee.notifyCh = make(chan struct{}, 1)
		tee.stopCh = make(chan struct{})
		tee.flushReqCh = make(chan chan error, 8)
	}
	return tee
}

// IsEnabled reports whether this StreamTee instance is active.
func (t *StreamTee) IsEnabled() bool {
	return t != nil && t.enabled.Load()
}

// DroppedOldest returns the number of queued events overwritten due to ring overflow.
func (t *StreamTee) DroppedOldest() uint64 {
	if t == nil {
		return 0
	}
	return t.droppedOldest.Load()
}

// Snapshot returns current counters and ring utilization.
func (t *StreamTee) Snapshot() StreamTeeSnapshot {
	if t == nil {
		return StreamTeeSnapshot{}
	}
	var buffered, capacity int
	if t.enabled.Load() {
		t.mu.Lock()
		buffered = t.count
		capacity = len(t.ring)
		t.mu.Unlock()
	}
	return StreamTeeSnapshot{
		Enabled:       t.enabled.Load(),
		Enqueued:      t.enqueued.Load(),
		Written:       t.written.Load(),
		DroppedOldest: t.droppedOldest.Load(),
		WriteErrors:   t.writeErrors.Load(),
		PrunedEvents:  t.prunedEvents.Load(),
		Buffered:      buffered,
		Capacity:      capacity,
		LastSeq:       t.lastSeq.Load(),
		EventsPath:    t.eventsPath,
	}
}

// Tee enqueues ev into the bounded ring buffer without blocking.
// When disabled, it returns immediately with zero allocations, zero channel sends,
// and zero disk I/O.
func (t *StreamTee) Tee(ev StreamEvent) bool {
	if t == nil || !t.enabled.Load() {
		return false
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = t.now().UTC()
	}

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return false
	}
	if !t.started {
		t.started = true
		t.startWriterLocked()
	}
	if t.count == len(t.ring) {
		t.ring[t.head] = ev
		t.head = (t.head + 1) % len(t.ring)
		t.droppedOldest.Add(1)
	} else {
		tail := (t.head + t.count) % len(t.ring)
		t.ring[tail] = ev
		t.count++
	}
	t.enqueued.Add(1)
	t.mu.Unlock()

	select {
	case t.notifyCh <- struct{}{}:
	default:
	}
	return true
}

func (t *StreamTee) startWriterLocked() {
	goroutinelabels.NewGoroutine(streamTeeGoroutineName, streamTeeGoroutinePurpose).
		AsControlPlane().
		WithWaitGroup(&t.wg).
		StartSimple(t.writerLoop)
}

func (t *StreamTee) writerLoop() {
	for {
		select {
		case <-t.notifyCh:
			t.drainAndWrite()
		case ack := <-t.flushReqCh:
			t.drainAndWrite()
			ack <- nil
		case <-t.stopCh:
			t.drainAndWrite()
			for {
				select {
				case ack := <-t.flushReqCh:
					ack <- nil
				default:
					return
				}
			}
		}
	}
}

func (t *StreamTee) popBatch() []StreamEvent {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.count == 0 {
		return nil
	}
	batch := make([]StreamEvent, t.count)
	n := len(t.ring)
	for i := 0; i < t.count; i++ {
		idx := (t.head + i) % n
		batch[i] = t.ring[idx]
		t.ring[idx] = StreamEvent{}
	}
	t.head = 0
	t.count = 0
	return batch
}

func (t *StreamTee) drainAndWrite() {
	for {
		batch := t.popBatch()
		if len(batch) == 0 {
			return
		}
		if t.beforeWriteHook != nil {
			t.beforeWriteHook()
		}
		t.writeBatch(batch)
	}
}

func (t *StreamTee) ensureWriterInitialized() {
	if t.writerInit {
		return
	}
	t.writerInit = true
	t.nextSeq = 1
	if !fileutil.IsRegularFile(t.eventsPath) {
		return
	}

	f, err := fileutil.Open(t.eventsPath)
	if err != nil {
		return
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, streamTeeScannerInitBytes), streamTeeScannerMaxBytes)
	var maxSeq uint64
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		t.lineCount++
		var meta struct {
			Seq       uint64    `json:"seq"`
			Timestamp time.Time `json:"timestamp"`
		}
		if json.Unmarshal(line, &meta) == nil {
			if meta.Seq > maxSeq {
				maxSeq = meta.Seq
			}
			if !meta.Timestamp.IsZero() && (t.oldestTS.IsZero() || meta.Timestamp.Before(t.oldestTS)) {
				t.oldestTS = meta.Timestamp
			}
		}
	}
	if maxSeq > 0 {
		t.nextSeq = maxSeq + 1
		t.lastSeq.Store(maxSeq)
	}
}

func (t *StreamTee) writeBatch(batch []StreamEvent) {
	unlock, lockErr := lockObserverStreamFiles(t.eventsPath)
	if lockErr != nil {
		t.writeErrors.Add(1)
		return
	}
	defer unlock()

	// Re-read sequence and line counts while holding the cross-process lock so
	// concurrent writers cannot assign duplicate sequence numbers.
	t.writerInit = false
	t.lineCount = 0
	t.oldestTS = time.Time{}
	t.ensureWriterInitialized()

	if err := fileutil.MkdirAll(filepath.Dir(t.eventsPath), paths.DirPerm700); err != nil {
		t.writeErrors.Add(1)
		return
	}

	now := t.now().UTC()
	var buf bytes.Buffer
	for i := range batch {
		scrubbed := RedactStreamEvent(batch[i])
		if scrubbed.Timestamp.IsZero() {
			scrubbed.Timestamp = now
		}
		if t.oldestTS.IsZero() {
			t.oldestTS = scrubbed.Timestamp
		}
		scrubbed.Seq = t.nextSeq
		t.nextSeq++

		line, err := json.Marshal(scrubbed)
		if err != nil {
			t.writeErrors.Add(1)
			continue
		}
		appendJSONLine(&buf, line)
		t.lineCount++
		t.written.Add(1)
		t.lastSeq.Store(scrubbed.Seq)
	}

	if buf.Len() > 0 {
		f, err := fileutil.OpenFile(t.eventsPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
		if err != nil {
			t.writeErrors.Add(1)
			return
		}
		_, writeErr := f.Write(buf.Bytes())
		chmodErr := f.Chmod(paths.FilePerm600)
		closeErr := f.Close()
		if writeErr != nil || chmodErr != nil || closeErr != nil {
			t.writeErrors.Add(1)
			return
		}
	}

	needsCountPrune := t.maxEvents > 0 && t.lineCount > t.maxEvents+t.maxEvents/5
	needsAgePrune := t.maxAge > 0 && !t.oldestTS.IsZero() && now.Sub(t.oldestTS) > t.maxAge
	if needsCountPrune || needsAgePrune {
		if err := t.pruneEventsFile(now); err != nil {
			t.writeErrors.Add(1)
		}
	}
}

func (t *StreamTee) pruneEventsFile(now time.Time) error {
	f, err := fileutil.Open(t.eventsPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			t.lineCount = 0
			t.oldestTS = time.Time{}
			return nil
		}
		return err
	}

	type retainedLine struct {
		raw []byte
		ts  time.Time
	}
	var kept []retainedLine
	var pruned uint64

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, streamTeeScannerInitBytes), streamTeeScannerMaxBytes)
	for scanner.Scan() {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var meta struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			pruned++
			continue
		}
		if t.maxAge > 0 && !meta.Timestamp.IsZero() && now.Sub(meta.Timestamp) > t.maxAge {
			pruned++
			continue
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		kept = append(kept, retainedLine{raw: cp, ts: meta.Timestamp})
	}
	scanErr := scanner.Err()
	if closeErr := f.Close(); closeErr != nil {
		logging.LogSwallowedError(closeErr)
	}
	if scanErr != nil {
		return scanErr
	}

	if t.maxEvents > 0 && len(kept) > t.maxEvents {
		excess := len(kept) - t.maxEvents
		pruned += uint64(excess) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
		kept = kept[excess:]
	}

	var out bytes.Buffer
	var newOldest time.Time
	for _, item := range kept {
		if newOldest.IsZero() && !item.ts.IsZero() {
			newOldest = item.ts
		}
		appendJSONLine(&out, item.raw)
	}

	if err := fileutil.WriteDurableSecureFile(t.eventsPath, out.Bytes()); err != nil {
		return err
	}
	t.lineCount = len(kept)
	t.oldestTS = newOldest
	if pruned > 0 {
		t.prunedEvents.Add(pruned)
	}
	return nil
}

// Flush waits until all currently buffered events have been persisted to disk
// or ctx expires. Returns immediately if disabled or no events were buffered.
func (t *StreamTee) Flush(ctx context.Context) error {
	if t == nil || !t.enabled.Load() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	t.mu.Lock()
	started := t.started
	closed := t.closed
	t.mu.Unlock()
	if !started {
		return nil
	}
	if closed {
		t.wg.Wait()
		return nil
	}

	ack := make(chan error, 1)
	select {
	case t.flushReqCh <- ack:
	case <-t.stopCh:
		t.wg.Wait()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}

	select {
	case err := <-ack:
		return err
	case <-t.stopCh:
		t.wg.Wait()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close flushes remaining buffered events and stops the background writer goroutine.
func (t *StreamTee) Close() error {
	if t == nil || !t.enabled.Load() {
		return nil
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		t.wg.Wait()
		return nil
	}
	t.closed = true
	started := t.started
	if started {
		close(t.stopCh)
	}
	t.mu.Unlock()

	if started {
		t.wg.Wait()
	}
	return nil
}

// RedactStreamEvent returns a copy of ev with all string and map fields scrubbed
// using secretpatterns.Definitions and credential/auth/URL/kv patterns.
func RedactStreamEvent(ev StreamEvent) StreamEvent {
	out := ev
	out.Hook = secretpatterns.RedactText(out.Hook)
	out.Vendor = secretpatterns.RedactText(out.Vendor)
	out.SessionID = secretpatterns.RedactText(out.SessionID)
	out.ToolName = secretpatterns.RedactText(out.ToolName)
	out.Decision = secretpatterns.RedactText(out.Decision)
	out.Reason = secretpatterns.RedactText(out.Reason)
	out.CommandLine = secretpatterns.RedactText(out.CommandLine)
	out.TargetPath = secretpatterns.RedactText(out.TargetPath)
	out.Cwd = secretpatterns.RedactText(out.Cwd)
	out.ProjectRoot = secretpatterns.RedactText(out.ProjectRoot)
	if out.Metadata != nil {
		out.Metadata = secretpatterns.RedactMap(out.Metadata)
	}
	return out
}

// IsStreamObserverEnabled reports whether stream_observer / ZQK_STREAM_OBSERVER
// opt-in is enabled. Disabled by default with zero disk writes.
func IsStreamObserverEnabled(projectRoot string) bool {
	if state, explicit := streamObserverEnvOverride(); explicit {
		return state
	}
	if projectRoot == "" {
		return false
	}
	return isStreamObserverConfigured(projectRoot)
}

func streamObserverEnvOverride() (enabled bool, explicit bool) {
	raw := os.Getenv(streamObserverEnvKey)
	if raw == "" && brand.ExecutableName() != brand.CanonicalExecutableToken {
		raw = zqkenv.StreamObserver().Get()
	}
	if raw == "" {
		return false, false
	}
	if strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "yes") || strings.EqualFold(raw, "on") {
		return true, true
	}
	if strings.EqualFold(raw, "0") || strings.EqualFold(raw, "false") || strings.EqualFold(raw, "no") || strings.EqualFold(raw, "off") {
		return false, true
	}
	return false, false
}

func isStreamObserverConfigured(projectRoot string) bool {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == "" {
		return false
	}

	ffPath := datacell.FeatureFlagsPath(trimmedRoot)
	if stamp := stampmemo.Of(ffPath); stamp != 0 {
		enabled, loadErr := featureFlagStreamObserverMemo.Load(ffPath, stamp, func() (bool, error) {
			data, err := fileutil.ReadFile(ffPath)
			if err != nil {
				logging.LogSwallowedError(err)
				return false, nil
			}
			var doc struct {
				Flags []*featureflags.FeatureFlag `json:"flags"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				logging.LogSwallowedError(err)
				return false, nil
			}
			for _, f := range doc.Flags {
				if f != nil && f.Name == featureflags.FlagStreamObserver {
					return f.Enabled, nil
				}
			}
			return false, nil
		})
		if loadErr != nil {
			logging.LogSwallowedError(loadErr)
		}
		if enabled {
			return true
		}
	}

	cfg := config.LoadForRoot(trimmedRoot)
	if cfg != nil && cfg.System.StreamObserver != nil && *cfg.System.StreamObserver {
		return true
	}
	return false
}

// TeeHookEvent emits a hook event to the project-scoped opt-in StreamTee.
// When stream_observer / ZQK_STREAM_OBSERVER is disabled (the default), it
// returns immediately with zero channel sends and zero observer disk I/O.
func TeeHookEvent(projectRoot string, ev StreamEvent) bool {
	if !IsStreamObserverEnabled(projectRoot) {
		return false
	}
	resolvedRoot := strings.TrimSpace(projectRoot)
	if resolvedRoot == "" {
		resolvedRoot = paths.ResolveProjectRoot(".")
	}
	if resolvedRoot == "" {
		return false
	}
	resolvedRoot = filepath.Clean(resolvedRoot)
	if ev.ProjectRoot == "" {
		ev.ProjectRoot = resolvedRoot
	}
	tee := getOrCreateDefaultStreamTee(resolvedRoot)
	return tee.Tee(ev)
}

func getOrCreateDefaultStreamTee(projectRoot string) *StreamTee {
	defaultStreamTeesMu.Lock()
	defer defaultStreamTeesMu.Unlock()

	if tee, ok := defaultStreamTees[projectRoot]; ok && tee != nil {
		tee.mu.Lock()
		closed := tee.closed
		tee.mu.Unlock()
		if !closed {
			return tee
		}
	}
	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: projectRoot,
		Enabled:     true,
	})
	defaultStreamTees[projectRoot] = tee
	defaultStreamTeesActive.Store(true)
	return tee
}

// DefaultStreamTeeSnapshot returns the current StreamTee snapshot for projectRoot.
func DefaultStreamTeeSnapshot(projectRoot string) StreamTeeSnapshot {
	resolvedRoot := strings.TrimSpace(projectRoot)
	if resolvedRoot != "" {
		resolvedRoot = filepath.Clean(resolvedRoot)
	}
	defaultStreamTeesMu.Lock()
	tee := defaultStreamTees[resolvedRoot]
	defaultStreamTeesMu.Unlock()
	if tee != nil {
		return tee.Snapshot()
	}
	return StreamTeeSnapshot{
		Enabled: IsStreamObserverEnabled(projectRoot),
	}
}

func snapshotDefaultStreamTees(clear bool) []*StreamTee {
	defaultStreamTeesMu.Lock()
	defer defaultStreamTeesMu.Unlock()
	tees := make([]*StreamTee, 0, len(defaultStreamTees))
	for _, tee := range defaultStreamTees {
		if tee != nil {
			tees = append(tees, tee)
		}
	}
	if clear {
		defaultStreamTees = make(map[string]*StreamTee)
		defaultStreamTeesActive.Store(false)
	}
	return tees
}

// FlushDefaultStreamTee flushes active project stream tees up to timeout.
// Returns immediately with zero allocations when no stream tee has been activated.
func FlushDefaultStreamTee(timeout time.Duration) {
	if !defaultStreamTeesActive.Load() {
		return
	}
	tees := snapshotDefaultStreamTees(false)
	if len(tees) == 0 {
		return
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	for _, tee := range tees {
		if err := tee.Flush(ctx); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

// CloseDefaultStreamTee flushes and shuts down all active default stream tees.
func CloseDefaultStreamTee() {
	if !defaultStreamTeesActive.Load() {
		return
	}
	for _, tee := range snapshotDefaultStreamTees(true) {
		if err := tee.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func appendJSONLine(buf *bytes.Buffer, line []byte) {
	if _, err := buf.Write(line); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := buf.WriteByte('\n'); err != nil {
		logging.LogSwallowedError(err)
	}
}
