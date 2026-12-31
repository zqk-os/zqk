package guard

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CapabilityGrantLifetime defines how long a signed capability grant remains valid.
type CapabilityGrantLifetime string

const (
	// LifetimeOnce authorizes exactly one broker execution and is atomically consumed on use.
	LifetimeOnce CapabilityGrantLifetime = "once"
	// LifetimeUntil authorizes executions until a required future expiration timestamp.
	LifetimeUntil CapabilityGrantLifetime = "until"
	// LifetimeStanding authorizes executions until explicitly revoked.
	LifetimeStanding CapabilityGrantLifetime = "standing"

	// CapabilityGrantVersion is the current schema version for signed capability grants.
	CapabilityGrantVersion = 1

	// CapabilityMatchPrincipal indicates authorization matched the grant's direct principal.
	CapabilityMatchPrincipal = "principal"
	// CapabilityMatchPersona indicates authorization matched via persona inheritance.
	CapabilityMatchPersona = "persona"
	// CapabilityMatchRole indicates authorization matched via role inheritance.
	CapabilityMatchRole = "role"

	capabilityGrantIDPrefix        = "CGR"
	capabilityGrantsDirName        = "capability_grants"
	capabilityTrustedKeysDirName   = "trusted_keys"
	capabilityPubKeyFileExt        = ".pub"
	capabilityEd25519PubKeyHexLen  = ed25519.PublicKeySize * 2
	capabilityRevocationsFileName  = "revocations.json"
	capabilityConsumptionsFileName = "consumptions.json"
	capabilityGrantFileExt         = ".json"
	capabilityKeyIDHexLen          = 16
	capabilityJSONIndent           = "  "

	journalEventCapabilityGrantIssue  = "capability_grant_issue"
	journalEventCapabilityGrantUse    = "capability_grant_use"
	journalEventCapabilityGrantRevoke = "capability_grant_revoke"
	journalEventCapabilityGrantDeny   = "capability_grant_deny"

	capabilityRequestCmdTemplate = "zqk grant request --capability %s"
)

// IsValid reports whether l is a recognized capability grant lifetime.
func (l CapabilityGrantLifetime) IsValid() bool {
	switch l {
	case LifetimeOnce, LifetimeUntil, LifetimeStanding:
		return true
	default:
		return false
	}
}

// CapabilityGrant represents an Ed25519-signed capability authorization targeting a
// principal (seat/account), persona, or role with typed constraints and bounded lifetime.
type CapabilityGrant struct {
	ID          string                  `json:"id"`
	Version     int                     `json:"version"`
	ProjectID   string                  `json:"project_id,omitempty"`
	Capability  string                  `json:"capability"`
	Principal   string                  `json:"principal,omitempty"`
	PersonaRef  string                  `json:"persona_ref,omitempty"`
	Role        string                  `json:"role,omitempty"`
	Lifetime    CapabilityGrantLifetime `json:"lifetime"`
	Constraints map[string]any          `json:"constraints,omitempty"`
	Reason      string                  `json:"reason,omitempty"`
	IssuedBy    string                  `json:"issued_by"`
	IssuedAt    time.Time               `json:"issued_at"`
	ExpiresAt   *time.Time              `json:"expires_at,omitempty"`
	KeyID       string                  `json:"key_id"`
	Signature   string                  `json:"signature"`
}

// capabilityGrantSignablePayload is the canonical subset of CapabilityGrant covered by Signature.
type capabilityGrantSignablePayload struct {
	ID          string                  `json:"id"`
	Version     int                     `json:"version"`
	ProjectID   string                  `json:"project_id,omitempty"`
	Capability  string                  `json:"capability"`
	Principal   string                  `json:"principal,omitempty"`
	PersonaRef  string                  `json:"persona_ref,omitempty"`
	Role        string                  `json:"role,omitempty"`
	Lifetime    CapabilityGrantLifetime `json:"lifetime"`
	Constraints map[string]any          `json:"constraints,omitempty"`
	Reason      string                  `json:"reason,omitempty"`
	IssuedBy    string                  `json:"issued_by"`
	IssuedAt    string                  `json:"issued_at"`
	ExpiresAt   string                  `json:"expires_at,omitempty"`
	KeyID       string                  `json:"key_id"`
}

// CapabilityGrantSigner holds an Ed25519 private key and metadata used to sign capability grants.
type CapabilityGrantSigner struct {
	KeyID      string
	PrivateKey ed25519.PrivateKey
	IssuedBy   string
}

// IssueCapabilityGrantRequest configures issuance of a new signed capability grant.
type IssueCapabilityGrantRequest struct {
	Capability  string
	Principal   string
	PersonaRef  string
	Role        string
	Lifetime    CapabilityGrantLifetime
	Constraints map[string]any
	Reason      string
	ExpiresAt   *time.Time
	ExpiresIn   time.Duration
	Now         time.Time
}

// CapabilityAuthRequest describes a principal attempting to invoke a brokered capability.
type CapabilityAuthRequest struct {
	Capability string
	Principal  string
	PersonaRef string
	Roles      []string
	RequestID  string
	Now        time.Time
	// ConstraintCheck optionally validates request constraints against a verified candidate
	// grant before any LifetimeOnce grant is consumed. Returning a non-nil error rejects
	// the candidate without consuming it.
	ConstraintCheck func(grant *CapabilityGrant) error
}

// CapabilityAuthDecision records the grant that authorized a capability request.
type CapabilityAuthDecision struct {
	Grant        *CapabilityGrant
	MatchedBy    string
	Consumed     bool
	AuthorizedAt time.Time
}

