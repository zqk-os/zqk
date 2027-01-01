package bridge

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Required by Twilio's X-Twilio-Signature webhook specification.
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	// ChannelSMS identifies SMS webhook ingress (e.g. Twilio Programmable Messaging).
	ChannelSMS Channel = "sms"

	// DefaultReplayWindow is the maximum tolerated clock skew / age for signed webhooks.
	DefaultReplayWindow = 5 * time.Minute

	// HeaderZQKSignature carries the generic ZQK webhook HMAC-SHA256 signature ("sha256=<hex>").
	HeaderZQKSignature = "X-ZQK-Signature"
	// HeaderZQKTimestamp carries the Unix-seconds timestamp for generic ZQK webhooks.
	HeaderZQKTimestamp = "X-ZQK-Timestamp"

	// HeaderSlackSignature carries the Slack webhook HMAC-SHA256 signature ("v0=<hex>").
	HeaderSlackSignature = "X-Slack-Signature"
	// HeaderSlackTimestamp carries the Slack webhook Unix-seconds timestamp.
	HeaderSlackTimestamp = "X-Slack-Request-Timestamp"

	// HeaderTwilioSignature carries the Twilio webhook HMAC-SHA1 signature (base64).
	HeaderTwilioSignature = "X-Twilio-Signature"

	// HeaderDiscordSignature carries the Discord Interactions Ed25519 signature (hex-encoded 64 bytes).
	HeaderDiscordSignature = "X-Signature-Ed25519"
	// HeaderDiscordTimestamp carries the Discord Interactions Unix-seconds timestamp.
	HeaderDiscordTimestamp = "X-Signature-Timestamp"

	genericSignaturePrefix = "sha256="
	slackSignaturePrefix   = "v0="
	slackSignatureVersion  = "v0"
	accountIDPrefix        = "ACC-"
	wildcardToken          = "*"
	timestampBase          = 10
	timestampBitSize       = 64
)

var (
	// ErrMissingSecret indicates a verifier was invoked without a configured signing secret.
	ErrMissingSecret = errfmt.Errorf("bridge security: signing secret not configured")
	// ErrMissingSignature indicates the webhook request omitted its signature header.
	ErrMissingSignature = errfmt.Errorf("bridge security: missing webhook signature")
	// ErrInvalidSignature indicates the webhook signature failed cryptographic verification.
	ErrInvalidSignature = errfmt.Errorf("bridge security: invalid webhook signature")
	// ErrMissingTimestamp indicates the webhook request omitted its replay-protection timestamp.
	ErrMissingTimestamp = errfmt.Errorf("bridge security: missing replay timestamp")
	// ErrInvalidTimestamp indicates the replay-protection timestamp could not be parsed.
	ErrInvalidTimestamp = errfmt.Errorf("bridge security: malformed replay timestamp")
	// ErrReplayWindowExpired indicates the webhook timestamp fell outside the allowed replay window.
	ErrReplayWindowExpired = errfmt.Errorf("bridge security: webhook timestamp outside replay window")
	// ErrSenderNotAllowed indicates the external sender is not present in the explicit allowlist.
	ErrSenderNotAllowed = errfmt.Errorf("bridge security: sender not allowlisted")
	// ErrVerifierNotConfigured indicates no SignatureVerifier is registered for the channel.
	ErrVerifierNotConfigured = errfmt.Errorf("bridge security: verifier not configured for channel")
	// ErrInvalidBinding indicates an allowlist entry has an invalid channel, sender, or account binding.
	ErrInvalidBinding = errfmt.Errorf("bridge security: invalid identity binding")
	// ErrMissingRequestURL indicates a verifier that signs the request URL received an empty URL.
	ErrMissingRequestURL = errfmt.Errorf("bridge security: missing request URL")
)

// WebhookVerifyInput carries the raw HTTP webhook request artifacts required for
// fail-closed cryptographic verification and sender authorization.
type WebhookVerifyInput struct {
	Channel    Channel
	Headers    http.Header
	Body       []byte
	RequestURL string
	FormParams url.Values
	SenderID   string
}

// SignatureVerifier validates provider-specific cryptographic webhook signatures.
type SignatureVerifier interface {
	Channel() Channel
	Verify(req WebhookVerifyInput) error
}

