package authcred

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// MCPDelegationTokenPrefix identifies a domain-separated v1 HMAC-SHA256 MCP delegation proof.
	// Distinct from CredentialEnvelopePrefix so delegation proofs and credential envelopes cannot be substituted.
	MCPDelegationTokenPrefix = "zqkdel.v1." //nolint:gosec // G101: format prefix identifier, not a credential
	// MCPDelegationTokenVersion is the current signed MCP delegation schema version.
	MCPDelegationTokenVersion = "v1"
	// DefaultMCPDelegationTTL is the default lifetime for ephemeral MCP CLI-bridge delegation proofs.
	DefaultMCPDelegationTTL = 5 * time.Minute
	// MaxMCPDelegationTTL bounds the maximum accepted lifetime for an MCP delegation proof.
	MaxMCPDelegationTTL = 15 * time.Minute

	delegationClockSkew = 1 * time.Minute
)

// MCPDelegationToken is the signed payload propagated from an MCP server to a CLI-bridge subprocess.
type MCPDelegationToken struct {
	Version         string   `json:"version"`
	AccountID       string   `json:"account_id"`
	Roles           []string `json:"roles,omitempty"`
	Permissions     []string `json:"permissions,omitempty"`
	PersonaID       string   `json:"persona_ref,omitempty"`
	ProjectID       string   `json:"project_id,omitempty"`
	ProjectRootHash string   `json:"project_root_hash,omitempty"`
	ParentPID       int      `json:"parent_pid,omitempty"`
	IssuedAt        string   `json:"issued_at"`
	ExpiresAt       string   `json:"expires_at"`
}

