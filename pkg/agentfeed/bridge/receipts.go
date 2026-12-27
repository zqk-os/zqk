package bridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/strutil"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DeliveryStatus identifies the terminal or intermediate disposition of an outbound bridge delivery.
type DeliveryStatus string

const (
	// DefaultReceiptsFileName is the canonical JSONL filename for persisted delivery receipts.
	DefaultReceiptsFileName = "delivery_receipts.jsonl"

	// DefaultReceiptStoreCapacity is the default maximum number of receipts retained in memory and on disk.
	DefaultReceiptStoreCapacity = 1024

	// MaxReceiptStoreCapacity caps configured receipt store capacity to prevent unbounded allocations.
	MaxReceiptStoreCapacity = 65536

	// DefaultMaxMetricChannels bounds the number of distinct per-channel metric buckets retained in memory.
	DefaultMaxMetricChannels = 64

	// ChannelOverflow aggregates metrics when distinct channel cardinality exceeds DefaultMaxMetricChannels.
	ChannelOverflow Channel = "other"

	// Canonical vendor-neutral delivery receipt statuses.
	DeliveryStatusSent       DeliveryStatus = "sent"
	DeliveryStatusFailed     DeliveryStatus = "failed"
	DeliveryStatusDLQ        DeliveryStatus = "dlq"
	DeliveryStatusSuppressed DeliveryStatus = "suppressed"

	maxReceiptFileBytes     = 16 * 1024 * 1024
	receiptScannerInitBytes = 64 * 1024
	receiptScannerMaxBytes  = 4 * 1024 * 1024
	maxErrorSummaryLen      = 512

	parentTraversalSegment = ".."
	nulByte                = '\x00'
	unixPathSep            = '/'
	winPathSep             = '\\'
	newlineByte            = '\n'
)

// DefaultReceiptsRelPath is the canonical project-relative path for persisted bridge delivery receipts.
var DefaultReceiptsRelPath = filepath.ToSlash(filepath.Join(
	paths.ProjectDataDir,
	paths.StateDir,
	DefaultDLQFeedSubdir,
	DefaultReceiptsFileName,
))

var (
	// ErrNilReceiptStore indicates an operation was invoked on a nil DeliveryReceiptStore.
	ErrNilReceiptStore = errfmt.Errorf("bridge receipts: store is nil")
	// ErrEmptyCorrelationKey indicates a receipt omitted its required InReplyTo correlation key.
	ErrEmptyCorrelationKey = errfmt.Errorf("bridge receipts: empty in_reply_to correlation key")
	// ErrInvalidDeliveryStatus indicates a receipt carried an unsupported DeliveryStatus value.
	ErrInvalidDeliveryStatus = errfmt.Errorf("bridge receipts: invalid delivery status")
	// ErrInvalidReceiptPath indicates a configured persistence path is malformed or attempts path traversal.
	ErrInvalidReceiptPath = errfmt.Errorf("bridge receipts: invalid persistence path")
	// ErrReceiptFileTooLarge indicates a persisted receipts file exceeded maxReceiptFileBytes.
	ErrReceiptFileTooLarge = errfmt.Errorf("bridge receipts: file exceeds maximum allowed size")
)

// Valid reports whether s is one of the canonical vendor-neutral DeliveryStatus values.
func (s DeliveryStatus) Valid() bool {
	switch s {
	case DeliveryStatusSent, DeliveryStatusFailed, DeliveryStatusDLQ, DeliveryStatusSuppressed:
		return true
	default:
		return false
	}
}

func normalizeDeliveryStatus(s DeliveryStatus) DeliveryStatus {
	return DeliveryStatus(strings.ToLower(strings.TrimSpace(string(s))))
}

// DeliveryReceipt records the correlated outcome of a single outbound bridge delivery.
type DeliveryReceipt struct {
	InReplyTo         string         `json:"in_reply_to"`
	Channel           Channel        `json:"channel"`
	Recipient         string         `json:"recipient,omitempty"`
	ExternalMessageID string         `json:"external_message_id,omitempty"`
	Status            DeliveryStatus `json:"status"`
	AttemptCount      int            `json:"attempt_count,omitempty"`
	LatencyMs         int64          `json:"latency_ms,omitempty"`
	ErrorSummary      string         `json:"error_summary,omitempty"`
	RecordedAt        time.Time      `json:"recorded_at"`
}

