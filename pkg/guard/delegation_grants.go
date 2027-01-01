package guard

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DelegationGrantVersion is the current schema version for signed delegation grants.
	DelegationGrantVersion = 1

	// DelegationBundleSchema identifies portable signed delegation bundles.
	DelegationBundleSchema = "zqk_delegation_bundle_v1"

	// Delegation status values.
	DelegationStatusActive    = "active"
	DelegationStatusExpired   = "expired"
	DelegationStatusRevoked   = "revoked"
	DelegationStatusUntrusted = "untrusted"
	DelegationStatusInvalid   = "invalid"

	// Clear exit codes for `zqk grant verify`.
	DelegationExitValid         = 0
	DelegationExitInvalid       = 1
	DelegationExitExpired       = 2
	DelegationExitRevoked       = 3
	DelegationExitScopeMismatch = 4

	delegationGrantIDPrefix       = "DGR"
	delegationGrantsDirName       = "delegation_grants"
	delegationRevocationsFileName = "revocations.json"
	trustAnchorsFileName          = "trust_anchors.json"
	delegationGrantFileExt        = ".json"
	delegationIDRandBytes         = 4
	delegationPublicKeyHexLen     = ed25519.PublicKeySize * 2
	delegationJSONIndent          = "  "
	delegationWildcardClass       = "*"
	journalEventTrustAnchorAdd    = "trust_anchor_register"
	journalEventTrustAnchorRemove = "trust_anchor_remove"
	journalEventDelegationIssue   = "delegation_grant_issue"
	journalEventDelegationRevoke  = "delegation_grant_revoke"
	journalEventDelegationImport  = "delegation_grant_import"
	journalEventDelegationVerify  = "delegation_grant_verify"
)

// DelegationVerificationError is returned with a deterministic exit code when
// verifying a delegation grant fails.
type DelegationVerificationError struct {
	Code   int
	Status string
	Reason string
}

// Error implements error.
func (e *DelegationVerificationError) Error() string {
	return e.Reason
}

// ExitCode implements cliapp's exitCoder interface.
func (e *DelegationVerificationError) ExitCode() int {
	if e == nil || e.Code == 0 {
		return DelegationExitInvalid
	}
	return e.Code
}

// TrustAnchor represents an operator-registered Ed25519 public key in a kernel.
type TrustAnchor struct {
	KeyID        string    `json:"key_id"`
	PublicKey    string    `json:"public_key"`
	Label        string    `json:"label,omitempty"`
	RegisteredBy string    `json:"registered_by"`
	RegisteredAt time.Time `json:"registered_at"`
}

// DelegationGrant represents an operator-signed delegation authorizing a delegate
// seat or persona to issue instructions within allowed classes and explicit exclusions.
type DelegationGrant struct {
	ID                        string     `json:"id"`
	Version                   int        `json:"version"`
	Delegator                 string     `json:"delegator"`
	DelegateSeat              string     `json:"delegate_seat,omitempty"`
	DelegatePersona           string     `json:"delegate_persona,omitempty"`
	AllowedInstructionClasses []string   `json:"allowed_instruction_classes"`
	Exclusions                []string   `json:"exclusions,omitempty"`
	Reason                    string     `json:"reason,omitempty"`
	IssuedBy                  string     `json:"issued_by"`
	IssuedAt                  time.Time  `json:"issued_at"`
	ExpiresAt                 *time.Time `json:"expires_at,omitempty"`
	KeyID                     string     `json:"key_id"`
	Signature                 string     `json:"signature"`
}

type delegationGrantSignablePayload struct {
	ID                        string   `json:"id"`
	Version                   int      `json:"version"`
	Delegator                 string   `json:"delegator"`
	DelegateSeat              string   `json:"delegate_seat,omitempty"`
	DelegatePersona           string   `json:"delegate_persona,omitempty"`
	AllowedInstructionClasses []string `json:"allowed_instruction_classes"`
	Exclusions                []string `json:"exclusions,omitempty"`
	Reason                    string   `json:"reason,omitempty"`
	IssuedBy                  string   `json:"issued_by"`
	IssuedAt                  string   `json:"issued_at"`
	ExpiresAt                 string   `json:"expires_at,omitempty"`
	KeyID                     string   `json:"key_id"`
}

// DelegationRevocation records an explicit revocation of a delegation grant.
type DelegationRevocation struct {
	GrantID   string    `json:"grant_id"`
	RevokedBy string    `json:"revoked_by"`
	RevokedAt time.Time `json:"revoked_at"`
	Reason    string    `json:"reason,omitempty"`
}