// CapabilityRevocation records an explicit revocation of a capability grant.
type CapabilityRevocation struct {
	GrantID   string    `json:"grant_id"`
	RevokedBy string    `json:"revoked_by"`
	RevokedAt time.Time `json:"revoked_at"`
	Reason    string    `json:"reason,omitempty"`
}

// CapabilityConsumption records single-use consumption of a LifetimeOnce grant.
type CapabilityConsumption struct {
	GrantID    string    `json:"grant_id"`
	ConsumedBy string    `json:"consumed_by"`
	ConsumedAt time.Time `json:"consumed_at"`
	RequestID  string    `json:"request_id,omitempty"`
}

// CapabilityGrantFilter narrows the results returned by ListCapabilityGrants.
type CapabilityGrantFilter struct {
	Capability      string
	Principal       string
	PersonaRef      string
	Role            string
	IncludeRevoked  bool
	IncludeExpired  bool
	IncludeConsumed bool
	Now             time.Time
}

// CapabilityDeniedError is returned when fail-closed verification refuses a capability request.
type CapabilityDeniedError struct {
	Capability     string
	Principal      string
	PersonaRef     string
	Roles          []string
	Reason         string
	RequestCommand string
}

// Error formats the structured capability denial naming the missing capability and request command.
func (e *CapabilityDeniedError) Error() string {
	if e == nil {
		return "capability denied"
	}
	capName := strings.TrimSpace(e.Capability)
	if capName == emptyValue {
		capName = "<unknown-capability>"
	}
	principal := strings.TrimSpace(e.Principal)
	if principal == emptyValue {
		principal = "<unknown-principal>"
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == emptyValue {
		reason = "no matching valid capability grant"
	}
	reqCmd := strings.TrimSpace(e.RequestCommand)
	if reqCmd == emptyValue {
		reqCmd = fmt.Sprintf(capabilityRequestCmdTemplate, capName)
	}
	return fmt.Sprintf(
		"capability denied: capability=%s principal=%s (%s). Request a signed grant with: %s",
		capName, principal, reason, reqCmd,
	)
}

// CapabilityConstraintError is returned when a verified capability grant exists for
// the caller, but the request violates the grant's constraints.
type CapabilityConstraintError struct {
	GrantID    string
	Capability string
	Principal  string
	Reason     string
	Cause      error
}

// Error formats the structured capability constraint violation.
func (e *CapabilityConstraintError) Error() string {
	if e == nil {
		return "capability constraint violated"
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == emptyValue && e.Cause != nil {
		reason = e.Cause.Error()
	}
	return fmt.Sprintf(
		"capability constraint violated: capability=%s principal=%s grant=%s (%s)",
		strings.TrimSpace(e.Capability), strings.TrimSpace(e.Principal), strings.TrimSpace(e.GrantID), reason,
	)
}

// Unwrap returns the underlying constraint validation error.
func (e *CapabilityConstraintError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// CapabilityGrantStore persists, verifies, revokes, and consumes signed capability grants
// with fail-closed semantics and concurrency safety.
type CapabilityGrantStore struct {
	mu           sync.RWMutex
	projectRoot  string
	trustedKeys  map[string]ed25519.PublicKey
	revocations  map[string]CapabilityRevocation
	consumptions map[string]CapabilityConsumption
}

// CapabilityGrantsDir returns <projectRoot>/.zqk/guard/capability_grants.
func CapabilityGrantsDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), capabilityGrantsDirName)
}

// TrustedKeysDir returns <projectRoot>/.zqk/guard/trusted_keys.
func TrustedKeysDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), capabilityTrustedKeysDirName)
}

// LoadEd25519PublicKeyFile loads an Ed25519 public key from keyPath (PKIX PEM, 64-char hex, or raw 32-byte key).
func LoadEd25519PublicKeyFile(keyPath string) (ed25519.PublicKey, error) {
	data, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 public key %s", keyPath).Wrap(err)
	}
	if block, rest := pem.Decode(data); block != nil && len(rest) < len(data) {
		parsed, parseErr := x509.ParsePKIXPublicKey(block.Bytes)
		if parseErr != nil {
			return nil, errfmt.Newf("parse PKIX ed25519 public key %s", keyPath).Wrap(parseErr)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("key %s is not an Ed25519 public key", keyPath)
		}
		return pub, nil
	}
	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == capabilityEd25519PubKeyHexLen {
		raw, decErr := hex.DecodeString(trimmed)
		if decErr == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	if len(data) == ed25519.PublicKeySize {
		pubCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(pubCopy, data)
		return pubCopy, nil
	}
	return nil, errfmt.Errorf("unsupported ed25519 public key format in %s (expected PKIX PEM, 64-char hex, or raw 32-byte key)", keyPath)
}

// LoadTrustedEd25519Keys loads all registered Ed25519 public keys from
// <projectRoot>/.zqk/guard/trusted_keys/*.pub plus any extraPaths.
func LoadTrustedEd25519Keys(projectRoot string, extraPaths []string) (map[string]ed25519.PublicKey, error) {
	keys := make(map[string]ed25519.PublicKey)

	keysDir := TrustedKeysDir(projectRoot)
	entries, err := fileutil.ReadDir(keysDir)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, errfmt.Newf("read trusted keys directory %s", keysDir).Wrap(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), capabilityPubKeyFileExt) {
			continue
		}
		keyPath := filepath.Join(keysDir, entry.Name())
		pub, loadErr := LoadEd25519PublicKeyFile(keyPath)
		if loadErr != nil {
			return nil, loadErr
		}
		keys[Ed25519KeyID(pub)] = pub
	}

	for _, rawPath := range extraPaths {
		p := strings.TrimSpace(rawPath)
		if p == emptyValue {
			continue
		}
		pub, loadErr := LoadEd25519PublicKeyFile(p)
		if loadErr != nil {
			return nil, loadErr
		}
		keys[Ed25519KeyID(pub)] = pub
	}
	return keys, nil
}