// RedactDeliveryReceipt returns a defensive copy of receipt with credential/secret material scrubbed.
func RedactDeliveryReceipt(receipt DeliveryReceipt) DeliveryReceipt {
	out := receipt
	out.InReplyTo = strings.TrimSpace(receipt.InReplyTo)
	out.Channel = sanitizeReceiptChannel(receipt.Channel)
	out.Recipient = RedactString(strings.TrimSpace(receipt.Recipient))
	out.ExternalMessageID = RedactString(strings.TrimSpace(receipt.ExternalMessageID))
	out.ErrorSummary = sanitizeErrorSummary(receipt.ErrorSummary)
	return out
}

func sanitizeReceiptChannel(ch Channel) Channel {
	norm := normalizeChannel(ch)
	if norm == "" {
		return ChannelGeneric
	}
	redacted := RedactString(string(norm))
	return Channel(redacted)
}

func sanitizeErrorSummary(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	redacted := RedactString(trimmed)
	if len(redacted) > maxErrorSummaryLen {
		return strutil.CutUTF8Bytes(redacted, maxErrorSummaryLen)
	}
	return redacted
}

// ChannelMetrics holds bounded per-channel delivery telemetry counters and latency aggregates.
type ChannelMetrics struct {
	Channel          Channel   `json:"channel"`
	Sent             int64     `json:"sent"`
	Failed           int64     `json:"failed"`
	DLQ              int64     `json:"dlq"`
	Suppressed       int64     `json:"suppressed"`
	Deduplicated     int64     `json:"deduplicated"`
	TotalLatencyMs   int64     `json:"total_latency_ms"`
	AvgLatencyMs     float64   `json:"avg_latency_ms"`
	MaxLatencyMs     int64     `json:"max_latency_ms"`
	LastDeliveryAt   time.Time `json:"last_delivery_at,omitempty"`
	LastErrorSummary string    `json:"last_error_summary,omitempty"`
}

// BridgeMetricsSnapshot is a deterministic, credential-redacted point-in-time view of BridgeMetrics.
type BridgeMetricsSnapshot struct {
	Channels            []ChannelMetrics `json:"channels"`
	Totals              ChannelMetrics   `json:"totals"`
	CredentialsRedacted bool             `json:"credentials_redacted"`
	CapturedAt          time.Time        `json:"captured_at"`
}

type channelMetricBucket struct {
	sent             int64
	failed           int64
	dlq              int64
	suppressed       int64
	deduplicated     int64
	latencySamples   int64
	totalLatencyMs   int64
	maxLatencyMs     int64
	lastDeliveryAt   time.Time
	lastErrorSummary string
}

// BridgeMetrics maintains mutex-guarded, bounded per-channel delivery telemetry.
type BridgeMetrics struct {
	mu          sync.RWMutex
	channels    map[Channel]*channelMetricBucket
	maxChannels int
	now         func() time.Time
}

// NewBridgeMetrics constructs a BridgeMetrics collector with default channel bounds and UTC wall clock.
func NewBridgeMetrics() *BridgeMetrics {
	return NewBridgeMetricsWithConfig(DefaultMaxMetricChannels, nil)
}

