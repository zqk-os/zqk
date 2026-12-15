package bridge

import (
	"container/list"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// DefaultThreadStoreMaxEntries is the default LRU capacity of BoundedThreadStore.
	DefaultThreadStoreMaxEntries = 4096
	// DefaultThreadStoreTTL is the default inactivity/lifetime TTL for thread correlation records.
	DefaultThreadStoreTTL = 24 * time.Hour
	// MaxThreadIDLength caps channel, external thread, feed thread, and sender identifiers.
	MaxThreadIDLength = 256
	// MaxSMSCorrelationTokenIDLen caps the short thread identifier embedded inside [#t:<id>].
	MaxSMSCorrelationTokenIDLen = 32

	threadCompositeKeySep    = "\x00"
	feedThreadIDPrefix       = "thr-"
	feedThreadRandomBytes    = 8
	feedThreadFallbackHexLen = 16
	feedThreadSeqBase        = 10
	smsTokenPrefix           = "[#t:"
	smsTokenSuffix           = "]"
	asciiDELRune             = 0x7f
	minASCIIPrintable        = 0x20
	zeroCount                = 0

	errMsgNilThreadStore        = "bridge threading: nil thread store"
	errMsgInvalidConfig         = "bridge threading: invalid store configuration"
	errMsgBlankIdentifier       = "bridge threading: blank identifier"
	errMsgOversizedIdentifier   = "bridge threading: identifier exceeds maximum length"
	errMsgControlCharIdentifier = "bridge threading: identifier contains prohibited control character"
	errMsgCrossChannelMismatch  = "bridge threading: cross-channel thread access denied"
	errMsgThreadExpired         = "bridge threading: thread correlation record expired"
	errFmtInvalidMaxEntries     = "max_entries must be >= 0, got %d"
	errFmtInvalidTTL            = "ttl must be >= 0, got %s"
	errFmtFieldIdentifier       = "field=%s"
	errFmtFieldIdentifierLen    = "field=%s len=%d max=%d"
	errFmtCrossChannelDenied    = "feed_thread_id=%q expected_channel=%q"
	errFmtExpiredThread         = "feed_thread_id=%q"
	fieldNameChannel            = "channel"
	fieldNameExternalThreadID   = "external_thread_id"
	fieldNameExternalChannelID  = "external_channel_id"
	fieldNameSenderID           = "sender_id"
	fieldNameFeedThreadID       = "feed_thread_id"
	fieldNameExpectedChannel    = "expected_channel"
	secretKeyFragmentSecret     = "secret"
	secretKeyFragmentPassword   = "password"
	secretKeyFragmentAuthHeader = "authorization"
	secretKeyFragmentAPIKey     = "api_key"
	secretKeyFragmentAPIKeyFlat = "apikey"
	secretKeyFragmentAuthToken  = "auth_token"
	secretKeyFragmentAccessTok  = "access_token"
	secretKeyFragmentRefreshTok = "refresh_token"
	secretKeyFragmentPrivateKey = "private_key"
	secretKeyFragmentBearer     = "bearer"
	secretKeyFragmentCredential = "credential"
	secretKeyFragmentSigningKey = "signing_key"
)

var (
	// ErrNilThreadStore indicates an operation was invoked on a nil BoundedThreadStore.
	ErrNilThreadStore = errfmt.Errorf(errMsgNilThreadStore)
	// ErrInvalidThreadStoreConfig indicates BoundedThreadStore was configured with negative bounds.
	ErrInvalidThreadStoreConfig = errfmt.Errorf(errMsgInvalidConfig)
	// ErrBlankThreadIdentifier indicates a required channel or thread identifier was empty.
	ErrBlankThreadIdentifier = errfmt.Errorf(errMsgBlankIdentifier)
	// ErrOversizedThreadIdentifier indicates an identifier exceeded MaxThreadIDLength bytes.
	ErrOversizedThreadIdentifier = errfmt.Errorf(errMsgOversizedIdentifier)
	// ErrControlCharIdentifier indicates an identifier contained a NUL or control character.
	ErrControlCharIdentifier = errfmt.Errorf(errMsgControlCharIdentifier)
	// ErrCrossChannelMismatch indicates a feed thread lookup requested a different channel than the owner.
	ErrCrossChannelMismatch = errfmt.Errorf(errMsgCrossChannelMismatch)
	// ErrThreadExpired indicates the requested thread correlation record has passed its TTL.
	ErrThreadExpired = errfmt.Errorf(errMsgThreadExpired)

	sensitiveMetadataFragments = []string{
		secretKeyFragmentSecret,
		secretKeyFragmentPassword,
		secretKeyFragmentAuthHeader,
		secretKeyFragmentAPIKey,
		secretKeyFragmentAPIKeyFlat,
		secretKeyFragmentAuthToken,
		secretKeyFragmentAccessTok,
		secretKeyFragmentRefreshTok,
		secretKeyFragmentPrivateKey,
		secretKeyFragmentBearer,
		secretKeyFragmentCredential,
		secretKeyFragmentSigningKey,
	}
)