// DelegationBundle is a portable, signed container for carrying a delegation grant
// from one kernel to another.
type DelegationBundle struct {
	Schema       string           `json:"schema"`
	Grant        *DelegationGrant `json:"grant"`
	ExportedAt   time.Time        `json:"exported_at"`
	SourceKernel string           `json:"source_kernel,omitempty"`
}

// IssueDelegationGrantRequest configures issuance of a new signed delegation grant.
type IssueDelegationGrantRequest struct {
	Delegator                 string
	DelegateSeat              string
	DelegatePersona           string
	AllowedInstructionClasses []string
	Exclusions                []string
	Reason                    string
	ExpiresAt                 *time.Time
	ExpiresIn                 time.Duration
	Now                       time.Time
}

// VerifyDelegationRequest configures verification of a delegation grant.
type VerifyDelegationRequest struct {
	GrantID          string
	Seat             string
	Persona          string
	InstructionClass string
	Now              time.Time
}

// DelegationVerificationResult describes the outcome of verifying a delegation grant.
type DelegationVerificationResult struct {
	Valid      bool                  `json:"valid"`
	ExitCode   int                   `json:"exit_code"`
	Status     string                `json:"status"`
	Reason     string                `json:"reason,omitempty"`
	Grant      *DelegationGrant      `json:"grant,omitempty"`
	Revocation *DelegationRevocation `json:"revocation,omitempty"`
	CheckedAt  time.Time             `json:"checked_at"`
}

// DelegationGrantFilter filters listed delegation grants.
type DelegationGrantFilter struct {
	DelegateSeat    string
	DelegatePersona string
	IncludeRevoked  bool
	IncludeExpired  bool
	Now             time.Time
}

// DelegationGrantStore manages signed delegation grants, revocations, and trust anchors.
type DelegationGrantStore struct {
	mu           sync.RWMutex
	projectRoot  string
	trustAnchors map[string]TrustAnchor
	trustedKeys  map[string]ed25519.PublicKey
	revocations  map[string]DelegationRevocation
}

// DelegationGrantsDir returns <projectRoot>/.zqk/guard/delegation_grants.
func DelegationGrantsDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), delegationGrantsDirName)
}

// TrustAnchorsPath returns <projectRoot>/.zqk/guard/trust_anchors.json.
func TrustAnchorsPath(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), trustAnchorsFileName)
}

func delegationGrantFilePath(projectRoot, grantID string) string {
	return filepath.Join(DelegationGrantsDir(projectRoot), grantID+delegationGrantFileExt)
}

func delegationRevocationsPath(projectRoot string) string {
	return filepath.Join(DelegationGrantsDir(projectRoot), delegationRevocationsFileName)
}

// ParseEd25519PublicKey parses a 64-char hex Ed25519 public key or PKIX PEM public key.
func ParseEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return nil, errfmt.Errorf("ed25519 public key is required")
	}
	if block, rest := pem.Decode([]byte(trimmed)); block != nil {
		_ = rest
		pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errfmt.Newf("parse PKIX ed25519 public key").Wrap(err)
		}
		pub, ok := pubAny.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("PEM key is not an ed25519 public key")
		}
		cp := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(cp, pub)
		return cp, nil
	}
	if len(trimmed) == delegationPublicKeyHexLen {
		rawBytes, err := hex.DecodeString(trimmed)
		if err != nil || len(rawBytes) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("invalid hex ed25519 public key")
		}
		return ed25519.PublicKey(rawBytes), nil
	}
	return nil, errfmt.Errorf("unsupported ed25519 public key format (expected 64-char hex or PKIX PEM)")
}

// LoadTrustAnchors reads the operator-registered trust anchors from projectRoot.
func LoadTrustAnchors(projectRoot string) (map[string]TrustAnchor, error) {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return nil, errfmt.Errorf("trust anchors: project root is required")
	}
	path := TrustAnchorsPath(root)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return map[string]TrustAnchor{}, nil
		}
		return nil, errfmt.Newf("read trust anchors %s", path).Wrap(err)
	}
	if strings.TrimSpace(string(data)) == emptyValue {
		return map[string]TrustAnchor{}, nil
	}
	var anchors map[string]TrustAnchor
	if err := json.Unmarshal(data, &anchors); err != nil {
		return nil, errfmt.Newf("parse trust anchors %s", path).Wrap(err)
	}
	if anchors == nil {
		anchors = map[string]TrustAnchor{}
	}
	return anchors, nil
}

func saveTrustAnchors(projectRoot string, anchors map[string]TrustAnchor) error {
	dir := GuardDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create guard dir").Wrap(err)
	}
	data, err := json.MarshalIndent(anchors, emptyValue, delegationJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal trust anchors").Wrap(err)
	}
	return fileutil.WriteFileAtomic(TrustAnchorsPath(projectRoot), data, paths.FilePerm600)
}