// NewBridgeMetricsWithConfig constructs a BridgeMetrics collector with explicit channel capacity and clock.
func NewBridgeMetricsWithConfig(maxChannels int, now func() time.Time) *BridgeMetrics {
	if maxChannels <= 0 {
		maxChannels = DefaultMaxMetricChannels
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &BridgeMetrics{
		channels:    make(map[Channel]*channelMetricBucket),
		maxChannels: maxChannels,
		now:         now,
	}
}

// RecordOutcome records a single delivery outcome and latency sample for channel.
func (m *BridgeMetrics) RecordOutcome(channel Channel, status DeliveryStatus, latency time.Duration) {
	m.RecordOutcomeWithError(channel, status, latency, "")
}

// RecordOutcomeWithError records a delivery outcome, latency sample, and redacted error summary for channel.
func (m *BridgeMetrics) RecordOutcomeWithError(channel Channel, status DeliveryStatus, latency time.Duration, errSummary string) {
	if m == nil {
		return
	}
	normStatus := normalizeDeliveryStatus(status)
	if !normStatus.Valid() {
		return
	}
	ch := sanitizeReceiptChannel(channel)
	latencyMs := latency.Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}
	redactedErr := sanitizeErrorSummary(errSummary)
	ts := m.now().UTC()

	concurrency.DoLocked(&m.mu, func() {

		bucket := m.bucketLocked(ch)
		switch normStatus {
		case DeliveryStatusSent:
			bucket.sent++
		case DeliveryStatusFailed:
			bucket.failed++
		case DeliveryStatusDLQ:
			bucket.dlq++
		case DeliveryStatusSuppressed:
			bucket.suppressed++
		}

		bucket.latencySamples++
		bucket.totalLatencyMs += latencyMs
		if latencyMs > bucket.maxLatencyMs {
			bucket.maxLatencyMs = latencyMs
		}
		if ts.After(bucket.lastDeliveryAt) {
			bucket.lastDeliveryAt = ts
		}
		if redactedErr != "" {
			bucket.lastErrorSummary = redactedErr
		}
	})
}

// RecordDeduplicated increments the idempotent deduplication counter for channel without double-counting outcomes.
func (m *BridgeMetrics) RecordDeduplicated(channel Channel) {
	if m == nil {
		return
	}
	ch := sanitizeReceiptChannel(channel)

	concurrency.DoLocked(&m.mu, func() {

		bucket := m.bucketLocked(ch)
		bucket.deduplicated++
	})
}

func (m *BridgeMetrics) bucketLocked(ch Channel) *channelMetricBucket {
	if m.channels == nil {
		m.channels = make(map[Channel]*channelMetricBucket)
	}
	if b, exists := m.channels[ch]; exists {
		return b
	}
	if len(m.channels) >= m.maxChannels {
		if b, exists := m.channels[ChannelOverflow]; exists {
			return b
		}
		b := &channelMetricBucket{}
		m.channels[ChannelOverflow] = b
		return b
	}
	b := &channelMetricBucket{}
	m.channels[ch] = b
	return b
}

func snapshotBucket(ch Channel, b *channelMetricBucket) ChannelMetrics {
	avg := 0.0
	if b.latencySamples > 0 {
		avg = float64(b.totalLatencyMs) / float64(b.latencySamples)
	}
	return ChannelMetrics{
		Channel:          ch,
		Sent:             b.sent,
		Failed:           b.failed,
		DLQ:              b.dlq,
		Suppressed:       b.suppressed,
		Deduplicated:     b.deduplicated,
		TotalLatencyMs:   b.totalLatencyMs,
		AvgLatencyMs:     avg,
		MaxLatencyMs:     b.maxLatencyMs,
		LastDeliveryAt:   b.lastDeliveryAt,
		LastErrorSummary: sanitizeErrorSummary(b.lastErrorSummary),
	}
}

// Snapshot returns a deterministic, lexicographically sorted, credential-redacted snapshot of all channel metrics.
func (m *BridgeMetrics) Snapshot() BridgeMetricsSnapshot {
	if m == nil {
		return BridgeMetricsSnapshot{
			Channels:            []ChannelMetrics{},
			CredentialsRedacted: true,
		}
	}

	m.mu.RLock()
	keys := make([]Channel, 0, len(m.channels))
	for ch := range m.channels {
		keys = append(keys, ch)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i] < keys[j]
	})

	channels := make([]ChannelMetrics, 0, len(keys))
	var totals ChannelMetrics
	var totalSamples int64

	for _, ch := range keys {
		b := m.channels[ch]
		cm := snapshotBucket(ch, b)
		channels = append(channels, cm)

		totals.Sent += cm.Sent
		totals.Failed += cm.Failed
		totals.DLQ += cm.DLQ
		totals.Suppressed += cm.Suppressed
		totals.Deduplicated += cm.Deduplicated
		totals.TotalLatencyMs += cm.TotalLatencyMs
		totalSamples += b.latencySamples
		if cm.MaxLatencyMs > totals.MaxLatencyMs {
			totals.MaxLatencyMs = cm.MaxLatencyMs
		}
		if cm.LastDeliveryAt.After(totals.LastDeliveryAt) {
			totals.LastDeliveryAt = cm.LastDeliveryAt
		}
	}
	capturedAt := m.now().UTC()
	m.mu.RUnlock()

	if totalSamples > 0 {
		totals.AvgLatencyMs = float64(totals.TotalLatencyMs) / float64(totalSamples)
	}

	return BridgeMetricsSnapshot{
		Channels:            channels,
		Totals:              totals,
		CredentialsRedacted: true,
		CapturedAt:          capturedAt,
	}
}