func capabilityGrantFilePath(projectRoot, grantID string) string {
	return filepath.Join(CapabilityGrantsDir(projectRoot), grantID+capabilityGrantFileExt)
}

func capabilityRevocationsPath(projectRoot string) string {
	return filepath.Join(CapabilityGrantsDir(projectRoot), capabilityRevocationsFileName)
}

func capabilityConsumptionsPath(projectRoot string) string {
	return filepath.Join(CapabilityGrantsDir(projectRoot), capabilityConsumptionsFileName)
}

// GenerateEd25519KeyPair generates a fresh Ed25519 key pair for signing capability grants.
func GenerateEd25519KeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, errfmt.Newf("generate ed25519 key pair").Wrap(err)
	}
	return pub, priv, nil
}

// Ed25519KeyID derives a deterministic short key identifier from an Ed25519 public key.
func Ed25519KeyID(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		return emptyValue
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:capabilityKeyIDHexLen]
}

// NewCapabilityGrantSigner constructs a validated Ed25519 capability grant signer.
func NewCapabilityGrantSigner(keyID, issuedBy string, priv ed25519.PrivateKey) (*CapabilityGrantSigner, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errfmt.Errorf("invalid ed25519 private key length: got %d, want %d", len(priv), ed25519.PrivateKeySize)
	}
	id := strings.TrimSpace(keyID)
	if id == emptyValue {
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("unable to derive key_id from ed25519 private key")
		}
		id = Ed25519KeyID(pub)
	}
	issuer := strings.TrimSpace(issuedBy)
	if issuer == emptyValue {
		return nil, errfmt.Errorf("signer issued_by is required")
	}
	keyCopy := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
	copy(keyCopy, priv)
	return &CapabilityGrantSigner{
		KeyID:      id,
		PrivateKey: keyCopy,
		IssuedBy:   issuer,
	}, nil
}

// NewCapabilityGrantStore initializes a concurrency-safe store backed by projectRoot.
// Fails closed if persisted revocation or consumption ledgers are unreadable or corrupt.
func NewCapabilityGrantStore(projectRoot string, trustedKeys map[string]ed25519.PublicKey) (*CapabilityGrantStore, error) {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return nil, errfmt.Errorf("capability grant store: project root is required")
	}
	keysCopy := make(map[string]ed25519.PublicKey, len(trustedKeys))
	for k, pub := range trustedKeys {
		trimmedID := strings.TrimSpace(k)
		if trimmedID == emptyValue {
			return nil, errfmt.Errorf("capability grant store: trusted key has empty key_id")
		}
		if len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("capability grant store: trusted key %s has invalid length %d", trimmedID, len(pub))
		}
		pubCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(pubCopy, pub)
		keysCopy[trimmedID] = pubCopy
	}

	revs, err := loadCapabilityRevocations(root)
	if err != nil {
		return nil, err
	}
	cons, err := loadCapabilityConsumptions(root)
	if err != nil {
		return nil, err
	}

	return &CapabilityGrantStore{
		projectRoot:  root,
		trustedKeys:  keysCopy,
		revocations:  revs,
		consumptions: cons,
	}, nil
}

// RegisterTrustedKey adds or updates a trusted Ed25519 public key in the store.
func (s *CapabilityGrantStore) RegisterTrustedKey(keyID string, pub ed25519.PublicKey) error {
	trimmedID := strings.TrimSpace(keyID)
	if trimmedID == emptyValue {
		return errfmt.Errorf("trusted key_id is required")
	}
	if len(pub) != ed25519.PublicKeySize {
		return errfmt.Errorf("invalid ed25519 public key length for %s: got %d, want %d", trimmedID, len(pub), ed25519.PublicKeySize)
	}
	pubCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pubCopy, pub)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.trustedKeys[trimmedID] = pubCopy
	return nil
}