// RegisterTrustAnchor registers or updates an operator Ed25519 public key trust anchor in projectRoot.
func RegisterTrustAnchor(projectRoot, keyID, publicKeyInput, label, registeredBy string) (*TrustAnchor, error) {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return nil, errfmt.Errorf("register trust anchor: project root is required")
	}
	pub, err := ParseEd25519PublicKey(publicKeyInput)
	if err != nil {
		return nil, err
	}
	resolvedKeyID := strings.TrimSpace(keyID)
	if resolvedKeyID == emptyValue {
		resolvedKeyID = Ed25519KeyID(pub)
	}
	actor := strings.TrimSpace(registeredBy)
	if actor == emptyValue {
		actor = "operator"
	}

	anchors, err := LoadTrustAnchors(root)
	if err != nil {
		return nil, err
	}
	anchor := TrustAnchor{
		KeyID:        resolvedKeyID,
		PublicKey:    hex.EncodeToString(pub),
		Label:        strings.TrimSpace(label),
		RegisteredBy: actor,
		RegisteredAt: time.Now().UTC(),
	}
	anchors[resolvedKeyID] = anchor
	if err := saveTrustAnchors(root, anchors); err != nil {
		return nil, err
	}
	if _, jErr := AppendJournalEntry(root, journalEventTrustAnchorAdd, actor, map[string]any{
		"key_id": anchor.KeyID,
		"label":  anchor.Label,
	}); jErr != nil {
		return nil, errfmt.Newf("journal trust anchor registration").Wrap(jErr)
	}
	return &anchor, nil
}

// RemoveTrustAnchor removes a registered trust anchor by keyID from projectRoot.
func RemoveTrustAnchor(projectRoot, keyID, removedBy string) error {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return errfmt.Errorf("remove trust anchor: project root is required")
	}
	trimmedID := strings.TrimSpace(keyID)
	if trimmedID == emptyValue {
		return errfmt.Errorf("key_id is required")
	}
	anchors, err := LoadTrustAnchors(root)
	if err != nil {
		return err
	}
	if _, exists := anchors[trimmedID]; !exists {
		return errfmt.Errorf("trust anchor %s not found", trimmedID)
	}
	delete(anchors, trimmedID)
	if err := saveTrustAnchors(root, anchors); err != nil {
		return err
	}
	actor := strings.TrimSpace(removedBy)
	if actor == emptyValue {
		actor = "operator"
	}
	if _, jErr := AppendJournalEntry(root, journalEventTrustAnchorRemove, actor, map[string]any{
		"key_id": trimmedID,
	}); jErr != nil {
		return errfmt.Newf("journal trust anchor removal").Wrap(jErr)
	}
	return nil
}

// ListTrustAnchors returns all registered trust anchors sorted by KeyID.
func ListTrustAnchors(projectRoot string) ([]TrustAnchor, error) {
	anchors, err := LoadTrustAnchors(projectRoot)
	if err != nil {
		return nil, err
	}
	out := make([]TrustAnchor, 0, len(anchors))
	for _, a := range anchors {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].KeyID < out[j].KeyID
	})
	return out, nil
}

// NewDelegationGrantStore initializes a concurrency-safe delegation grant store backed by projectRoot.
func NewDelegationGrantStore(projectRoot string) (*DelegationGrantStore, error) {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		return nil, errfmt.Errorf("delegation grant store: project root is required")
	}
	anchors, err := LoadTrustAnchors(root)
	if err != nil {
		return nil, err
	}
	trustedKeys := make(map[string]ed25519.PublicKey, len(anchors))
	for keyID, anchor := range anchors {
		pub, parseErr := ParseEd25519PublicKey(anchor.PublicKey)
		if parseErr != nil {
			return nil, errfmt.Newf("trust anchor %s has invalid public key", keyID).Wrap(parseErr)
		}
		trustedKeys[keyID] = pub
	}
	revs, err := loadDelegationRevocations(root)
	if err != nil {
		return nil, err
	}
	return &DelegationGrantStore{
		projectRoot:  root,
		trustAnchors: anchors,
		trustedKeys:  trustedKeys,
		revocations:  revs,
	}, nil
}

func loadDelegationRevocations(projectRoot string) (map[string]DelegationRevocation, error) {
	path := delegationRevocationsPath(projectRoot)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return map[string]DelegationRevocation{}, nil
		}
		return nil, errfmt.Newf("read delegation revocations %s", path).Wrap(err)
	}
	if strings.TrimSpace(string(data)) == emptyValue {
		return map[string]DelegationRevocation{}, nil
	}
	var revs map[string]DelegationRevocation
	if err := json.Unmarshal(data, &revs); err != nil {
		return nil, errfmt.Newf("parse delegation revocations %s", path).Wrap(err)
	}
	if revs == nil {
		revs = map[string]DelegationRevocation{}
	}
	return revs, nil
}