// ChannelSnapshot returns a defensive copy of the metrics bucket for a single channel.
func (m *BridgeMetrics) ChannelSnapshot(channel Channel) (ChannelMetrics, bool) {
	if m == nil {
		return ChannelMetrics{}, false
	}
	ch := sanitizeReceiptChannel(channel)
	m.mu.RLock()
	b, ok := m.channels[ch]
	if !ok {
		m.mu.RUnlock()
		return ChannelMetrics{}, false
	}
	cm := snapshotBucket(ch, b)
	m.mu.RUnlock()
	return cm, true
}

// Reset clears all recorded per-channel metric buckets.
func (m *BridgeMetrics) Reset() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.channels = make(map[Channel]*channelMetricBucket)
	m.mu.Unlock()
}

// DefaultReceiptsPath returns the canonical delivery receipts JSONL path under projectRoot.
func DefaultReceiptsPath(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return DefaultReceiptsRelPath
	}
	return filepath.Join(paths.StateDirPath(root), DefaultDLQFeedSubdir, DefaultReceiptsFileName)
}

// ResolveReceiptsPath validates an optional override path against path traversal or falls back to DefaultReceiptsPath.
func ResolveReceiptsPath(projectRoot, override string) (string, error) {
	trimmed := strings.TrimSpace(override)
	if trimmed == "" {
		return DefaultReceiptsPath(projectRoot), nil
	}
	if strings.ContainsRune(trimmed, nulByte) {
		return "", errfmt.Newf("receipts path contains NUL byte").Wrap(ErrInvalidReceiptPath)
	}
	if hasPathTraversalSegment(trimmed) {
		return "", errfmt.Newf("receipts path %q contains parent traversal segment", trimmed).Wrap(ErrInvalidReceiptPath)
	}
	root := strings.TrimSpace(projectRoot)
	if root != "" && !filepath.IsAbs(trimmed) {
		joined, err := safepath.JoinUnderRoot(root, trimmed)
		if err != nil {
			return "", errfmt.Newf("receipts path %q escapes project root", trimmed).Wrap(ErrInvalidReceiptPath)
		}
		return joined, nil
	}
	return filepath.Clean(trimmed), nil
}

func hasPathTraversalSegment(rawPath string) bool {
	parts := strings.FieldsFunc(rawPath, func(r rune) bool {
		return r == unixPathSep || r == winPathSep
	})
	for _, seg := range parts {
		if seg == parentTraversalSegment {
			return true
		}
	}
	return false
}