// IdentityBinding maps an authenticated external sender to an internal ZQK account and persona.
type IdentityBinding struct {
	AccountID  string `json:"account_id"`
	PersonaRef string `json:"persona_ref,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
}

// ConstantTimeEqualMAC compares two MAC digests in constant time and fails closed on empty inputs.
func ConstantTimeEqualMAC(expected, provided []byte) bool {
	if len(expected) == 0 || len(provided) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(expected, provided) == 1
}

func computeHMAC(hashFn func() hash.Hash, secret, payload []byte) []byte {
	mac := hmac.New(hashFn, secret)
	if _, err := mac.Write(payload); err != nil {
		logging.LogSwallowedError(err)
	}
	return mac.Sum(nil)
}

func verifyHexHMACSHA256(secret string, payload []byte, headerVal, prefix string) error {
	trimmedSecret, trimmedHeader, err := trimHMACInputs(secret, headerVal)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(trimmedHeader, prefix) {
		return errfmt.Newf("expected signature prefix %q", prefix).Wrap(ErrInvalidSignature)
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(trimmedHeader, prefix))
	if err != nil {
		return errfmt.Newf("decode hex signature").Wrap(ErrInvalidSignature)
	}
	expected := computeHMAC(sha256.New, []byte(trimmedSecret), payload)
	if !ConstantTimeEqualMAC(expected, provided) {
		return ErrInvalidSignature
	}
	return nil
}

func verifyBase64HMACSHA1(secret string, payload []byte, headerVal string) error {
	trimmedSecret, trimmedHeader, err := trimHMACInputs(secret, headerVal)
	if err != nil {
		return err
	}
	provided, err := base64.StdEncoding.DecodeString(trimmedHeader)
	if err != nil {
		return errfmt.Newf("decode base64 signature").Wrap(ErrInvalidSignature)
	}
	expected := computeHMAC(sha1.New, []byte(trimmedSecret), payload)
	if !ConstantTimeEqualMAC(expected, provided) {
		return ErrInvalidSignature
	}
	return nil
}

func headerValue(headers http.Header, key string) string {
	if headers == nil {
		return ""
	}
	return strings.TrimSpace(headers.Get(key))
}

// ReplayWindowValidator enforces bounded freshness on Unix-second webhook timestamps.
type ReplayWindowValidator struct {
	Window time.Duration
	Now    func() time.Time
}

// ValidateUnixSeconds verifies that rawTimestamp is a valid Unix-second timestamp within the replay window.
func (v ReplayWindowValidator) ValidateUnixSeconds(rawTimestamp string) error {
	ts := strings.TrimSpace(rawTimestamp)
	if ts == "" {
		return ErrMissingTimestamp
	}
	sec, err := strconv.ParseInt(ts, timestampBase, timestampBitSize)
	if err != nil || sec <= 0 {
		return errfmt.Newf("parse unix timestamp %q", ts).Wrap(ErrInvalidTimestamp)
	}
	window := v.Window
	if window <= 0 {
		window = DefaultReplayWindow
	}
	nowFn := v.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	delta := nowFn().Sub(time.Unix(sec, 0))
	if delta > window || delta < -window {
		return errfmt.Newf("timestamp skew %s exceeds window %s", delta, window).Wrap(ErrReplayWindowExpired)
	}
	return nil
}

type allowlistKey struct {
	channel  Channel
	senderID string
}

// SenderAllowlist enforces explicit, wildcard-free (channel, external_sender_id) -> IdentityBinding lookup.
type SenderAllowlist struct {
	mu      sync.RWMutex
	entries map[allowlistKey]IdentityBinding
}

// NewSenderAllowlist creates an empty fail-closed sender allowlist.
func NewSenderAllowlist() *SenderAllowlist {
	return &SenderAllowlist{
		entries: make(map[allowlistKey]IdentityBinding),
	}
}

// NormalizeSenderID normalizes an external sender identifier for exact allowlist lookup.
// SMS senders are normalized to compact phone format (optional leading '+' plus digits only);
// all other channels preserve exact case-sensitive trimmed user IDs.
func NormalizeSenderID(channel Channel, senderID string) string {
	trimmed := strings.TrimSpace(senderID)
	if trimmed == "" || strings.Contains(trimmed, wildcardToken) {
		return ""
	}
	if normalizeChannel(channel) != ChannelSMS {
		return trimmed
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	hasLeadingPlus := strings.HasPrefix(trimmed, "+")
	if hasLeadingPlus {
		b.WriteByte('+')
	}
	digitCount := 0
	for _, r := range trimmed {
		switch {
		case unicode.IsDigit(r):
			b.WriteRune(r)
			digitCount++
		case r == '+' || r == '-' || r == ' ' || r == '(' || r == ')' || r == '.':
			continue
		default:
			return ""
		}
	}
	if digitCount == 0 {
		return ""
	}
	return b.String()
}

// Allow registers an explicit (channel, senderID) -> IdentityBinding mapping.
func (a *SenderAllowlist) Allow(channel Channel, senderID string, binding IdentityBinding) error {
	if a == nil {
		return errfmt.Newf("nil allowlist").Wrap(ErrInvalidBinding)
	}
	ch := normalizeChannel(channel)
	if ch == "" {
		return errfmt.Newf("empty channel").Wrap(ErrInvalidBinding)
	}
	if strings.Contains(senderID, wildcardToken) {
		return errfmt.Newf("wildcard sender %q is prohibited", senderID).Wrap(ErrInvalidBinding)
	}
	normSender := NormalizeSenderID(ch, senderID)
	if normSender == "" {
		return errfmt.Newf("empty or invalid sender id %q", senderID).Wrap(ErrInvalidBinding)
	}
	accountID := strings.TrimSpace(binding.AccountID)
	if !strings.HasPrefix(accountID, accountIDPrefix) || len(accountID) <= len(accountIDPrefix) {
		return errfmt.Newf("account_id %q must use %s prefix", binding.AccountID, accountIDPrefix).Wrap(ErrInvalidBinding)
	}
	clean := IdentityBinding{
		AccountID:  accountID,
		PersonaRef: strings.TrimSpace(binding.PersonaRef),
		AgentID:    strings.TrimSpace(binding.AgentID),
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.entries == nil {
		a.entries = make(map[allowlistKey]IdentityBinding)
	}
	a.entries[allowlistKey{channel: ch, senderID: normSender}] = clean
	return nil
}

// Revoke removes an explicit (channel, senderID) mapping if present.
func (a *SenderAllowlist) Revoke(channel Channel, senderID string) {
	if a == nil {
		return
	}
	ch := normalizeChannel(channel)
	normSender := NormalizeSenderID(ch, senderID)
	if ch == "" || normSender == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.entries, allowlistKey{channel: ch, senderID: normSender})
}

// Resolve returns the explicit IdentityBinding for (channel, senderID), failing closed if unallowlisted.
func (a *SenderAllowlist) Resolve(channel Channel, senderID string) (IdentityBinding, error) {
	if a == nil {
		return IdentityBinding{}, errfmt.Newf("allowlist not configured").Wrap(ErrSenderNotAllowed)
	}
	ch := normalizeChannel(channel)
	normSender := NormalizeSenderID(ch, senderID)
	if ch == "" || normSender == "" {
		return IdentityBinding{}, errfmt.Newf("channel=%q sender=%q", ch, senderID).Wrap(ErrSenderNotAllowed)
	}
	a.mu.RLock()
	binding, ok := a.entries[allowlistKey{channel: ch, senderID: normSender}]
	a.mu.RUnlock()
	if !ok {
		return IdentityBinding{}, errfmt.Newf("channel=%q sender=%q", ch, normSender).Wrap(ErrSenderNotAllowed)
	}
	return binding, nil
}

// SecurityGate composes cryptographic SignatureVerifier checks with explicit SenderAllowlist enforcement.
type SecurityGate struct {
	mu        sync.RWMutex
	verifiers map[Channel]SignatureVerifier
	allowlist *SenderAllowlist
}

// NewSecurityGate constructs a fail-closed SecurityGate from an allowlist and provider verifiers.
func NewSecurityGate(allowlist *SenderAllowlist, verifiers ...SignatureVerifier) (*SecurityGate, error) {
	if allowlist == nil {
		return nil, errfmt.Newf("allowlist is required").Wrap(ErrInvalidBinding)
	}
	g := &SecurityGate{
		verifiers: make(map[Channel]SignatureVerifier, len(verifiers)),
		allowlist: allowlist,
	}
	for _, v := range verifiers {
		if err := g.RegisterVerifier(v); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// RegisterVerifier registers or replaces the SignatureVerifier for its channel.
func (g *SecurityGate) RegisterVerifier(v SignatureVerifier) error {
	if g == nil || v == nil {
		return ErrVerifierNotConfigured
	}
	ch := normalizeChannel(v.Channel())
	if ch == "" {
		return errfmt.Newf("empty verifier channel").Wrap(ErrVerifierNotConfigured)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.verifiers == nil {
		g.verifiers = make(map[Channel]SignatureVerifier)
	}
	g.verifiers[ch] = v
	return nil
}

// ListChannels returns a sorted snapshot of all channels with registered signature verifiers.
// It never exposes verifier implementations, signing secrets, or allowlist bindings.
func (g *SecurityGate) ListChannels() []Channel {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	out := make([]Channel, 0, len(g.verifiers))
	for ch := range g.verifiers {
		out = append(out, ch)
	}
	g.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i] < out[j]
	})
	return out
}

// RegisterDiscordVerifier registers an Ed25519 DiscordSignatureVerifier on the SecurityGate.
func (g *SecurityGate) RegisterDiscordVerifier(publicKeyHex string, replay ReplayWindowValidator) error {
	return g.RegisterVerifier(NewDiscordSignatureVerifier(publicKeyHex, replay))
}

// VerifySignature performs fail-closed cryptographic signature verification for input.Channel
// without consulting the sender allowlist. Interactive callback routes use this to reject forged
// or unsigned requests before parsing or routing through ActionRouter.
func (g *SecurityGate) VerifySignature(input WebhookVerifyInput) error {
	if g == nil {
		return ErrVerifierNotConfigured
	}
	ch := normalizeChannel(input.Channel)
	verifier, _, err := g.lookupVerifier(ch)
	if err != nil {
		return err
	}
	return verifier.Verify(input)
}

// Authorize performs fail-closed signature verification followed by explicit sender allowlist resolution.
func (g *SecurityGate) Authorize(input WebhookVerifyInput) (IdentityBinding, error) {
	if g == nil {
		return IdentityBinding{}, ErrVerifierNotConfigured
	}
	ch := normalizeChannel(input.Channel)
	verifier, allowlist, err := g.lookupVerifier(ch)
	if err != nil {
		return IdentityBinding{}, err
	}
	if err := verifier.Verify(input); err != nil {
		return IdentityBinding{}, err
	}
	return allowlist.Resolve(ch, input.SenderID)
}

// ResolveSender resolves an explicit sender allowlist binding without HTTP signature verification
// (used by authenticated persistent transports such as the Discord Gateway WebSocket).
func (g *SecurityGate) ResolveSender(channel Channel, senderID string) (IdentityBinding, error) {
	if g == nil {
		return IdentityBinding{}, errfmt.Newf("security gate not configured").Wrap(ErrSenderNotAllowed)
	}
	ch := normalizeChannel(channel)
	g.mu.RLock()
	allowlist := g.allowlist
	g.mu.RUnlock()
	return allowlist.Resolve(ch, senderID)
}

func buildSignedPayload(prefix string, body []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString(prefix)
	buf.Write(body)
	return buf.Bytes()
}

// GenericHMACVerifier verifies ZQK generic webhooks signed with HMAC-SHA256 over "<ts>.<body>".
type GenericHMACVerifier struct {
	secret string
	replay ReplayWindowValidator
}

// NewGenericHMACVerifier constructs a generic HMAC-SHA256 webhook verifier.
func NewGenericHMACVerifier(secret string, replay ReplayWindowValidator) *GenericHMACVerifier {
	return &GenericHMACVerifier{
		secret: secret,
		replay: replay,
	}
}

// Channel returns ChannelGeneric.
func (v *GenericHMACVerifier) Channel() Channel { return ChannelGeneric }

// Verify checks the replay timestamp and HMAC-SHA256 signature on generic webhooks.
func (v *GenericHMACVerifier) Verify(req WebhookVerifyInput) error {
	if strings.TrimSpace(v.secret) == "" {
		return ErrMissingSecret
	}
	ts := headerValue(req.Headers, HeaderZQKTimestamp)
	if err := v.replay.ValidateUnixSeconds(ts); err != nil {
		return err
	}
	payload := buildSignedPayload(ts+".", req.Body)
	return verifyHexHMACSHA256(v.secret, payload, headerValue(req.Headers, HeaderZQKSignature), genericSignaturePrefix)
}

// SlackSignatureVerifier verifies Slack webhooks signed with HMAC-SHA256 over "v0:<ts>:<body>".
type SlackSignatureVerifier struct {
	secret string
	replay ReplayWindowValidator
}

// NewSlackSignatureVerifier constructs a Slack webhook signature verifier.
func NewSlackSignatureVerifier(secret string, replay ReplayWindowValidator) *SlackSignatureVerifier {
	return &SlackSignatureVerifier{
		secret: secret,
		replay: replay,
	}
}

// Channel returns ChannelSlack.
func (v *SlackSignatureVerifier) Channel() Channel { return ChannelSlack }

// Verify checks the Slack replay timestamp and v0 HMAC-SHA256 signature.
func (v *SlackSignatureVerifier) Verify(req WebhookVerifyInput) error {
	if strings.TrimSpace(v.secret) == "" {
		return ErrMissingSecret
	}
	ts := headerValue(req.Headers, HeaderSlackTimestamp)
	if err := v.replay.ValidateUnixSeconds(ts); err != nil {
		return err
	}
	payload := buildSignedPayload(slackSignatureVersion+":"+ts+":", req.Body)
	return verifyHexHMACSHA256(v.secret, payload, headerValue(req.Headers, HeaderSlackSignature), slackSignaturePrefix)
}

// TwilioSignatureVerifier verifies Twilio webhooks signed with HMAC-SHA1 over fullURL + sorted form params.
type TwilioSignatureVerifier struct {
	authToken string
}

// NewTwilioSignatureVerifier constructs a Twilio webhook signature verifier.
func NewTwilioSignatureVerifier(authToken string) *TwilioSignatureVerifier {
	return &TwilioSignatureVerifier{
		authToken: authToken,
	}
}

// Channel returns ChannelSMS.
func (v *TwilioSignatureVerifier) Channel() Channel { return ChannelSMS }

// Verify checks the X-Twilio-Signature header against fullURL + sorted form parameters.
func (v *TwilioSignatureVerifier) Verify(req WebhookVerifyInput) error {
	if strings.TrimSpace(v.authToken) == "" {
		return ErrMissingSecret
	}
	fullURL := strings.TrimSpace(req.RequestURL)
	if fullURL == "" {
		return ErrMissingRequestURL
	}
	params := req.FormParams
	if params == nil && len(req.Body) > 0 {
		parsed, err := url.ParseQuery(string(req.Body))
		if err != nil {
			return errfmt.Newf("parse twilio form body").Wrap(ErrInvalidSignature)
		}
		params = parsed
	}
	payload := buildTwilioSigningPayload(fullURL, params)
	return verifyBase64HMACSHA1(v.authToken, payload, headerValue(req.Headers, HeaderTwilioSignature))
}

func buildTwilioSigningPayload(fullURL string, params url.Values) []byte {
	var b strings.Builder
	b.WriteString(fullURL)
	if len(params) == 0 {
		return []byte(b.String())
	}
	keys := strutil.SortedStringKeys(params)
	for _, k := range keys {
		for _, val := range params[k] {
			b.WriteString(k)
			b.WriteString(val)
		}
	}
	return []byte(b.String())
}

func trimHMACInputs(secret, headerVal string) (trimmedSecret, trimmedHeader string, err error) {
	trimmedSecret = strings.TrimSpace(secret)
	if trimmedSecret == "" {
		return "", "", ErrMissingSecret
	}
	trimmedHeader = strings.TrimSpace(headerVal)
	if trimmedHeader == "" {
		return "", "", ErrMissingSignature
	}
	return trimmedSecret, trimmedHeader, nil
}

func (g *SecurityGate) lookupVerifier(ch Channel) (SignatureVerifier, *SenderAllowlist, error) {
	g.mu.RLock()
	verifier, ok := g.verifiers[ch]
	allowlist := g.allowlist
	g.mu.RUnlock()
	if !ok || verifier == nil {
		return nil, nil, errfmt.Newf("channel=%q", ch).Wrap(ErrVerifierNotConfigured)
	}
	return verifier, allowlist, nil
}