func (g *CapabilityGrant) signableBytes() ([]byte, error) {
	if g == nil {
		return nil, errfmt.Errorf("capability grant is nil")
	}
	expiresAt := emptyValue
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() {
		expiresAt = g.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	var constraints map[string]any
	if len(g.Constraints) > 0 {
		constraints = g.Constraints
	}
	payload := capabilityGrantSignablePayload{
		ID:          g.ID,
		Version:     g.Version,
		ProjectID:   g.ProjectID,
		Capability:  g.Capability,
		Principal:   g.Principal,
		PersonaRef:  g.PersonaRef,
		Role:        g.Role,
		Lifetime:    g.Lifetime,
		Constraints: constraints,
		Reason:      g.Reason,
		IssuedBy:    g.IssuedBy,
		IssuedAt:    g.IssuedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:   expiresAt,
		KeyID:       g.KeyID,
	}
	return json.Marshal(payload)
}

// SignCapabilityGrant signs g in place using signer's Ed25519 private key.
func SignCapabilityGrant(g *CapabilityGrant, signer *CapabilityGrantSigner) error {
	if g == nil {
		return errfmt.Errorf("capability grant is nil")
	}
	if signer == nil {
		return errfmt.Errorf("capability grant signer is required")
	}
	return signEd25519PayloadInto(signer, "capability grant", g.ID, g.signableBytes, &g.KeyID, &g.Signature)
}

func signEd25519PayloadInto(signer *CapabilityGrantSigner, kindLabel, id string, marshalFn func() ([]byte, error), keyIDOut, sigOut *string) error {
	if signer == nil {
		return errfmt.Errorf("%s signer is required", kindLabel)
	}
	if len(signer.PrivateKey) != ed25519.PrivateKeySize {
		return errfmt.Errorf("invalid ed25519 private key length: got %d, want %d", len(signer.PrivateKey), ed25519.PrivateKeySize)
	}
	keyID := strings.TrimSpace(signer.KeyID)
	if keyID == emptyValue {
		return errfmt.Errorf("signer key_id is required")
	}
	*keyIDOut = keyID
	payload, err := marshalFn()
	if err != nil {
		return errfmt.Newf("marshal signable %s %s", kindLabel, id).Wrap(err)
	}
	sig := ed25519.Sign(signer.PrivateKey, payload)
	*sigOut = hex.EncodeToString(sig)
	return nil
}

// VerifyCapabilityGrantSignature verifies g's Ed25519 signature against trustedKeys.
// Fails closed if the grant is unsigned, key_id is untrusted, or signature verification fails.
func VerifyCapabilityGrantSignature(g *CapabilityGrant, trustedKeys map[string]ed25519.PublicKey) error {
	if g == nil {
		return errfmt.Errorf("capability grant is nil")
	}
	if strings.TrimSpace(g.Signature) == emptyValue {
		return errfmt.Errorf("capability grant %s is unsigned", g.ID)
	}
	keyID := strings.TrimSpace(g.KeyID)
	if keyID == emptyValue {
		return errfmt.Errorf("capability grant %s is missing key_id", g.ID)
	}
	pub, ok := trustedKeys[keyID]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return errfmt.Errorf("capability grant %s signed by untrusted key %s", g.ID, keyID)
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(g.Signature))
	if err != nil {
		return errfmt.Newf("decode signature for capability grant %s", g.ID).Wrap(err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return errfmt.Errorf("capability grant %s has invalid signature length %d", g.ID, len(sigBytes))
	}
	payload, err := g.signableBytes()
	if err != nil {
		return errfmt.Newf("marshal signable capability grant %s", g.ID).Wrap(err)
	}
	if !ed25519.Verify(pub, payload, sigBytes) {
		return errfmt.Errorf("capability grant %s failed ed25519 signature verification", g.ID)
	}
	return nil
}

// VerifyCapabilityGrant verifies g's Ed25519 signature against trustedKeys AND checks
// kernel/project scope against projectRoot/.zqk/project_id when present.
func VerifyCapabilityGrant(g *CapabilityGrant, projectRoot string, trustedKeys map[string]ed25519.PublicKey) error {
	if err := VerifyCapabilityGrantSignature(g, trustedKeys); err != nil {
		return err
	}
	if expectedProjectID := authcred.ReadProjectID(projectRoot); expectedProjectID != emptyValue {
		if strings.TrimSpace(g.ProjectID) != expectedProjectID {
			return errfmt.Errorf("capability grant %s project_id %q does not match kernel project_id %q", g.ID, g.ProjectID, expectedProjectID)
		}
	}
	return nil
}

type capabilityCandidate struct {
	grant     *CapabilityGrant
	matchedBy string
	priority  int
}

func validateCapabilityGrantIssueInputs(req IssueCapabilityGrantRequest, signer *CapabilityGrantSigner) (capability, principal, personaRef, role string, err error) {
	if signer == nil {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("capability grant signer is required")
	}
	if len(signer.PrivateKey) != ed25519.PrivateKeySize {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("invalid ed25519 private key length: got %d, want %d", len(signer.PrivateKey), ed25519.PrivateKeySize)
	}
	if strings.TrimSpace(signer.KeyID) == emptyValue {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("signer key_id is required")
	}
	if strings.TrimSpace(signer.IssuedBy) == emptyValue {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("signer issued_by is required")
	}
	capability = strings.TrimSpace(req.Capability)
	if capability == emptyValue || strings.ContainsAny(capability, " \t\r\n") {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("valid non-blank capability name is required")
	}
	principal, personaRef, role = TrimCapabilityPrincipals(req.Principal, req.PersonaRef, req.Role)
	if principal == emptyValue && personaRef == emptyValue && role == emptyValue {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("at least one of principal, persona_ref, or role is required")
	}
	if !req.Lifetime.IsValid() {
		return emptyValue, emptyValue, emptyValue, emptyValue, errfmt.Errorf("invalid capability grant lifetime %q (must be once, until, or standing)", req.Lifetime)
	}
	return capability, principal, personaRef, role, nil
}

func resolveCapabilityGrantExpiry(req IssueCapabilityGrantRequest, now time.Time) (*time.Time, error) {
	var expiresAt *time.Time
	if req.ExpiresAt != nil && !req.ExpiresAt.IsZero() {
		exp := req.ExpiresAt.UTC()
		expiresAt = &exp
	} else if req.ExpiresIn > 0 {
		exp := now.Add(req.ExpiresIn).UTC()
		expiresAt = &exp
	}

	if req.Lifetime == LifetimeUntil {
		if expiresAt == nil {
			return nil, errfmt.Errorf("lifetime %q requires a future expires_at timestamp", LifetimeUntil)
		}
		if !expiresAt.After(now) {
			return nil, errfmt.Errorf("lifetime %q requires expires_at (%s) to be in the future (after %s)", LifetimeUntil, expiresAt.Format(time.RFC3339), now.Format(time.RFC3339))
		}
	} else if expiresAt != nil && !expiresAt.After(now) {
		return nil, errfmt.Errorf("expires_at (%s) must be after issued_at (%s)", expiresAt.Format(time.RFC3339), now.Format(time.RFC3339))
	}
	return expiresAt, nil
}

// IssueCapabilityGrant validates the request, signs the grant with Ed25519, persists it
// atomically, and appends a tamper-evident entry to the guard journal.
func (s *CapabilityGrantStore) IssueCapabilityGrant(req IssueCapabilityGrantRequest, signer *CapabilityGrantSigner) (*CapabilityGrant, error) {
	capability, principal, personaRef, role, err := validateCapabilityGrantIssueInputs(req, signer)
	if err != nil {
		return nil, err
	}

	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}

	expiresAt, err := resolveCapabilityGrantExpiry(req, now)
	if err != nil {
		return nil, err
	}

	constraints, err := normalizeAndValidateConstraints(req.Constraints)
	if err != nil {
		return nil, err
	}

	grantID, err := generateGuardID(capabilityGrantIDPrefix)
	if err != nil {
		return nil, err
	}

	grant := &CapabilityGrant{
		ID:          grantID,
		Version:     CapabilityGrantVersion,
		ProjectID:   authcred.ReadProjectID(s.projectRoot),
		Capability:  capability,
		Principal:   principal,
		PersonaRef:  personaRef,
		Role:        role,
		Lifetime:    req.Lifetime,
		Constraints: constraints,
		Reason:      strings.TrimSpace(req.Reason),
		IssuedBy:    strings.TrimSpace(signer.IssuedBy),
		IssuedAt:    now,
		ExpiresAt:   expiresAt,
		KeyID:       strings.TrimSpace(signer.KeyID),
	}

	if err := SignCapabilityGrant(grant, signer); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := saveCapabilityGrant(s.projectRoot, grant); err != nil {
		return nil, err
	}

	expiresStr := emptyValue
	if grant.ExpiresAt != nil {
		expiresStr = grant.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventCapabilityGrantIssue, grant.IssuedBy, map[string]any{
		"grant_id":    grant.ID,
		"capability":  grant.Capability,
		"principal":   grant.Principal,
		"persona_ref": grant.PersonaRef,
		"role":        grant.Role,
		"lifetime":    string(grant.Lifetime),
		"expires_at":  expiresStr,
		"key_id":      grant.KeyID,
		"reason":      grant.Reason,
	}); jErr != nil {
		return nil, errfmt.Newf("journal capability grant issue").Wrap(jErr)
	}

	return cloneCapabilityGrant(grant), nil
}