func validateReceiptPath(baseDir, rawPath string) (string, error) {
	trimmedPath := strings.TrimSpace(rawPath)
	if trimmedPath == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmedPath, nulByte) {
		return "", errfmt.Newf("path contains NUL byte").Wrap(ErrInvalidReceiptPath)
	}
	if hasPathTraversalSegment(trimmedPath) {
		return "", errfmt.Newf("path %q contains parent traversal segment", trimmedPath).Wrap(ErrInvalidReceiptPath)
	}

	trimmedBase := strings.TrimSpace(baseDir)
	if trimmedBase == "" {
		return filepath.Clean(trimmedPath), nil
	}
	if strings.ContainsRune(trimmedBase, nulByte) || hasPathTraversalSegment(trimmedBase) {
		return "", errfmt.Newf("base_dir %q is invalid", trimmedBase).Wrap(ErrInvalidReceiptPath)
	}

	if !filepath.IsAbs(trimmedPath) {
		safe, err := safepath.JoinUnderRoot(trimmedBase, trimmedPath)
		if err != nil {
			return "", errfmt.Newf("path %q escapes base_dir %q", trimmedPath, trimmedBase).Wrap(ErrInvalidReceiptPath)
		}
		return safe, nil
	}

	absBase, err := filepath.Abs(filepath.Clean(trimmedBase))
	if err != nil {
		return "", errfmt.Newf("resolve base_dir %q", trimmedBase).Wrap(ErrInvalidReceiptPath)
	}
	cleanTarget := filepath.Clean(trimmedPath)
	rel, err := filepath.Rel(absBase, cleanTarget)
	if err != nil {
		return "", errfmt.Newf("rel path %q against base_dir %q", trimmedPath, absBase).Wrap(ErrInvalidReceiptPath)
	}
	if rel == parentTraversalSegment || strings.HasPrefix(rel, parentTraversalSegment+string(fileutil.PathSeparator)) {
		return "", errfmt.Newf("path %q escapes base_dir %q", trimmedPath, absBase).Wrap(ErrInvalidReceiptPath)
	}
	safe, err := safepath.JoinUnderRoot(absBase, rel)
	if err != nil {
		return "", errfmt.Newf("path %q failed containment check under %q", trimmedPath, absBase).Wrap(ErrInvalidReceiptPath)
	}
	return safe, nil
}

type receiptKey struct {
	channel   Channel
	inReplyTo string
}

// DeliveryReceiptStoreConfig configures a bounded, mutex-guarded DeliveryReceiptStore.
type DeliveryReceiptStoreConfig struct {
	// Path is the optional JSONL file path for durable atomic persistence via fileutil.
	// When empty, the store operates strictly in memory.
	Path string
	// BaseDir optionally confines Path under a root directory to prevent path traversal and symlink escapes.
	BaseDir string
	// Capacity bounds the maximum number of receipts retained in memory and persisted on disk.
	// Defaults to DefaultReceiptStoreCapacity when <= 0, capped at MaxReceiptStoreCapacity.
	Capacity int
	// Metrics optionally binds a shared BridgeMetrics collector. When nil, an isolated BridgeMetrics is created.
	Metrics *BridgeMetrics
	// Now optionally overrides the wall clock for deterministic timestamps.
	Now func() time.Time
}

// DeliveryReceiptStore maintains a mutex-guarded, bounded-capacity, idempotently correlated
// outbound delivery receipt index with optional atomic JSONL persistence.
type DeliveryReceiptStore struct {
	mu           sync.RWMutex
	path         string
	capacity     int
	byKey        map[receiptKey]DeliveryReceipt
	order        []receiptKey
	corruptLines int64
	evictedCount int64
	metrics      *BridgeMetrics
	now          func() time.Time
}

// NewDeliveryReceiptStore constructs a DeliveryReceiptStore, validating persistence path safety
// and loading any existing JSONL receipts while safely skipping corrupt lines.
func NewDeliveryReceiptStore(cfg DeliveryReceiptStoreConfig) (*DeliveryReceiptStore, error) {
	cleanPath, err := validateReceiptPath(cfg.BaseDir, cfg.Path)
	if err != nil {
		return nil, err
	}

	capacity := cfg.Capacity
	if capacity <= 0 {
		capacity = DefaultReceiptStoreCapacity
	}
	if capacity > MaxReceiptStoreCapacity {
		capacity = MaxReceiptStoreCapacity
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewBridgeMetricsWithConfig(DefaultMaxMetricChannels, nowFn)
	}

	store := &DeliveryReceiptStore{
		path:     cleanPath,
		capacity: capacity,
		byKey:    make(map[receiptKey]DeliveryReceipt, capacity),
		order:    make([]receiptKey, 0, capacity),
		metrics:  metrics,
		now:      nowFn,
	}

	if cleanPath != "" && fileutil.Exists(cleanPath) {
		if loadErr := store.loadFromDisk(); loadErr != nil {
			return nil, loadErr
		}
	}

	return store, nil
}