func (g *DelegationGrant) signableBytes() ([]byte, error) {
	if g == nil {
		return nil, errfmt.Errorf("delegation grant is nil")
	}
	expiresAt := emptyValue
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() {
		expiresAt = g.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	payload := delegationGrantSignablePayload{
		ID:                        g.ID,
		Version:                   g.Version,
		Delegator:                 g.Delegator,
		DelegateSeat:              g.DelegateSeat,
		DelegatePersona:           g.DelegatePersona,
		AllowedInstructionClasses: g.AllowedInstructionClasses,
		Exclusions:                g.Exclusions,
		Reason:                    g.Reason,
		IssuedBy:                  g.IssuedBy,
		IssuedAt:                  g.IssuedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:                 expiresAt,
		KeyID:                     g.KeyID,
	}
	return json.Marshal(payload)
}

// SignDelegationGrant signs g in place using signer's Ed25519 private key.
func SignDelegationGrant(g *DelegationGrant, signer *CapabilityGrantSigner) error {
	if g == nil {
		return errfmt.Errorf("delegation grant is nil")
	}
	return signEd25519PayloadInto(signer, "delegation grant", g.ID, g.signableBytes, &g.KeyID, &g.Signature)
}

// VerifyDelegationGrantSignature verifies g's Ed25519 signature against trustedKeys.
func VerifyDelegationGrantSignature(g *DelegationGrant, trustedKeys map[string]ed25519.PublicKey) error {
	if g == nil {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: "delegation grant is nil"}
	}
	if strings.TrimSpace(g.Signature) == emptyValue {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("delegation grant %s is unsigned", g.ID)}
	}
	keyID := strings.TrimSpace(g.KeyID)
	if keyID == emptyValue {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("delegation grant %s is missing key_id", g.ID)}
	}
	pub, ok := trustedKeys[keyID]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusUntrusted, Reason: fmt.Sprintf("delegation grant %s signed by untrusted key %s (register trust anchor first)", g.ID, keyID)}
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(g.Signature))
	if err != nil {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("decode signature for delegation grant %s: %v", g.ID, err)}
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("delegation grant %s has invalid signature length %d", g.ID, len(sigBytes))}
	}
	payload, err := g.signableBytes()
	if err != nil {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("marshal signable delegation grant %s: %v", g.ID, err)}
	}
	if !ed25519.Verify(pub, payload, sigBytes) {
		return &DelegationVerificationError{Code: DelegationExitInvalid, Status: DelegationStatusInvalid, Reason: fmt.Sprintf("delegation grant %s failed ed25519 signature verification", g.ID)}
	}
	return nil
}

func normalizeInstructionClassList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if trimmed := strings.ToLower(strings.TrimSpace(raw)); trimmed != emptyValue {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	deduped := out[:0]
	for _, item := range out {
		if len(deduped) == 0 || deduped[len(deduped)-1] != item {
			deduped = append(deduped, item)
		}
	}
	return deduped
}

func generateDelegationGrantID(now time.Time) (string, error) {
	buf := make([]byte, delegationIDRandBytes)
	if _, err := rand.Read(buf); err != nil {
		return emptyValue, errfmt.Newf("generate delegation grant id").Wrap(err)
	}
	return fmt.Sprintf("%s-%d-%s", delegationGrantIDPrefix, now.UTC().UnixNano(), hex.EncodeToString(buf)), nil
}

