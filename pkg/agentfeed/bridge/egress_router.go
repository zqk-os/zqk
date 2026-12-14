package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultEgressMaxRetries is the default number of retry attempts after an initial send failure.
	DefaultEgressMaxRetries = 3
	// DefaultEgressInitialBackoff is the initial exponential retry backoff duration.
	DefaultEgressInitialBackoff = 50 * time.Millisecond
	// DefaultEgressMaxBackoff caps exponential retry backoff duration.
	DefaultEgressMaxBackoff = 2 * time.Second

	egressBackoffMultiplier = 2
	egressFanOutWorkerName  = "egress_fanout"
	egressFanOutPurpose     = "dispatch egress message to channel"
	egressBatchWorkerName   = "egress_batch"
	egressBatchPurpose      = "dispatch egress batch item"
)

// EgressRouterConfig configures retry bounds, dead-letter persistence, and registry binding.
type EgressRouterConfig struct {
	// MaxRetries is the number of retry attempts after the initial attempt.
	// When 0 (and DisableRetries is false), DefaultEgressMaxRetries is used.
	MaxRetries int
	// DisableRetries forces a single attempt with zero retries.
	DisableRetries bool
	// InitialBackoff is the delay before the first retry. Defaults to DefaultEgressInitialBackoff.
	InitialBackoff time.Duration
	// MaxBackoff caps exponential backoff. Defaults to DefaultEgressMaxBackoff.
	MaxBackoff time.Duration
	// DLQPath is the optional atomic JSONL file path where deliveries exhausting retry budget are persisted.
	DLQPath string
	// Registry overrides the default package-level egress registry when non-nil.
	Registry *EgressRegistry
	// Now overrides the wall clock for deterministic timestamps when non-nil.
	Now func() time.Time
}

// EgressMetrics exposes deterministic, race-free delivery telemetry counters.
type EgressMetrics struct {
	Sent                  int64 `json:"sent"`
	Retried               int64 `json:"retried"`
	DeadLettered          int64 `json:"dead_lettered"`
	DroppedUnknownChannel int64 `json:"dropped_unknown_channel"`
}

// DeadLetterEntry represents one JSONL record persisted after retry budget exhaustion.
type DeadLetterEntry struct {
	DeadLetteredAt time.Time     `json:"dead_lettered_at"`
	Channel        Channel       `json:"channel"`
	Attempts       int           `json:"attempts"`
	Error          string        `json:"error"`
	Message        EgressMessage `json:"message"`
}

// EgressRouter dispatches outbound EgressMessages to registered EgressAdapters
// with bounded exponential backoff retry and atomic JSONL dead-letter persistence.
type EgressRouter struct {
	registry       *EgressRegistry
	maxRetries     int
	initialBackoff time.Duration
	maxBackoff     time.Duration
	dlqPath        string
	now            func() time.Time

	dlqMu sync.Mutex

	sent                  atomic.Int64
	retried               atomic.Int64
	deadLettered          atomic.Int64
	droppedUnknownChannel atomic.Int64
}

// NewEgressRouter constructs an EgressRouter with bounded defaults applied.
func NewEgressRouter(cfg EgressRouterConfig) *EgressRouter {
	reg := cfg.Registry
	if reg == nil {
		reg = defaultEgressRegistry
	}

	maxRetries := cfg.MaxRetries
	if cfg.DisableRetries {
		maxRetries = 0
	} else if maxRetries <= 0 {
		maxRetries = DefaultEgressMaxRetries
	}

	initialBackoff := cfg.InitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = DefaultEgressInitialBackoff
	}

	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = DefaultEgressMaxBackoff
	}
	if maxBackoff < initialBackoff {
		maxBackoff = initialBackoff
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &EgressRouter{
		registry:       reg,
		maxRetries:     maxRetries,
		initialBackoff: initialBackoff,
		maxBackoff:     maxBackoff,
		dlqPath:        strings.TrimSpace(cfg.DLQPath),
		now:            nowFn,
	}
}