func rankCapabilityCandidates(grants []*CapabilityGrant, capability, principal, personaRef string, roles []string) []capabilityCandidate {
	candidates := make([]capabilityCandidate, 0, len(grants))
	for _, g := range grants {
		if g.Capability != capability {
			continue
		}
		matchedBy, prio := matchCapabilityTarget(g, principal, personaRef, roles)
		if matchedBy == emptyValue {
			continue
		}
		candidates = append(candidates, capabilityCandidate{
			grant:     g,
			matchedBy: matchedBy,
			priority:  prio,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		if !candidates[i].grant.IssuedAt.Equal(candidates[j].grant.IssuedAt) {
			return candidates[i].grant.IssuedAt.After(candidates[j].grant.IssuedAt)
		}
		return candidates[i].grant.ID < candidates[j].grant.ID
	})
	return candidates
}

func (s *CapabilityGrantStore) evaluateCapabilityCandidateLocked(
	g *CapabilityGrant,
	capability, principal string,
	authReq CapabilityAuthRequest,
	now time.Time,
) (string, *CapabilityConstraintError) {
	if sigErr := VerifyCapabilityGrantSignature(g, s.trustedKeys); sigErr != nil {
		return fmt.Sprintf("grant %s failed signature verification: %v", g.ID, sigErr), nil
	}
	if scopeErr := VerifyCapabilityGrant(g, s.projectRoot, s.trustedKeys); scopeErr != nil {
		return fmt.Sprintf("grant %s failed verification: %v", g.ID, scopeErr), nil
	}
	if _, revoked := s.revocations[g.ID]; revoked {
		return fmt.Sprintf("grant %s has been revoked", g.ID), nil
	}
	if !g.Lifetime.IsValid() {
		return fmt.Sprintf("grant %s has invalid lifetime %q", g.ID, g.Lifetime), nil
	}
	if g.Lifetime == LifetimeUntil && (g.ExpiresAt == nil || g.ExpiresAt.IsZero()) {
		return fmt.Sprintf("grant %s missing required expires_at", g.ID), nil
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt.UTC()) {
		return fmt.Sprintf("grant %s expired at %s", g.ID, g.ExpiresAt.UTC().Format(time.RFC3339)), nil
	}
	if g.Lifetime == LifetimeOnce {
		if _, consumed := s.consumptions[g.ID]; consumed {
			return fmt.Sprintf("one-time grant %s has already been consumed", g.ID), nil
		}
	}
	if authReq.ConstraintCheck != nil {
		if constraintErr := authReq.ConstraintCheck(cloneCapabilityGrant(g)); constraintErr != nil {
			cErr := &CapabilityConstraintError{
				GrantID:    g.ID,
				Capability: capability,
				Principal:  principal,
				Reason:     constraintErr.Error(),
				Cause:      constraintErr,
			}
			return fmt.Sprintf("grant %s constraint violation: %v", g.ID, constraintErr), cErr
		}
	}
	return emptyValue, nil
}

func (s *CapabilityGrantStore) consumeAndJournalGrantLocked(
	c capabilityCandidate,
	capability, principal, personaRef string,
	roles []string,
	authReq CapabilityAuthRequest,
	now time.Time,
) (*CapabilityAuthDecision, error) {
	g := c.grant
	consumed := false
	if g.Lifetime == LifetimeOnce {
		rec := CapabilityConsumption{
			GrantID:    g.ID,
			ConsumedBy: principal,
			ConsumedAt: now,
			RequestID:  strings.TrimSpace(authReq.RequestID),
		}
		s.consumptions[g.ID] = rec
		if saveErr := saveCapabilityConsumptions(s.projectRoot, s.consumptions); saveErr != nil {
			delete(s.consumptions, g.ID)
			return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, fmt.Sprintf("failed to persist one-time consumption (fail-closed): %v", saveErr))
		}
		consumed = true
	}

	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventCapabilityGrantUse, principal, map[string]any{
		"grant_id":    g.ID,
		"capability":  g.Capability,
		"principal":   principal,
		"persona_ref": personaRef,
		"matched_by":  c.matchedBy,
		"lifetime":    string(g.Lifetime),
		"consumed":    consumed,
		"request_id":  strings.TrimSpace(authReq.RequestID),
	}); jErr != nil {
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, fmt.Sprintf("failed to journal capability use (fail-closed): %v", jErr))
	}

	return &CapabilityAuthDecision{
		Grant:        cloneCapabilityGrant(g),
		MatchedBy:    c.matchedBy,
		Consumed:     consumed,
		AuthorizedAt: now,
	}, nil
}