// IssueDelegationGrant creates, signs, persists, and journals a new DelegationGrant.
func (s *DelegationGrantStore) IssueDelegationGrant(req IssueDelegationGrantRequest, signer *CapabilityGrantSigner) (*DelegationGrant, error) {
	if signer == nil {
		return nil, errfmt.Errorf("delegation grant signer is required")
	}
	delegator := strings.TrimSpace(req.Delegator)
	if delegator == emptyValue {
		delegator = strings.TrimSpace(signer.IssuedBy)
	}
	if delegator == emptyValue {
		return nil, errfmt.Errorf("delegator is required")
	}
	delegateSeat := strings.TrimSpace(req.DelegateSeat)
	delegatePersona := strings.TrimSpace(req.DelegatePersona)
	if delegateSeat == emptyValue && delegatePersona == emptyValue {
		return nil, errfmt.Errorf("at least one of delegate_seat or delegate_persona is required")
	}
	allowed := normalizeInstructionClassList(req.AllowedInstructionClasses)
	if len(allowed) == 0 {
		return nil, errfmt.Errorf("at least one allowed instruction class is required")
	}
	exclusions := normalizeInstructionClassList(req.Exclusions)

	now := req.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil && !req.ExpiresAt.IsZero() {
		exp := req.ExpiresAt.UTC()
		if !exp.After(now) {
			return nil, errfmt.Errorf("expires_at must be in the future")
		}
		expiresAt = &exp
	} else if req.ExpiresIn > 0 {
		exp := now.Add(req.ExpiresIn).UTC()
		expiresAt = &exp
	}

	id, err := generateDelegationGrantID(now)
	if err != nil {
		return nil, err
	}

	g := &DelegationGrant{
		ID:                        id,
		Version:                   DelegationGrantVersion,
		Delegator:                 delegator,
		DelegateSeat:              delegateSeat,
		DelegatePersona:           delegatePersona,
		AllowedInstructionClasses: allowed,
		Exclusions:                exclusions,
		Reason:                    strings.TrimSpace(req.Reason),
		IssuedBy:                  strings.TrimSpace(signer.IssuedBy),
		IssuedAt:                  now,
		ExpiresAt:                 expiresAt,
		KeyID:                     strings.TrimSpace(signer.KeyID),
	}
	if err := SignDelegationGrant(g, signer); err != nil {
		return nil, err
	}

	if err := s.saveDelegationGrant(g); err != nil {
		return nil, err
	}
	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventDelegationIssue, g.IssuedBy, map[string]any{
		"grant_id":                    g.ID,
		"delegator":                   g.Delegator,
		"delegate_seat":               g.DelegateSeat,
		"delegate_persona":            g.DelegatePersona,
		"allowed_instruction_classes": g.AllowedInstructionClasses,
		"exclusions":                  g.Exclusions,
		"key_id":                      g.KeyID,
	}); jErr != nil {
		return nil, errfmt.Newf("journal delegation grant issue").Wrap(jErr)
	}
	return g, nil
}

func (s *DelegationGrantStore) saveDelegationGrant(g *DelegationGrant) error {
	dir := DelegationGrantsDir(s.projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create delegation grants dir").Wrap(err)
	}
	data, err := json.MarshalIndent(g, emptyValue, delegationJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal delegation grant %s", g.ID).Wrap(err)
	}
	return fileutil.WriteFileAtomic(delegationGrantFilePath(s.projectRoot, g.ID), data, paths.FilePerm600)
}

// GetDelegationGrant loads a delegation grant by ID from disk.
func (s *DelegationGrantStore) GetDelegationGrant(grantID string) (*DelegationGrant, error) {
	trimmedID := strings.TrimSpace(grantID)
	if trimmedID == emptyValue {
		return nil, errfmt.Errorf("delegation grant id is required")
	}
	path := delegationGrantFilePath(s.projectRoot, trimmedID)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, errfmt.Errorf("delegation grant %s not found", trimmedID)
		}
		return nil, errfmt.Newf("read delegation grant %s", trimmedID).Wrap(err)
	}
	var g DelegationGrant
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, errfmt.Newf("parse delegation grant %s", trimmedID).Wrap(err)
	}
	return &g, nil
}

// ListDelegationGrants lists persisted delegation grants matching filter.
func (s *DelegationGrantStore) ListDelegationGrants(filter DelegationGrantFilter) ([]*DelegationGrant, error) {
	dir := DelegationGrantsDir(s.projectRoot)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return []*DelegationGrant{}, nil
		}
		return nil, errfmt.Newf("read delegation grants dir").Wrap(err)
	}
	now := filter.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*DelegationGrant, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, delegationGrantIDPrefix+"-") || !strings.HasSuffix(name, delegationGrantFileExt) {
			continue
		}
		data, readErr := fileutil.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			continue
		}
		var g DelegationGrant
		if jsonErr := json.Unmarshal(data, &g); jsonErr != nil {
			continue
		}
		if filter.DelegateSeat != emptyValue && !strings.EqualFold(g.DelegateSeat, strings.TrimSpace(filter.DelegateSeat)) {
			continue
		}
		if filter.DelegatePersona != emptyValue && !strings.EqualFold(g.DelegatePersona, strings.TrimSpace(filter.DelegatePersona)) {
			continue
		}
		if !filter.IncludeRevoked {
			if _, revoked := s.revocations[g.ID]; revoked {
				continue
			}
		}
		if !filter.IncludeExpired && g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt.UTC()) {
			continue
		}
		out = append(out, &g)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].IssuedAt.Before(out[j].IssuedAt)
	})
	return out, nil
}

// IsRevoked reports whether grantID has been revoked.
func (s *DelegationGrantStore) IsRevoked(grantID string) (DelegationRevocation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rev, ok := s.revocations[strings.TrimSpace(grantID)]
	return rev, ok
}