// Record stores receipt keyed by (Channel, InReplyTo).
// It fails closed on nil store, empty InReplyTo correlation key, or invalid DeliveryStatus.
// Repeat deliveries for an already-recorded (Channel, InReplyTo) key are idempotently deduplicated:
// Record returns (false, nil), increments BridgeMetrics.Deduplicated, and does not double-count outcomes.
func (s *DeliveryReceiptStore) Record(receipt DeliveryReceipt) (bool, error) {
	if s == nil {
		return false, ErrNilReceiptStore
	}

	inReplyTo := strings.TrimSpace(receipt.InReplyTo)
	if inReplyTo == "" {
		return false, ErrEmptyCorrelationKey
	}

	status := normalizeDeliveryStatus(receipt.Status)
	if !status.Valid() {
		return false, errfmt.Newf("unsupported status %q", receipt.Status).Wrap(ErrInvalidDeliveryStatus)
	}

	clean := RedactDeliveryReceipt(receipt)
	clean.InReplyTo = inReplyTo
	clean.Status = status
	if clean.AttemptCount < 0 {
		clean.AttemptCount = 0
	}
	if clean.LatencyMs < 0 {
		clean.LatencyMs = 0
	}
	if clean.RecordedAt.IsZero() {
		clean.RecordedAt = s.now().UTC()
	} else {
		clean.RecordedAt = clean.RecordedAt.UTC()
	}

	key := receiptKey{
		channel:   clean.Channel,
		inReplyTo: clean.InReplyTo,
	}

	s.mu.Lock()
	if _, exists := s.byKey[key]; exists {
		metrics := s.metrics
		s.mu.Unlock()
		if metrics != nil {
			metrics.RecordDeduplicated(clean.Channel)
		}
		return false, nil
	}

	var (
		hadEvicted bool
		evictedKey receiptKey
		evictedVal DeliveryReceipt
	)
	if len(s.order) >= s.capacity {
		hadEvicted = true
		evictedKey = s.order[0]
		evictedVal = s.byKey[evictedKey]
		delete(s.byKey, evictedKey)
		copy(s.order, s.order[1:])
		s.order[len(s.order)-1] = key
	} else {
		s.order = append(s.order, key)
	}
	s.byKey[key] = clean

	if s.path != "" {
		if err := s.persistLocked(); err != nil {
			// Roll back in-memory mutation so state remains consistent with disk.
			delete(s.byKey, key)
			if hadEvicted {
				copy(s.order[1:], s.order[:len(s.order)-1])
				s.order[0] = evictedKey
				s.byKey[evictedKey] = evictedVal
			} else {
				s.order = s.order[:len(s.order)-1]
			}
			s.mu.Unlock()
			return false, err
		}
	}

	if hadEvicted {
		s.evictedCount++
	}
	metrics := s.metrics
	s.mu.Unlock()

	if metrics != nil {
		metrics.RecordOutcomeWithError(
			clean.Channel,
			clean.Status,
			time.Duration(clean.LatencyMs)*time.Millisecond,
			clean.ErrorSummary,
		)
	}
	return true, nil
}

// Lookup returns a defensive copy of the receipt correlated to (channel, inReplyTo).
func (s *DeliveryReceiptStore) Lookup(channel Channel, inReplyTo string) (DeliveryReceipt, bool) {
	if s == nil {
		return DeliveryReceipt{}, false
	}
	trimmedID := strings.TrimSpace(inReplyTo)
	if trimmedID == "" {
		return DeliveryReceipt{}, false
	}
	key := receiptKey{
		channel:   sanitizeReceiptChannel(channel),
		inReplyTo: trimmedID,
	}

	s.mu.RLock()
	rec, ok := s.byKey[key]
	s.mu.RUnlock()
	if !ok {
		return DeliveryReceipt{}, false
	}
	return rec, true
}