// VerifyAndAuthorize performs fail-closed verification of a capability request:
//  1. Matches direct principal, persona inheritance, or role inheritance.
//  2. Verifies Ed25519 signature against trusted public keys.
//  3. Rejects revoked grants immediately.
//  4. Rejects expired grants.
//  5. Atomically consumes LifetimeOnce grants so a second use is always refused.
//
// When no valid grant matches, returns a structured *CapabilityDeniedError naming
// the missing capability and how to request it.
func (s *CapabilityGrantStore) VerifyAndAuthorize(ctx context.Context, authReq CapabilityAuthRequest) (*CapabilityAuthDecision, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	capability := strings.TrimSpace(authReq.Capability)
	principal := strings.TrimSpace(authReq.Principal)
	personaRef := strings.TrimSpace(authReq.PersonaRef)
	roles := normalizeStringSlice(authReq.Roles)

	if capability == emptyValue {
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, "capability name is required")
	}
	if principal == emptyValue && personaRef == emptyValue && len(roles) == 0 {
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, "caller identity (principal, persona_ref, or roles) is required")
	}

	now := authReq.Now.UTC()
	if authReq.Now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Reload revocation and consumption ledgers so a long-lived broker process
	// observes grants revoked or consumed by the operator CLI (separate store).
	if reloadErr := s.reloadAuthorizationLedgersLocked(); reloadErr != nil {
		reason := fmt.Sprintf("capability grant ledgers unreadable (fail-closed): %v", reloadErr)
		s.journalDenialBestEffort(capability, principal, personaRef, roles, authReq.RequestID, reason)
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, reason)
	}

	grants, err := loadAllCapabilityGrants(s.projectRoot)
	if err != nil {
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, fmt.Sprintf("capability grant store unreadable (fail-closed): %v", err))
	}
	if len(grants) == 0 {
		s.journalDenialBestEffort(capability, principal, personaRef, roles, authReq.RequestID, "no matching capability grant found")
		return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, "no matching capability grant found")
	}

	// Rank matching grants: direct principal > persona inheritance > role inheritance,
	// then newest IssuedAt descending, then ID ascending.
	candidates := rankCapabilityCandidates(grants, capability, principal, personaRef, roles)

	bestReason := "no matching capability grant found"
	var lastConstraintErr *CapabilityConstraintError
	for _, c := range candidates {
		denyReason, cErr := s.evaluateCapabilityCandidateLocked(c.grant, capability, principal, authReq, now)
		if denyReason != emptyValue {
			bestReason = denyReason
			if cErr != nil {
				lastConstraintErr = cErr
			}
			continue
		}
		return s.consumeAndJournalGrantLocked(c, capability, principal, personaRef, roles, authReq, now)
	}

	s.journalDenialBestEffort(capability, principal, personaRef, roles, authReq.RequestID, bestReason)
	if lastConstraintErr != nil {
		return nil, lastConstraintErr
	}
	return nil, newCapabilityDeniedError(capability, principal, personaRef, roles, bestReason)
}