// RevokeDelegationGrant revokes grantID and persists the revocation ledger.
func (s *DelegationGrantStore) RevokeDelegationGrant(grantID, revokedBy, reason string) (*DelegationRevocation, error) {
	trimmedID := strings.TrimSpace(grantID)
	if trimmedID == emptyValue {
		return nil, errfmt.Errorf("delegation grant id is required")
	}
	if _, err := s.GetDelegationGrant(trimmedID); err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(revokedBy)
	if actor == emptyValue {
		actor = "operator"
	}
	rev := DelegationRevocation{
		GrantID:   trimmedID,
		RevokedBy: actor,
		RevokedAt: time.Now().UTC(),
		Reason:    strings.TrimSpace(reason),
	}

	s.mu.Lock()
	s.revocations[trimmedID] = rev
	data, err := json.MarshalIndent(s.revocations, emptyValue, delegationJSONIndent)
	if err == nil {
		if mkErr := fileutil.MkdirAll(DelegationGrantsDir(s.projectRoot), paths.DirPerm755); mkErr != nil {
			err = mkErr
		} else {
			err = fileutil.WriteFileAtomic(delegationRevocationsPath(s.projectRoot), data, paths.FilePerm600)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return nil, errfmt.Newf("persist delegation revocation %s", trimmedID).Wrap(err)
	}
	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventDelegationRevoke, actor, map[string]any{
		"grant_id": trimmedID,
		"reason":   rev.Reason,
	}); jErr != nil {
		return nil, errfmt.Newf("journal delegation revocation").Wrap(jErr)
	}
	return &rev, nil
}

// MatchesDelegate checks whether g applies to the given seat and/or persona.
func (g *DelegationGrant) MatchesDelegate(seat, persona string) bool {
	if g == nil {
		return false
	}
	trimmedSeat := strings.TrimSpace(seat)
	trimmedPersona := strings.TrimSpace(persona)
	if g.DelegateSeat != emptyValue {
		if trimmedSeat == emptyValue || !strings.EqualFold(g.DelegateSeat, trimmedSeat) {
			return false
		}
	}
	if g.DelegatePersona != emptyValue {
		if trimmedPersona == emptyValue || !strings.EqualFold(g.DelegatePersona, trimmedPersona) {
			return false
		}
	}
	return g.DelegateSeat != emptyValue || g.DelegatePersona != emptyValue
}

// AllowsInstructionClass checks whether class is allowed by g and not excluded.
// Explicit exclusions always override allowed classes (including "*").
func (g *DelegationGrant) AllowsInstructionClass(class string) (bool, string) {
	if g == nil {
		return false, "delegation grant is nil"
	}
	target := strings.ToLower(strings.TrimSpace(class))
	if target == emptyValue {
		return true, emptyValue
	}
	for _, ex := range g.Exclusions {
		norm := strings.ToLower(strings.TrimSpace(ex))
		if norm == target || norm == delegationWildcardClass {
			return false, fmt.Sprintf("instruction class %q is explicitly excluded by delegation %s", target, g.ID)
		}
	}
	for _, allowed := range g.AllowedInstructionClasses {
		norm := strings.ToLower(strings.TrimSpace(allowed))
		if norm == delegationWildcardClass || norm == target {
			return true, emptyValue
		}
	}
	return false, fmt.Sprintf("instruction class %q is not in allowed_instruction_classes of delegation %s", target, g.ID)
}

func (s *DelegationGrantStore) trustedKeysAndRevocation(grantID string) (map[string]ed25519.PublicKey, DelegationRevocation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	trusted := make(map[string]ed25519.PublicKey, len(s.trustedKeys))
	for k, v := range s.trustedKeys {
		trusted[k] = v
	}
	rev, revoked := s.revocations[grantID]
	return trusted, rev, revoked
}

func failDelegationVerification(res *DelegationVerificationResult, code int, status, reason string) (*DelegationVerificationResult, error) {
	vErr := &DelegationVerificationError{
		Code:   code,
		Status: status,
		Reason: reason,
	}
	res.ExitCode = vErr.Code
	res.Status = vErr.Status
	res.Reason = vErr.Reason
	return res, vErr
}