// SignMCPDelegationToken mints a short-lived, project-bound HMAC-SHA256 delegation proof for secCtx
// using the workstation's out-of-tree credential signing key.
func SignMCPDelegationToken(projectRoot string, secCtx *pkgctx.SecurityContext, parentPID int, ttl time.Duration) (string, error) {
	if secCtx == nil || strings.TrimSpace(secCtx.AccountID) == "" {
		return "", errfmt.Errorf("cannot sign MCP delegation token without account_id")
	}
	if ttl <= 0 {
		ttl = DefaultMCPDelegationTTL
	}
	if ttl > MaxMCPDelegationTTL {
		ttl = MaxMCPDelegationTTL
	}
	key, err := EnsureCredentialSigningKey()
	if err != nil {
		return "", err
	}

	trimmedRoot := strings.TrimSpace(projectRoot)
	var projectID string
	if trimmedRoot != "" {
		projectID = ReadProjectID(trimmedRoot)
	}

	now := time.Now().UTC()
	payload := MCPDelegationToken{
		Version:         MCPDelegationTokenVersion,
		AccountID:       strings.TrimSpace(secCtx.AccountID),
		Roles:           slices.Clone(secCtx.Roles),
		Permissions:     slices.Clone(secCtx.Permissions),
		PersonaID:       strings.TrimSpace(secCtx.PersonaID),
		ProjectID:       projectID,
		ProjectRootHash: ProjectRootHash(trimmedRoot),
		ParentPID:       parentPID,
		IssuedAt:        now.Format(time.RFC3339),
		ExpiresAt:       now.Add(ttl).Format(time.RFC3339),
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", errfmt.Newf("marshal MCP delegation token").Wrap(err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sigB64 := base64.RawURLEncoding.EncodeToString(computeDelegationMAC(key, payloadB64))
	return MCPDelegationTokenPrefix + payloadB64 + "." + sigB64, nil
}

// VerifyMCPDelegationToken verifies the HMAC-SHA256 signature, expiration, lifetime bounds,
// and project binding of an MCP delegation token. Fails closed on any mismatch or missing key.
func VerifyMCPDelegationToken(raw, projectRoot string) (MCPDelegationToken, error) {
	payloadB64, sigB64, err := splitMCPDelegationToken(raw)
	if err != nil {
		return MCPDelegationToken{}, err
	}

	key, err := LoadCredentialSigningKey()
	if err != nil {
		return MCPDelegationToken{}, fmt.Errorf("MCP delegation verification failed: %w: %v", ErrSigningKeyUnavailable, err)
	}
	gotSig, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil {
		return MCPDelegationToken{}, fmt.Errorf("MCP delegation verification failed: %w (invalid signature encoding)", ErrCredentialSignatureInvalid)
	}
	if !hmac.Equal(gotSig, computeDelegationMAC(key, payloadB64)) {
		return MCPDelegationToken{}, fmt.Errorf("MCP delegation verification failed: %w", ErrCredentialSignatureInvalid)
	}

	payloadBytes, err := base64.RawURLEncoding.Strict().DecodeString(payloadB64)
	if err != nil {
		return MCPDelegationToken{}, errfmt.Errorf("MCP delegation verification failed: invalid payload encoding")
	}
	var tok MCPDelegationToken
	if err := json.Unmarshal(payloadBytes, &tok); err != nil {
		return MCPDelegationToken{}, errfmt.Newf("MCP delegation verification failed: malformed payload").Wrap(err)
	}
	if err := validateDelegationClaims(tok, projectRoot, time.Now().UTC()); err != nil {
		return MCPDelegationToken{}, err
	}
	return tok, nil
}

func splitMCPDelegationToken(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, MCPDelegationTokenPrefix) {
		return "", "", errfmt.Errorf("token is not a signed v1 MCP delegation proof")
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != credentialPartCount || parts[0] != "zqkdel" || parts[1] != MCPDelegationTokenVersion {
		return "", "", errfmt.Errorf("malformed MCP delegation token")
	}
	return parts[2], parts[3], nil
}

func validateDelegationClaims(tok MCPDelegationToken, projectRoot string, now time.Time) error {
	if tok.Version != MCPDelegationTokenVersion || strings.TrimSpace(tok.AccountID) == "" {
		return errfmt.Errorf("MCP delegation verification failed: incomplete token fields")
	}
	if tok.IssuedAt == "" || tok.ExpiresAt == "" {
		return errfmt.Errorf("MCP delegation verification failed: missing issued_at or expires_at")
	}
	issued, err := time.Parse(time.RFC3339, tok.IssuedAt)
	if err != nil {
		return errfmt.Newf("MCP delegation verification failed: invalid issued_at").Wrap(err)
	}
	expires, err := time.Parse(time.RFC3339, tok.ExpiresAt)
	if err != nil {
		return errfmt.Newf("MCP delegation verification failed: invalid expires_at").Wrap(err)
	}
	if issued.After(now.Add(delegationClockSkew)) {
		return errfmt.Errorf("MCP delegation verification failed: issued_at is in the future")
	}
	if !expires.After(issued) || expires.Sub(issued) > MaxMCPDelegationTTL {
		return errfmt.Errorf("MCP delegation verification failed: invalid token lifetime")
	}
	if now.After(expires) {
		return errfmt.Errorf("MCP delegation verification failed: token expired at %s", tok.ExpiresAt)
	}
	return verifyDelegationProjectBinding(tok, projectRoot)
}

func verifyDelegationProjectBinding(tok MCPDelegationToken, projectRoot string) error {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == "" {
		return nil
	}
	if tok.ProjectID == "" && tok.ProjectRootHash == "" {
		return errfmt.Errorf("MCP delegation verification failed: token lacks project binding")
	}
	if tok.ProjectID != "" {
		localID := ReadProjectID(trimmedRoot)
		if localID == "" || !hmac.Equal([]byte(tok.ProjectID), []byte(localID)) {
			return fmt.Errorf("MCP delegation verification failed: %w", ErrProjectIdentityMismatch)
		}
	}
	if tok.ProjectRootHash != "" {
		wantHash := ProjectRootHash(trimmedRoot)
		if wantHash == "" || !hmac.Equal([]byte(tok.ProjectRootHash), []byte(wantHash)) {
			return fmt.Errorf("MCP delegation verification failed: %w", ErrProjectRootMismatch)
		}
	}
	return nil
}

func computeDelegationMAC(key []byte, payloadB64 string) []byte {
	mac := hmac.New(sha256.New, key)
	if _, err := mac.Write([]byte(MCPDelegationTokenPrefix + payloadB64)); err != nil {
		return nil
	}
	return mac.Sum(nil)
}