// ThreadContext carries vendor-neutral bidirectional reply correlation context
// between an external messaging surface and an internal agent_feed thread.
type ThreadContext struct {
	Channel           string            `json:"channel"`
	ExternalThreadID  string            `json:"external_thread_id"`
	ExternalChannelID string            `json:"external_channel_id,omitempty"`
	FeedThreadID      string            `json:"feed_thread_id"`
	SenderID          string            `json:"sender_id,omitempty"`
	ReplyMetadata     map[string]string `json:"reply_metadata,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	ExpiresAt         time.Time         `json:"expires_at"`
}

// ThreadRecord is the stored correlation record returned by ThreadStore operations.
type ThreadRecord = ThreadContext

// Clone returns a deep copy of ThreadContext with defensively cloned ReplyMetadata.
func (tc ThreadContext) Clone() ThreadContext {
	if tc.ReplyMetadata == nil {
		return tc
	}
	copied := make(map[string]string, len(tc.ReplyMetadata))
	for k, v := range tc.ReplyMetadata {
		copied[k] = v
	}
	tc.ReplyMetadata = copied
	return tc
}

// ThreadStoreStats exposes deterministic counters for bounded LRU/TTL observability.
type ThreadStoreStats struct {
	ActiveEntries int   `json:"active_entries"`
	MaxEntries    int   `json:"max_entries"`
	Evictions     int64 `json:"evictions"`
	Expirations   int64 `json:"expirations"`
	Lookups       int64 `json:"lookups"`
	Hits          int64 `json:"hits"`
}

// ThreadStoreConfig configures BoundedThreadStore capacity, TTL, and clock injection.
type ThreadStoreConfig struct {
	// MaxEntries bounds active entries via deterministic LRU eviction. Zero uses DefaultThreadStoreMaxEntries.
	MaxEntries int
	// TTL sets record lifetime from creation or refresh. Zero uses DefaultThreadStoreTTL.
	TTL time.Duration
	// Clock overrides the wall clock when non-nil for deterministic testing.
	Clock func() time.Time
}

// ThreadStore defines the vendor-neutral thread correlation contract.
type ThreadStore interface {
	ResolveOrCreate(channel, externalThreadID, externalChannelID, senderID string, metadata map[string]string) (ThreadRecord, bool, error)
	LookupByFeedThread(feedThreadID, expectedChannel string) (ThreadRecord, bool, error)
	LookupByExternal(channel, externalThreadID string) (ThreadRecord, bool)
	PruneExpired() int
	Stats() ThreadStoreStats
}

type threadEntry struct {
	extKey string
	record ThreadRecord
}

// BoundedThreadStore is a concurrency-safe, bounded LRU/TTL in-memory ThreadStore
// enforcing strict cross-channel isolation.
type BoundedThreadStore struct {
	mu          sync.RWMutex
	maxEntries  int
	ttl         time.Duration
	clock       func() time.Time
	lru         *list.List
	byExternal  map[string]*list.Element
	byFeed      map[string]*list.Element
	evictions   int64
	expirations int64
	lookups     int64
	hits        int64
	seq         uint64
}

// NewBoundedThreadStore constructs a validated BoundedThreadStore with fail-closed bounds.
func NewBoundedThreadStore(cfg ThreadStoreConfig) (*BoundedThreadStore, error) {
	if cfg.MaxEntries < zeroCount {
		return nil, errfmt.Newf(errFmtInvalidMaxEntries, cfg.MaxEntries).Wrap(ErrInvalidThreadStoreConfig)
	}
	if cfg.TTL < zeroCount {
		return nil, errfmt.Newf(errFmtInvalidTTL, cfg.TTL).Wrap(ErrInvalidThreadStoreConfig)
	}

	maxEntries := cfg.MaxEntries
	if maxEntries == zeroCount {
		maxEntries = DefaultThreadStoreMaxEntries
	}
	ttl := cfg.TTL
	if ttl == zeroCount {
		ttl = DefaultThreadStoreTTL
	}
	clockFn := cfg.Clock
	if clockFn == nil {
		clockFn = func() time.Time { return time.Now().UTC() }
	}

	return &BoundedThreadStore{
		maxEntries: maxEntries,
		ttl:        ttl,
		clock:      clockFn,
		lru:        list.New(),
		byExternal: make(map[string]*list.Element),
		byFeed:     make(map[string]*list.Element),
	}, nil
}

// ResolveOrCreate looks up an active thread by (channel, externalThreadID) or creates a new one.
// It fails closed on blank, oversized, or control-character identifiers and enforces cross-channel isolation.
func (s *BoundedThreadStore) ResolveOrCreate(
	channel, externalThreadID, externalChannelID, senderID string,
	metadata map[string]string,
) (ThreadRecord, bool, error) {
	if s == nil {
		return ThreadRecord{}, false, ErrNilThreadStore
	}

	normCh, normExtThread, extKey, err := validateExternalPair(channel, externalThreadID)
	if err != nil {
		return ThreadRecord{}, false, err
	}
	normExtChannel, err := validateOptionalIdentifier(externalChannelID, fieldNameExternalChannelID)
	if err != nil {
		return ThreadRecord{}, false, err
	}
	normSender, err := validateOptionalIdentifier(senderID, fieldNameSenderID)
	if err != nil {
		return ThreadRecord{}, false, err
	}

	cleanMeta := sanitizeReplyMetadata(metadata)

	var (
		result  ThreadRecord
		created bool
	)
	s.withWriteLock(func(now time.Time) {
		if elem, exists := s.byExternal[extKey]; exists {
			entry := elem.Value.(*threadEntry)
			if s.isExpiredAt(entry, now) {
				s.expireElementLocked(elem)
			} else {
				s.refreshEntryLocked(entry, normExtChannel, normSender, cleanMeta, now)
				s.lru.MoveToFront(elem)
				result = entry.record.Clone()
				return
			}
		}

		s.ensureCapacityLocked(now)
		feedID := s.mintFeedThreadIDLocked(extKey, now)
		rec := ThreadRecord{
			Channel:           normCh,
			ExternalThreadID:  normExtThread,
			ExternalChannelID: normExtChannel,
			FeedThreadID:      feedID,
			SenderID:          normSender,
			ReplyMetadata:     cleanMeta,
			CreatedAt:         now,
			UpdatedAt:         now,
			ExpiresAt:         now.Add(s.ttl),
		}
		elem := s.lru.PushFront(&threadEntry{extKey: extKey, record: rec})
		s.byExternal[extKey] = elem
		s.byFeed[feedID] = elem
		result = rec.Clone()
		created = true
	})
	return result, created, nil
}

// LookupByFeedThread resolves a ThreadRecord by its canonical feedThreadID while enforcing
// strict cross-channel isolation against expectedChannel and auto-evicting expired entries.
func (s *BoundedThreadStore) LookupByFeedThread(feedThreadID, expectedChannel string) (ThreadRecord, bool, error) {
	if s == nil {
		return ThreadRecord{}, false, ErrNilThreadStore
	}

	normFeedID, err := validateRequiredIdentifier(feedThreadID, fieldNameFeedThreadID)
	if err != nil {
		return ThreadRecord{}, false, err
	}
	normExpectedCh, err := validateChannelIdentifier(expectedChannel, fieldNameExpectedChannel)
	if err != nil {
		return ThreadRecord{}, false, err
	}

	var (
		result    ThreadRecord
		ok        bool
		lookupErr error
	)
	s.withWriteLock(func(now time.Time) {
		elem, found, expired := s.lookupActiveLocked(s.byFeed, normFeedID, now)
		if expired {
			lookupErr = errfmt.Newf(errFmtExpiredThread, normFeedID).Wrap(ErrThreadExpired)
			return
		}
		if !found {
			return
		}
		if elem.Value.(*threadEntry).record.Channel != normExpectedCh {
			lookupErr = errfmt.Newf(errFmtCrossChannelDenied, normFeedID, normExpectedCh).Wrap(ErrCrossChannelMismatch)
			return
		}
		result = s.touchHitLocked(elem)
		ok = true
	})
	return result, ok, lookupErr
}

// LookupByExternal resolves an active ThreadRecord by (channel, externalThreadID).
// Invalid or expired lookups fail closed and return (ThreadRecord{}, false).
func (s *BoundedThreadStore) LookupByExternal(channel, externalThreadID string) (ThreadRecord, bool) {
	if s == nil {
		return ThreadRecord{}, false
	}

	_, _, extKey, err := validateExternalPair(channel, externalThreadID)
	if err != nil {
		return ThreadRecord{}, false
	}

	var (
		result ThreadRecord
		ok     bool
	)
	s.withWriteLock(func(now time.Time) {
		elem, found, expired := s.lookupActiveLocked(s.byExternal, extKey, now)
		if !found || expired {
			return
		}
		result = s.touchHitLocked(elem)
		ok = true
	})
	return result, ok
}

// PruneExpired removes all expired entries from the store and returns the number pruned.
func (s *BoundedThreadStore) PruneExpired() int {
	if s == nil {
		return zeroCount
	}

	pruned := zeroCount
	s.withWriteLock(func(now time.Time) {
		for elem := s.lru.Back(); elem != nil; {
			prev := elem.Prev()
			if s.isExpiredAt(elem.Value.(*threadEntry), now) {
				s.expireElementLocked(elem)
				pruned++
			}
			elem = prev
		}
	})
	return pruned
}

// Stats returns a point-in-time snapshot of BoundedThreadStore metrics.
func (s *BoundedThreadStore) Stats() ThreadStoreStats {
	if s == nil {
		return ThreadStoreStats{}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return ThreadStoreStats{
		ActiveEntries: s.lru.Len(),
		MaxEntries:    s.maxEntries,
		Evictions:     s.evictions,
		Expirations:   s.expirations,
		Lookups:       s.lookups,
		Hits:          s.hits,
	}
}

// FormatSMSCorrelationToken formats a bounded, safe ASCII correlation token "[#t:<id>]"
// for SMS reply threading. Returns an empty string if feedThreadID is blank, oversized,
// or contains characters outside [A-Za-z0-9_-].
func FormatSMSCorrelationToken(feedThreadID string) string {
	trimmed := strings.TrimSpace(feedThreadID)
	if !isValidSMSTokenID(trimmed) {
		return ""
	}
	return smsTokenPrefix + trimmed + smsTokenSuffix
}

// ParseSMSCorrelationToken extracts the first valid bounded "[#t:<id>]" correlation token
// from an SMS body using linear scanning without regular expressions.
func ParseSMSCorrelationToken(body string) (string, bool) {
	remaining := body
	for len(remaining) > zeroCount {
		start := strings.Index(remaining, smsTokenPrefix)
		if start < zeroCount {
			return "", false
		}
		afterPrefix := remaining[start+len(smsTokenPrefix):]
		end := strings.Index(afterPrefix, smsTokenSuffix)
		if end < zeroCount {
			return "", false
		}
		candidate := afterPrefix[:end]
		if isValidSMSTokenID(candidate) {
			return candidate, true
		}
		remaining = afterPrefix
	}
	return "", false
}

func (s *BoundedThreadStore) now() time.Time {
	return s.clock().UTC()
}

func (s *BoundedThreadStore) withWriteLock(fn func(now time.Time)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.now())
}

func (s *BoundedThreadStore) lookupActiveLocked(index map[string]*list.Element, key string, now time.Time) (*list.Element, bool, bool) {
	s.lookups++
	elem, exists := index[key]
	if !exists {
		return nil, false, false
	}
	if s.isExpiredAt(elem.Value.(*threadEntry), now) {
		s.expireElementLocked(elem)
		return nil, false, true
	}
	return elem, true, false
}

func (s *BoundedThreadStore) refreshEntryLocked(
	entry *threadEntry,
	externalChannelID, senderID string,
	cleanMeta map[string]string,
	now time.Time,
) {
	entry.record.UpdatedAt = now
	entry.record.ExpiresAt = now.Add(s.ttl)
	if externalChannelID != "" {
		entry.record.ExternalChannelID = externalChannelID
	}
	if senderID != "" {
		entry.record.SenderID = senderID
	}
	if len(cleanMeta) > zeroCount {
		if entry.record.ReplyMetadata == nil {
			entry.record.ReplyMetadata = make(map[string]string, len(cleanMeta))
		}
		for k, v := range cleanMeta {
			entry.record.ReplyMetadata[k] = v
		}
	}
}

func (s *BoundedThreadStore) ensureCapacityLocked(now time.Time) {
	for s.lru.Len() >= s.maxEntries {
		back := s.lru.Back()
		if back == nil {
			return
		}
		entry := back.Value.(*threadEntry)
		s.removeElementLocked(back)
		if !now.Before(entry.record.ExpiresAt) {
			s.expirations++
		} else {
			s.evictions++
		}
	}
}

func (s *BoundedThreadStore) removeElementLocked(elem *list.Element) {
	entry := elem.Value.(*threadEntry)
	delete(s.byExternal, entry.extKey)
	delete(s.byFeed, entry.record.FeedThreadID)
	s.lru.Remove(elem)
}

func (s *BoundedThreadStore) expireElementLocked(elem *list.Element) {
	s.removeElementLocked(elem)
	s.expirations++
}

func (s *BoundedThreadStore) touchHitLocked(elem *list.Element) ThreadRecord {
	s.hits++
	s.lru.MoveToFront(elem)
	return elem.Value.(*threadEntry).record.Clone()
}

func (s *BoundedThreadStore) isExpiredAt(entry *threadEntry, now time.Time) bool {
	return !now.Before(entry.record.ExpiresAt)
}

func validateExternalPair(channel, externalThreadID string) (string, string, string, error) {
	normCh, err := validateChannelIdentifier(channel, fieldNameChannel)
	if err != nil {
		return "", "", "", err
	}
	normExtThread, err := validateRequiredIdentifier(externalThreadID, fieldNameExternalThreadID)
	if err != nil {
		return "", "", "", err
	}
	return normCh, normExtThread, makeCompositeThreadKey(normCh, normExtThread), nil
}

func (s *BoundedThreadStore) mintFeedThreadIDLocked(extKey string, now time.Time) string {
	for {
		s.seq++
		candidate := generateFeedThreadID(extKey, now, s.seq)
		if _, collision := s.byFeed[candidate]; !collision {
			return candidate
		}
	}
}

func generateFeedThreadID(extKey string, now time.Time, seq uint64) string {
	var raw [feedThreadRandomBytes]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return feedThreadIDPrefix + hex.EncodeToString(raw[:])
	}
	sum := sha256.Sum256([]byte(extKey + threadCompositeKeySep + strconv.FormatInt(now.UnixNano(), feedThreadSeqBase) + threadCompositeKeySep + strconv.FormatUint(seq, feedThreadSeqBase)))
	return feedThreadIDPrefix + hex.EncodeToString(sum[:])[:feedThreadFallbackHexLen]
}

func makeCompositeThreadKey(channel, externalThreadID string) string {
	return channel + threadCompositeKeySep + externalThreadID
}

func validateChannelIdentifier(raw, field string) (string, error) {
	clean, err := validateRequiredIdentifier(raw, field)
	if err != nil {
		return "", err
	}
	return strings.ToLower(clean), nil
}

func validateRequiredIdentifier(raw, field string) (string, error) {
	if containsProhibitedControlChar(raw) {
		return "", errfmt.Newf(errFmtFieldIdentifier, field).Wrap(ErrControlCharIdentifier)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errfmt.Newf(errFmtFieldIdentifier, field).Wrap(ErrBlankThreadIdentifier)
	}
	if len(trimmed) > MaxThreadIDLength {
		return "", errfmt.Newf(errFmtFieldIdentifierLen, field, len(trimmed), MaxThreadIDLength).Wrap(ErrOversizedThreadIdentifier)
	}
	return trimmed, nil
}

func validateOptionalIdentifier(raw, field string) (string, error) {
	if containsProhibitedControlChar(raw) {
		return "", errfmt.Newf(errFmtFieldIdentifier, field).Wrap(ErrControlCharIdentifier)
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > MaxThreadIDLength {
		return "", errfmt.Newf(errFmtFieldIdentifierLen, field, len(trimmed), MaxThreadIDLength).Wrap(ErrOversizedThreadIdentifier)
	}
	return trimmed, nil
}

func containsProhibitedControlChar(s string) bool {
	for _, r := range s {
		switch {
		case r < minASCIIPrintable:
			return true
		case r == asciiDELRune:
			return true
		case unicode.IsControl(r):
			return true
		}
	}
	return false
}

func sanitizeReplyMetadata(metadata map[string]string) map[string]string {
	if len(metadata) == zeroCount {
		return nil
	}
	copied := make(map[string]string, len(metadata))
	for rawKey, val := range metadata {
		key := strings.TrimSpace(rawKey)
		if key == "" || isSensitiveMetadataKey(key) {
			continue
		}
		if containsProhibitedControlChar(key) || containsProhibitedControlChar(val) {
			continue
		}
		copied[key] = val
	}
	if len(copied) == zeroCount {
		return nil
	}
	return copied
}

func isSensitiveMetadataKey(key string) bool {
	lower := strings.ToLower(key)
	for _, frag := range sensitiveMetadataFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func isValidSMSTokenID(id string) bool {
	if len(id) == zeroCount || len(id) > MaxSMSCorrelationTokenIDLen {
		return false
	}
	for i := zeroCount; i < len(id); i++ {
		if !isSafeSMSTokenByte(id[i]) {
			return false
		}
	}
	return true
}

func isSafeSMSTokenByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z':
		return true
	case b >= 'A' && b <= 'Z':
		return true
	case b >= '0' && b <= '9':
		return true
	case b == '-' || b == '_':
		return true
	default:
		return false
	}
}