// Recent returns up to limit most recent retained receipts in chronological order as a defensive copy.
// When limit <= 0 or exceeds retained count, all retained receipts are returned.
func (s *DeliveryReceiptStore) Recent(limit int) []DeliveryReceipt {
	if s == nil {
		return []DeliveryReceipt{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	total := len(s.order)
	if total == 0 {
		return []DeliveryReceipt{}
	}
	n := total
	if limit > 0 && limit < n {
		n = limit
	}
	start := total - n
	out := make([]DeliveryReceipt, n)
	for i := 0; i < n; i++ {
		out[i] = s.byKey[s.order[start+i]]
	}
	return out
}

// Count returns the number of receipts currently retained in the bounded store.
func (s *DeliveryReceiptStore) Count() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := len(s.order)
	s.mu.RUnlock()
	return n
}

// Capacity returns the configured maximum number of receipts retained by the store.
func (s *DeliveryReceiptStore) Capacity() int {
	if s == nil {
		return 0
	}
	return s.capacity
}

// CorruptLines returns the number of malformed JSONL lines skipped during persistence load.
func (s *DeliveryReceiptStore) CorruptLines() int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := s.corruptLines
	s.mu.RUnlock()
	return n
}

// EvictedCount returns the number of oldest receipts evicted due to bounded capacity enforcement.
func (s *DeliveryReceiptStore) EvictedCount() int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := s.evictedCount
	s.mu.RUnlock()
	return n
}

// Path returns the configured JSONL persistence path, or empty when running in memory only.
func (s *DeliveryReceiptStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Metrics returns the BridgeMetrics collector bound to this store.
func (s *DeliveryReceiptStore) Metrics() *BridgeMetrics {
	if s == nil {
		return nil
	}
	return s.metrics
}

func (s *DeliveryReceiptStore) loadFromDisk() error {
	f, err := fileutil.Open(s.path)
	if err != nil {
		return errfmt.Newf("open receipts store %q", s.path).Wrap(err)
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxReceiptFileBytes+1))
	if err != nil {
		return errfmt.Newf("read receipts store %q", s.path).Wrap(err)
	}
	if len(raw) > maxReceiptFileBytes {
		return errfmt.Newf("receipts file %q exceeds %d bytes", s.path, maxReceiptFileBytes).Wrap(ErrReceiptFileTooLarge)
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, receiptScannerInitBytes), receiptScannerMaxBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec DeliveryReceipt
		if uerr := json.Unmarshal([]byte(line), &rec); uerr != nil {
			s.corruptLines++
			continue
		}
		inReplyTo := strings.TrimSpace(rec.InReplyTo)
		status := normalizeDeliveryStatus(rec.Status)
		if inReplyTo == "" || !status.Valid() {
			s.corruptLines++
			continue
		}
		clean := RedactDeliveryReceipt(rec)
		clean.InReplyTo = inReplyTo
		clean.Status = status
		if clean.AttemptCount < 0 {
			clean.AttemptCount = 0
		}
		if clean.LatencyMs < 0 {
			clean.LatencyMs = 0
		}

		key := receiptKey{
			channel:   clean.Channel,
			inReplyTo: clean.InReplyTo,
		}
		if _, exists := s.byKey[key]; exists {
			continue
		}
		if len(s.order) >= s.capacity {
			evicted := s.order[0]
			delete(s.byKey, evicted)
			copy(s.order, s.order[1:])
			s.order[len(s.order)-1] = key
			s.evictedCount++
		} else {
			s.order = append(s.order, key)
		}
		s.byKey[key] = clean
	}
	if err := scanner.Err(); err != nil {
		return errfmt.Newf("scan receipts store %q", s.path).Wrap(err)
	}
	return nil
}

func (s *DeliveryReceiptStore) persistLocked() error {
	if err := fileutil.EnsureDir(filepath.Dir(s.path)); err != nil {
		return errfmt.Newf("ensure receipts directory").Wrap(err)
	}

	var buf bytes.Buffer
	for _, key := range s.order {
		rec := s.byKey[key]
		line, err := json.Marshal(rec)
		if err != nil {
			return errfmt.Newf("marshal delivery receipt").Wrap(err)
		}
		if _, writeErr := buf.Write(line); writeErr != nil {
			return errfmt.Newf("buffer delivery receipt").Wrap(writeErr)
		}
		if writeErr := buf.WriteByte(newlineByte); writeErr != nil {
			return errfmt.Newf("buffer delivery receipt newline").Wrap(writeErr)
		}
	}

	if err := fileutil.WriteDurableSecureFile(s.path, buf.Bytes()); err != nil {
		return errfmt.Newf("atomic write delivery receipts").Wrap(err)
	}
	return nil
}