// RevokeCapabilityGrant immediately revokes grantID, persists the revocation ledger
// atomically, and records the revocation in the guard journal.
func (s *CapabilityGrantStore) RevokeCapabilityGrant(grantID, revokedBy, reason string) (*CapabilityRevocation, error) {
	id := strings.TrimSpace(grantID)
	if id == emptyValue {
		return nil, errfmt.Errorf("grant_id is required")
	}
	actor := strings.TrimSpace(revokedBy)
	if actor == emptyValue {
		return nil, errfmt.Errorf("revoked_by is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := fileutil.ReadFile(capabilityGrantFilePath(s.projectRoot, id)); err != nil {
		return nil, errfmt.Newf("capability grant %s not found", id).Wrap(err)
	}

	rec := CapabilityRevocation{
		GrantID:   id,
		RevokedBy: actor,
		RevokedAt: time.Now().UTC(),
		Reason:    strings.TrimSpace(reason),
	}
	prev, hadPrev := s.revocations[id]
	s.revocations[id] = rec
	if err := saveCapabilityRevocations(s.projectRoot, s.revocations); err != nil {
		if hadPrev {
			s.revocations[id] = prev
		} else {
			delete(s.revocations, id)
		}
		return nil, errfmt.Newf("persist capability grant revocation %s", id).Wrap(err)
	}

	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventCapabilityGrantRevoke, actor, map[string]any{
		"grant_id": id,
		"reason":   rec.Reason,
	}); jErr != nil {
		return nil, errfmt.Newf("journal capability grant revoke %s", id).Wrap(jErr)
	}

	recCopy := rec
	return &recCopy, nil
}

// ListCapabilityGrants returns grants matching filter sorted deterministically
// (IssuedAt descending, ID ascending). Fails closed if any grant file is corrupt.
func (s *CapabilityGrantStore) ListCapabilityGrants(filter CapabilityGrantFilter) ([]*CapabilityGrant, error) {
	now := filter.Now.UTC()
	if filter.Now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	all, err := loadAllCapabilityGrants(s.projectRoot)
	if err != nil {
		return nil, err
	}

	capFilter := strings.TrimSpace(filter.Capability)
	prinFilter := strings.TrimSpace(filter.Principal)
	persFilter := strings.TrimSpace(filter.PersonaRef)
	roleFilter := strings.TrimSpace(filter.Role)

	out := make([]*CapabilityGrant, 0, len(all))
	for _, g := range all {
		if capFilter != emptyValue && g.Capability != capFilter {
			continue
		}
		if prinFilter != emptyValue && g.Principal != prinFilter {
			continue
		}
		if persFilter != emptyValue && g.PersonaRef != persFilter {
			continue
		}
		if roleFilter != emptyValue && !strings.EqualFold(g.Role, roleFilter) {
			continue
		}
		if !filter.IncludeRevoked {
			if _, revoked := s.revocations[g.ID]; revoked {
				continue
			}
		}
		if !filter.IncludeConsumed && g.Lifetime == LifetimeOnce {
			if _, consumed := s.consumptions[g.ID]; consumed {
				continue
			}
		}
		if !filter.IncludeExpired && g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt.UTC()) {
			continue
		}
		out = append(out, cloneCapabilityGrant(g))
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].IssuedAt.Equal(out[j].IssuedAt) {
			return out[i].IssuedAt.After(out[j].IssuedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// IsRevoked reports whether grantID is present in the revocation ledger.
func (s *CapabilityGrantStore) IsRevoked(grantID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.revocations[strings.TrimSpace(grantID)]
	return ok
}

// IsConsumed reports whether grantID has been consumed as a single-use grant.
func (s *CapabilityGrantStore) IsConsumed(grantID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.consumptions[strings.TrimSpace(grantID)]
	return ok
}

// reloadAuthorizationLedgersLocked refreshes in-memory revocation and consumption
// maps from disk. Caller must hold s.mu. Fail closed: a corrupt ledger is returned
// to the caller and the previous in-memory maps are left unchanged.
func (s *CapabilityGrantStore) reloadAuthorizationLedgersLocked() error {
	revs, err := loadCapabilityRevocations(s.projectRoot)
	if err != nil {
		return err
	}
	cons, err := loadCapabilityConsumptions(s.projectRoot)
	if err != nil {
		return err
	}
	s.revocations = revs
	s.consumptions = cons
	return nil
}

func (s *CapabilityGrantStore) journalDenialBestEffort(capability, principal, personaRef string, roles []string, requestID, reason string) {
	if _, err := AppendJournalEntry(s.projectRoot, journalEventCapabilityGrantDeny, principal, map[string]any{
		"capability":  capability,
		"principal":   principal,
		"persona_ref": personaRef,
		"roles":       roles,
		"request_id":  strings.TrimSpace(requestID),
		"reason":      reason,
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}

func newCapabilityDeniedError(capability, principal, personaRef string, roles []string, reason string) *CapabilityDeniedError {
	capName := strings.TrimSpace(capability)
	reqCmd := fmt.Sprintf(capabilityRequestCmdTemplate, capName)
	if capName == emptyValue {
		reqCmd = fmt.Sprintf(capabilityRequestCmdTemplate, "<capability>")
	}
	return &CapabilityDeniedError{
		Capability:     capName,
		Principal:      principal,
		PersonaRef:     personaRef,
		Roles:          append([]string(nil), roles...),
		Reason:         reason,
		RequestCommand: reqCmd,
	}
}

func matchCapabilityTarget(g *CapabilityGrant, principal, personaRef string, roles []string) (string, int) {
	if g == nil {
		return emptyValue, 0
	}
	if g.Principal != emptyValue && principal != emptyValue && g.Principal == principal {
		return CapabilityMatchPrincipal, 1
	}
	if g.PersonaRef != emptyValue && personaRef != emptyValue && g.PersonaRef == personaRef {
		return CapabilityMatchPersona, 2
	}
	if g.Role != emptyValue {
		for _, r := range roles {
			if strings.EqualFold(g.Role, r) {
				return CapabilityMatchRole, 3
			}
		}
	}
	return emptyValue, 0
}

func normalizeStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == emptyValue {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func normalizeAndValidateConstraints(raw map[string]any) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if err := validateConstraintMap(raw); err != nil {
		return nil, err
	}
	// Round-trip through JSON to guarantee canonical JSON-compatible types and deep copy.
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, errfmt.Newf("marshal capability constraints").Wrap(err)
	}
	var cloned map[string]any
	if err := json.Unmarshal(b, &cloned); err != nil {
		return nil, errfmt.Newf("unmarshal capability constraints").Wrap(err)
	}
	return cloned, nil
}

func validateConstraintMap(m map[string]any) error {
	for k, v := range m {
		if strings.TrimSpace(k) == emptyValue {
			return errfmt.Errorf("capability constraint key must not be empty")
		}
		if err := validateConstraintValue(k, v); err != nil {
			return err
		}
	}
	return nil
}

func validateConstraintValue(key string, v any) error {
	switch val := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return nil
	case float32:
		if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) {
			return errfmt.Errorf("capability constraint %q contains non-finite float", key)
		}
		return nil
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return errfmt.Errorf("capability constraint %q contains non-finite float", key)
		}
		return nil
	case []string:
		return nil
	case []any:
		for _, elem := range val {
			if err := validateConstraintValue(key, elem); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		return validateConstraintMap(val)
	default:
		return errfmt.Errorf("capability constraint %q has unsupported value type %T", key, v)
	}
}

func cloneCapabilityGrant(g *CapabilityGrant) *CapabilityGrant {
	if g == nil {
		return nil
	}
	cp := *g
	if g.ExpiresAt != nil {
		t := g.ExpiresAt.UTC()
		cp.ExpiresAt = &t
	}
	if len(g.Constraints) > 0 {
		if b, err := json.Marshal(g.Constraints); err == nil {
			var m map[string]any
			if json.Unmarshal(b, &m) == nil {
				cp.Constraints = m
			}
		}
	}
	return &cp
}

func saveCapabilityGrant(projectRoot string, g *CapabilityGrant) error {
	dir := CapabilityGrantsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create capability grants dir").Wrap(err)
	}
	data, err := json.MarshalIndent(g, emptyValue, capabilityJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal capability grant %s", g.ID).Wrap(err)
	}
	return fileutil.WriteFileAtomic(capabilityGrantFilePath(projectRoot, g.ID), data, paths.FilePerm600)
}