// Metrics returns a consistent snapshot of router delivery telemetry counters.
func (r *EgressRouter) Metrics() EgressMetrics {
	return EgressMetrics{
		Sent:                  r.sent.Load(),
		Retried:               r.retried.Load(),
		DeadLettered:          r.deadLettered.Load(),
		DroppedUnknownChannel: r.droppedUnknownChannel.Load(),
	}
}

// ListChannels returns a sorted snapshot of registered outbound bridge channels.
func (r *EgressRouter) ListChannels() []Channel {
	if r == nil || r.registry == nil {
		return nil
	}
	return r.registry.ListChannels()
}

// DLQPath returns the configured dead-letter queue JSONL path, or empty if disabled.
func (r *EgressRouter) DLQPath() string {
	if r == nil {
		return ""
	}
	return r.dlqPath
}

// ReadDLQ reads all persisted dead-letter entries in chronological order.
// Returns an empty slice without error when DLQPath is unconfigured or does not exist yet.
func (r *EgressRouter) ReadDLQ() ([]DeadLetterEntry, error) {
	if r == nil || r.dlqPath == "" {
		return []DeadLetterEntry{}, nil
	}
	r.dlqMu.Lock()
	defer r.dlqMu.Unlock()

	if !fileutil.Exists(r.dlqPath) {
		return []DeadLetterEntry{}, nil
	}
	raw, err := fileutil.ReadFile(r.dlqPath)
	if err != nil {
		return nil, errfmt.Newf("read dead-letter queue").Wrap(err)
	}
	lines := strings.Split(string(raw), "\n")
	entries := make([]DeadLetterEntry, 0, len(lines))
	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		var entry DeadLetterEntry
		if uerr := json.Unmarshal([]byte(line), &entry); uerr != nil {
			return nil, errfmt.Newf("decode dead-letter entry line %d", i+1).Wrap(uerr)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// Dispatch delivers msg to its target channel with bounded exponential retry.
// Unknown channels fail closed and increment DroppedUnknownChannel.
// Context cancellation aborts immediately without dead-lettering.
// Exhausting the retry budget persists the failed delivery to DLQPath (when configured)
// and increments DeadLettered.
func (r *EgressRouter) Dispatch(ctx context.Context, msg EgressMessage) error {
	if ctx == nil {
		ctx = context.Background()
	}

	ch := normalizeChannel(msg.Channel)
	if ch == "" {
		r.droppedUnknownChannel.Add(1)
		return errfmt.Errorf("egress dispatch: missing channel")
	}
	msg.Channel = ch
	if msg.Timestamp.IsZero() {
		msg.Timestamp = r.now().UTC()
	}

	adapter, err := r.registry.Lookup(ch)
	if err != nil {
		r.droppedUnknownChannel.Add(1)
		return err
	}

	var lastErr error
	totalAttempts := r.maxRetries + 1
	for attempt := 0; attempt < totalAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := adapter.Send(ctx, msg); err == nil {
			r.sent.Add(1)
			return nil
		} else {
			lastErr = err
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if attempt < r.maxRetries {
			r.retried.Add(1)
			delay := r.backoffForAttempt(attempt)
			if err := sleepWithContext(ctx, delay); err != nil {
				return err
			}
		}
	}

	dlqErr := r.persistDeadLetter(DeadLetterEntry{
		DeadLetteredAt: r.now().UTC(),
		Channel:        ch,
		Attempts:       totalAttempts,
		Error:          lastErr.Error(),
		Message:        msg,
	})
	r.deadLettered.Add(1)
	if dlqErr != nil {
		return errfmt.Newf("egress dispatch failed after %d attempts (dlq persist error: %v)", totalAttempts, dlqErr).Wrap(lastErr)
	}
	return errfmt.Newf("egress dispatch to channel %q failed after %d attempts", ch, totalAttempts).Wrap(lastErr)
}

// FanOut dispatches msg concurrently across all unique target channels and returns
// a map from normalized channel to its delivery result (nil on success).
func (r *EgressRouter) FanOut(ctx context.Context, msg EgressMessage, channels []Channel) map[Channel]error {
	results := make(map[Channel]error, len(channels))
	if len(channels) == 0 {
		return results
	}

	seen := make(map[Channel]struct{}, len(channels))
	unique := make([]Channel, 0, len(channels))
	for _, raw := range channels {
		ch := normalizeChannel(raw)
		if _, dup := seen[ch]; dup {
			continue
		}
		seen[ch] = struct{}{}
		unique = append(unique, ch)
	}

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for _, ch := range unique {
		targetCh := ch
		goroutinelabels.NewGoroutine(egressFanOutWorkerName, egressFanOutPurpose).
			WithWaitGroup(&wg).
			StartSimple(func() {
				cloned := cloneEgressMessage(msg)
				cloned.Channel = targetCh
				err := r.Dispatch(ctx, cloned)
				mu.Lock()
				results[targetCh] = err
				mu.Unlock()
			})
	}
	wg.Wait()
	return results
}

// DispatchBatch dispatches each message in msgs concurrently and returns a slice of errors
// aligned by index with msgs.
func (r *EgressRouter) DispatchBatch(ctx context.Context, msgs []EgressMessage) []error {
	errs := make([]error, len(msgs))
	if len(msgs) == 0 {
		return errs
	}
	var wg sync.WaitGroup
	for i := range msgs {
		idx := i
		msg := cloneEgressMessage(msgs[idx])
		goroutinelabels.NewGoroutine(egressBatchWorkerName, egressBatchPurpose).
			WithWaitGroup(&wg).
			StartSimple(func() {
				errs[idx] = r.Dispatch(ctx, msg)
			})
	}
	wg.Wait()
	return errs
}

func (r *EgressRouter) backoffForAttempt(attempt int) time.Duration {
	delay := r.initialBackoff
	for i := 0; i < attempt; i++ {
		if delay >= r.maxBackoff {
			return r.maxBackoff
		}
		if delay > r.maxBackoff/egressBackoffMultiplier {
			return r.maxBackoff
		}
		delay *= egressBackoffMultiplier
	}
	if delay > r.maxBackoff {
		return r.maxBackoff
	}
	return delay
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *EgressRouter) persistDeadLetter(entry DeadLetterEntry) error {
	if r.dlqPath == "" {
		return nil
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return errfmt.Newf("marshal dead-letter entry").Wrap(err)
	}
	line = append(line, '\n')

	r.dlqMu.Lock()
	defer r.dlqMu.Unlock()

	if err := fileutil.EnsureDir(filepath.Dir(r.dlqPath)); err != nil {
		return errfmt.Newf("ensure dead-letter directory").Wrap(err)
	}

	var existing []byte
	if fileutil.Exists(r.dlqPath) {
		data, readErr := fileutil.ReadFile(r.dlqPath)
		if readErr != nil {
			return errfmt.Newf("read existing dead-letter queue").Wrap(readErr)
		}
		existing = data
		if len(existing) > 0 && existing[len(existing)-1] != '\n' {
			existing = append(existing, '\n')
		}
	}

	var buf bytes.Buffer
	if len(existing) > 0 {
		_, _ = buf.Write(existing)
	}
	_, _ = buf.Write(line)

	if err := fileutil.WriteDurableSecureFile(r.dlqPath, buf.Bytes()); err != nil {
		return errfmt.Newf("atomic write dead-letter queue").Wrap(err)
	}
	return nil
}

func cloneEgressMessage(msg EgressMessage) EgressMessage {
	if msg.Metadata == nil {
		return msg
	}
	copied := make(map[string]string, len(msg.Metadata))
	for k, v := range msg.Metadata {
		copied[k] = v
	}
	msg.Metadata = copied
	return msg
}