// VerifyDelegationGrant verifies a delegation grant against the kernel's registered
// trust anchors, revocation ledger, expiry, and optional seat/persona/instruction-class scope.
func (s *DelegationGrantStore) VerifyDelegationGrant(req VerifyDelegationRequest) (*DelegationVerificationResult, error) {
	now := req.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res := &DelegationVerificationResult{
		CheckedAt: now,
	}

	g, err := s.GetDelegationGrant(req.GrantID)
	if err != nil {
		return failDelegationVerification(res, DelegationExitInvalid, DelegationStatusInvalid, err.Error())
	}
	res.Grant = g

	trusted, rev, revoked := s.trustedKeysAndRevocation(g.ID)
	if sigErr := VerifyDelegationGrantSignature(g, trusted); sigErr != nil {
		if vErr, ok := sigErr.(*DelegationVerificationError); ok {
			return failDelegationVerification(res, vErr.Code, vErr.Status, vErr.Reason)
		}
		return failDelegationVerification(res, DelegationExitInvalid, DelegationStatusInvalid, sigErr.Error())
	}

	if revoked {
		res.Revocation = &rev
		return failDelegationVerification(res, DelegationExitRevoked, DelegationStatusRevoked, fmt.Sprintf("delegation grant %s was revoked by %s at %s", g.ID, rev.RevokedBy, rev.RevokedAt.UTC().Format(time.RFC3339)))
	}

	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt.UTC()) {
		return failDelegationVerification(res, DelegationExitExpired, DelegationStatusExpired, fmt.Sprintf("delegation grant %s expired at %s", g.ID, g.ExpiresAt.UTC().Format(time.RFC3339)))
	}

	if strings.TrimSpace(req.Seat) != emptyValue || strings.TrimSpace(req.Persona) != emptyValue {
		if !g.MatchesDelegate(req.Seat, req.Persona) {
			return failDelegationVerification(res, DelegationExitScopeMismatch, DelegationStatusInvalid, fmt.Sprintf("delegation grant %s does not match delegate seat=%q persona=%q", g.ID, req.Seat, req.Persona))
		}
	}

	if strings.TrimSpace(req.InstructionClass) != emptyValue {
		if ok, reason := g.AllowsInstructionClass(req.InstructionClass); !ok {
			return failDelegationVerification(res, DelegationExitScopeMismatch, DelegationStatusInvalid, reason)
		}
	}

	res.Valid = true
	res.ExitCode = DelegationExitValid
	res.Status = DelegationStatusActive
	return res, nil
}

// ExportDelegationBundle exports a signed delegation grant as a portable DelegationBundle.
func (s *DelegationGrantStore) ExportDelegationBundle(grantID, sourceKernel string) (*DelegationBundle, error) {
	g, err := s.GetDelegationGrant(grantID)
	if err != nil {
		return nil, err
	}
	return &DelegationBundle{
		Schema:       DelegationBundleSchema,
		Grant:        g,
		ExportedAt:   time.Now().UTC(),
		SourceKernel: strings.TrimSpace(sourceKernel),
	}, nil
}