func loadAllCapabilityGrants(projectRoot string) ([]*CapabilityGrant, error) {
	dir := CapabilityGrantsDir(projectRoot)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("capability grant store: read dir %s", dir).Wrap(err)
	}

	grants := make([]*CapabilityGrant, 0, len(entries))
	for _, de := range entries {
		name := de.Name()
		if de.IsDir() || !strings.HasSuffix(name, capabilityGrantFileExt) {
			continue
		}
		if name == capabilityRevocationsFileName || name == capabilityConsumptionsFileName {
			continue
		}
		p := filepath.Join(dir, name)
		data, readErr := fileutil.ReadFile(p)
		if readErr != nil {
			return nil, errfmt.Newf("capability grant store: read %s", p).Wrap(readErr)
		}
		var g CapabilityGrant
		if unmarshalErr := json.Unmarshal(data, &g); unmarshalErr != nil {
			return nil, errfmt.Newf("capability grant store: corrupt grant file %s", p).Wrap(unmarshalErr)
		}
		grants = append(grants, &g)
	}
	return grants, nil
}

func loadCapabilityRevocations(projectRoot string) (map[string]CapabilityRevocation, error) {
	p := capabilityRevocationsPath(projectRoot)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]CapabilityRevocation), nil
		}
		return nil, errfmt.Newf("capability revocations: read %s", p).Wrap(err)
	}
	var out map[string]CapabilityRevocation
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errfmt.Newf("capability revocations: corrupt ledger %s", p).Wrap(err)
	}
	if out == nil {
		out = make(map[string]CapabilityRevocation)
	}
	return out, nil
}

func saveCapabilityRevocations(projectRoot string, revs map[string]CapabilityRevocation) error {
	dir := CapabilityGrantsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create capability grants dir").Wrap(err)
	}
	data, err := json.MarshalIndent(revs, emptyValue, capabilityJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal capability revocations").Wrap(err)
	}
	return fileutil.WriteFileAtomic(capabilityRevocationsPath(projectRoot), data, paths.FilePerm600)
}

func loadCapabilityConsumptions(projectRoot string) (map[string]CapabilityConsumption, error) {
	p := capabilityConsumptionsPath(projectRoot)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]CapabilityConsumption), nil
		}
		return nil, errfmt.Newf("capability consumptions: read %s", p).Wrap(err)
	}
	var out map[string]CapabilityConsumption
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errfmt.Newf("capability consumptions: corrupt ledger %s", p).Wrap(err)
	}
	if out == nil {
		out = make(map[string]CapabilityConsumption)
	}
	return out, nil
}

func saveCapabilityConsumptions(projectRoot string, cons map[string]CapabilityConsumption) error {
	dir := CapabilityGrantsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create capability grants dir").Wrap(err)
	}
	data, err := json.MarshalIndent(cons, emptyValue, capabilityJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal capability consumptions").Wrap(err)
	}
	return fileutil.WriteFileAtomic(capabilityConsumptionsPath(projectRoot), data, paths.FilePerm600)
}

// TrimCapabilityPrincipals trims the principal, persona reference, and role of a capability request.
func TrimCapabilityPrincipals(principal, personaRef, role string) (string, string, string) {
	return strings.TrimSpace(principal), strings.TrimSpace(personaRef), strings.TrimSpace(role)
}