// ImportDelegationBundle verifies a portable DelegationBundle against this kernel's
// registered trust anchors and persists the grant into this kernel's store.
func (s *DelegationGrantStore) ImportDelegationBundle(bundle *DelegationBundle, importedBy string, now time.Time) (*DelegationGrant, error) {
	if bundle == nil || bundle.Grant == nil {
		return nil, errfmt.Errorf("delegation bundle is missing grant")
	}
	if bundle.Schema != emptyValue && bundle.Schema != DelegationBundleSchema {
		return nil, errfmt.Errorf("unsupported delegation bundle schema %q", bundle.Schema)
	}
	g := bundle.Grant
	if strings.TrimSpace(g.ID) == emptyValue || !strings.HasPrefix(g.ID, delegationGrantIDPrefix+"-") {
		return nil, errfmt.Errorf("invalid delegation grant id %q", g.ID)
	}
	if strings.TrimSpace(g.Delegator) == emptyValue {
		return nil, errfmt.Errorf("delegation grant %s is missing delegator", g.ID)
	}
	if strings.TrimSpace(g.DelegateSeat) == emptyValue && strings.TrimSpace(g.DelegatePersona) == emptyValue {
		return nil, errfmt.Errorf("delegation grant %s is missing delegate_seat and delegate_persona", g.ID)
	}
	if len(g.AllowedInstructionClasses) == 0 {
		return nil, errfmt.Errorf("delegation grant %s has no allowed_instruction_classes", g.ID)
	}

	trusted, _, revoked := s.trustedKeysAndRevocation(g.ID)

	if sigErr := VerifyDelegationGrantSignature(g, trusted); sigErr != nil {
		return nil, sigErr
	}
	if revoked {
		return nil, &DelegationVerificationError{
			Code:   DelegationExitRevoked,
			Status: DelegationStatusRevoked,
			Reason: fmt.Sprintf("delegation grant %s is revoked in target kernel", g.ID),
		}
	}
	checkNow := now.UTC()
	if checkNow.IsZero() {
		checkNow = time.Now().UTC()
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !checkNow.Before(g.ExpiresAt.UTC()) {
		return nil, &DelegationVerificationError{
			Code:   DelegationExitExpired,
			Status: DelegationStatusExpired,
			Reason: fmt.Sprintf("delegation grant %s expired at %s", g.ID, g.ExpiresAt.UTC().Format(time.RFC3339)),
		}
	}

	if err := s.saveDelegationGrant(g); err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(importedBy)
	if actor == emptyValue {
		actor = "operator"
	}
	if _, jErr := AppendJournalEntry(s.projectRoot, journalEventDelegationImport, actor, map[string]any{
		"grant_id":      g.ID,
		"source_kernel": bundle.SourceKernel,
		"key_id":        g.KeyID,
	}); jErr != nil {
		return nil, errfmt.Newf("journal delegation grant import").Wrap(jErr)
	}
	return g, nil
}

// ApplicableDelegationsForSeat returns verified, active delegations that apply to
// seat and/or any of personas in this kernel.
func (s *DelegationGrantStore) ApplicableDelegationsForSeat(seat string, personas []string, now time.Time) ([]*DelegationVerificationResult, error) {
	all, err := s.ListDelegationGrants(DelegationGrantFilter{
		IncludeRevoked: false,
		IncludeExpired: false,
		Now:            now,
	})
	if err != nil {
		return nil, err
	}
	trimmedSeat := strings.TrimSpace(seat)
	normPersonas := make([]string, 0, len(personas))
	for _, p := range personas {
		if tp := strings.TrimSpace(p); tp != emptyValue {
			normPersonas = append(normPersonas, tp)
		}
	}

	out := make([]*DelegationVerificationResult, 0)
	for _, g := range all {
		if !matchesSeatOrAnyPersona(g, trimmedSeat, normPersonas) {
			continue
		}
		res, verErr := s.VerifyDelegationGrant(VerifyDelegationRequest{
			GrantID: g.ID,
			Now:     now,
		})
		if verErr != nil {
			// Include untrusted/invalid results only if we want seats to see trust status,
			// or skip? Returning the verification result with Valid=false lets the seat
			// know a delegation exists but lacks a trust anchor, or we can include Valid=true.
			// Actually, surfacing res (with Status="untrusted"/"active") is super informative!
			if res != nil {
				out = append(out, res)
			}
			continue
		}
		out = append(out, res)
	}
	return out, nil
}

func matchesSeatOrAnyPersona(g *DelegationGrant, seat string, personas []string) bool {
	if g == nil {
		return false
	}
	if g.DelegateSeat != emptyValue {
		if seat == emptyValue || !strings.EqualFold(g.DelegateSeat, seat) {
			return false
		}
	}
	if g.DelegatePersona != emptyValue {
		matched := slices.ContainsFunc(personas, func(p string) bool {
			return strings.EqualFold(g.DelegatePersona, p)
		})
		if !matched {
			return false
		}
	}
	return g.DelegateSeat != emptyValue || g.DelegatePersona != emptyValue
}

// OverrideInstructionClasses returns the delegation instruction classes that
// authorize a guard override.
func OverrideInstructionClasses(lifecycle bool) []string {
	classes := []string{"override", "object:override"}
	if lifecycle {
		classes = append(classes, "lifecycle:override")
	}
	return classes
}

// AuthorizeDelegationOverride checks whether seat (or any of personas) holds an active,
// verified delegation grant in projectRoot covering guard overrides.
func AuthorizeDelegationOverride(projectRoot, seat string, personas []string, lifecycle bool, now time.Time) (*DelegationGrant, error) {
	root := strings.TrimSpace(projectRoot)
	trimmedSeat := strings.TrimSpace(seat)
	if root == emptyValue || (trimmedSeat == emptyValue && len(personas) == 0) {
		return nil, nil
	}
	store, err := NewDelegationGrantStore(root)
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	results, err := store.ApplicableDelegationsForSeat(trimmedSeat, personas, now)
	if err != nil {
		return nil, err
	}
	classes := OverrideInstructionClasses(lifecycle)
	for _, res := range results {
		if res == nil || !res.Valid || res.Grant == nil {
			continue
		}
		if grantAllowsAnyOverrideClass(res.Grant, classes) {
			return res.Grant, nil
		}
	}
	return nil, nil
}

func grantAllowsAnyOverrideClass(g *DelegationGrant, classes []string) bool {
	if g == nil {
		return false
	}
	for _, ex := range g.Exclusions {
		norm := strings.ToLower(strings.TrimSpace(ex))
		if norm == delegationWildcardClass || slices.Contains(classes, norm) {
			return false
		}
	}
	for _, cls := range classes {
		if ok, reason := g.AllowsInstructionClass(cls); ok && reason == emptyValue {
			return true
		}
	}
	return false
}
