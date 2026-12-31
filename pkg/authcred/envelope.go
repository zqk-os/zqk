package authcred

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// CredentialEnvelopePrefix identifies a v1 HMAC-SHA256 signed credential envelope.
	CredentialEnvelopePrefix = "zqkcred.v1." //nolint:gosec // format prefix identifier, not a credential
	// CredentialEnvelopeVersion is the current signed credential schema version.
	CredentialEnvelopeVersion = "v1"

	// ProjectIDPrefix identifies a stable kernel project identifier persisted in .zqk/project_id.
	ProjectIDPrefix = "zqkproj-"

	credentialSigningKeyDir  = "keystore"
	credentialSigningKeyFile = "cred_signing.key"
	credentialSigningKeySize = 32
	projectIDRandomBytes     = 16
	credentialPartCount      = 4
	unsafeWriteMask          = 0o022
)

var (
	// ErrProjectIdentityMismatch signals that a credential envelope's project_id does not match this project.
	ErrProjectIdentityMismatch = errors.New("project identity mismatch")
	// ErrProjectRootMismatch signals that a legacy path-bound credential envelope's project_root_hash does not match this directory.
	ErrProjectRootMismatch = errors.New("project root mismatch")
	// ErrSigningKeyUnavailable signals that the out-of-tree credential signing key could not be loaded.
	ErrSigningKeyUnavailable = errors.New("out-of-tree signing key unavailable")
	// ErrCredentialSignatureInvalid signals that the credential envelope's HMAC signature did not verify.
	ErrCredentialSignatureInvalid = errors.New("invalid credential signature")
)

// CredentialEnvelope is the signed payload stored inside .zqk/credentials.
type CredentialEnvelope struct {
	Version         string `json:"version"`
	AccountID       string `json:"account_id"`
	ProjectID       string `json:"project_id,omitempty"`
	ProjectRootHash string `json:"project_root_hash,omitempty"`
	IssuedAt        string `json:"issued_at"`
	ExpiresAt       string `json:"expires_at,omitempty"`
}

// CredentialSigningKeyPath returns the out-of-tree signing key path under $HOME/.zqk/keystore/.
func CredentialSigningKeyPath() (string, error) {
	home, err := fileutil.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errfmt.Newf("resolve user home directory for credential signing key").Wrap(err)
	}
	return filepath.Join(home, paths.ProjectDataDir, credentialSigningKeyDir, credentialSigningKeyFile), nil
}

// HasCredentialSigningKey reports whether the out-of-tree credential signing key exists.
func HasCredentialSigningKey() bool {
	keyPath, err := CredentialSigningKeyPath()
	if err != nil {
		return false
	}
	return fileutil.IsRegularFile(keyPath)
}

// LoadCredentialSigningKey loads the out-of-tree 32-byte HMAC signing key without creating it.
func LoadCredentialSigningKey() ([]byte, error) {
	keyPath, err := CredentialSigningKeyPath()
	if err != nil {
		return nil, err
	}
	raw, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, errfmt.Newf("read credential signing key %s", keyPath).Wrap(err)
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(decoded) < credentialSigningKeySize {
		return nil, errfmt.Errorf("invalid credential signing key at %s", keyPath)
	}
	return decoded, nil
}

// EnsureCredentialSigningKey loads the out-of-tree signing key or generates a fresh 256-bit key
// with 0600 permissions inside a 0700 directory.
func EnsureCredentialSigningKey() ([]byte, error) {
	if key, err := LoadCredentialSigningKey(); err == nil {
		return key, nil
	}
	return RotateCredentialSigningKey()
}

// RotateCredentialSigningKey generates and writes a fresh 256-bit HMAC signing key at
// $HOME/.zqk/keystore/cred_signing.key with 0600 permissions inside a 0700 directory.
// Callers must only invoke this directly for initial provisioning or explicit keystore reissue.
func RotateCredentialSigningKey() ([]byte, error) {
	keyPath, err := CredentialSigningKeyPath()
	if err != nil {
		return nil, err
	}
	if err := fileutil.MkdirAll(filepath.Dir(keyPath), paths.DirPerm700); err != nil {
		return nil, errfmt.Newf("create credential keystore directory").Wrap(err)
	}
	key := make([]byte, credentialSigningKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, errfmt.Newf("generate credential signing key").Wrap(err)
	}
	encoded := hex.EncodeToString(key) + "\n"
	if err := fileutil.WriteSecureFile(keyPath, []byte(encoded)); err != nil {
		return nil, errfmt.Newf("write credential signing key %s", keyPath).Wrap(err)
	}
	return key, nil
}

// IsValidProjectID reports whether id matches the canonical zqkproj-<32-hex> format.
func IsValidProjectID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if !strings.HasPrefix(trimmed, ProjectIDPrefix) {
		return false
	}
	suffix := strings.TrimPrefix(trimmed, ProjectIDPrefix)
	if len(suffix) != projectIDRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

// GenerateProjectID mints a new cryptographically random stable project identifier.
func GenerateProjectID() (string, error) {
	buf := make([]byte, projectIDRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errfmt.Newf("generate project id").Wrap(err)
	}
	return ProjectIDPrefix + hex.EncodeToString(buf), nil
}

// ReadProjectID reads and validates the persisted stable project ID from <projectRoot>/.zqk/project_id.
// Returns "" if missing, unreadable, or malformed.
func ReadProjectID(projectRoot string) string {
	idPath := paths.ProjectIDPath(strings.TrimSpace(projectRoot))
	if idPath == "" || !fileutil.IsRegularFile(idPath) {
		return ""
	}
	data, err := fileutil.ReadFile(idPath)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(data))
	if !IsValidProjectID(id) {
		return ""
	}
	return id
}

// WriteProjectID atomically writes a validated project ID to <projectRoot>/.zqk/project_id with 0600 permissions.
func WriteProjectID(projectRoot, projectID string) error {
	idPath := paths.ProjectIDPath(strings.TrimSpace(projectRoot))
	if idPath == "" {
		return errfmt.Errorf("cannot write project_id for empty project root")
	}
	projectID = strings.TrimSpace(projectID)
	if !IsValidProjectID(projectID) {
		return errfmt.Errorf("invalid project_id %q (expected %s<32-hex>)", projectID, ProjectIDPrefix)
	}
	if err := fileutil.EnsureDir(filepath.Dir(idPath)); err != nil {
		return errfmt.Newf("ensure project data directory for project_id").Wrap(err)
	}
	if err := fileutil.WriteSecureFile(idPath, []byte(projectID+"\n")); err != nil {
		return errfmt.Newf("write project_id %s", idPath).Wrap(err)
	}
	return nil
}

// EnsureProjectID returns the workspace's stable project ID, minting and persisting one at
// <projectRoot>/.zqk/project_id if none exists yet.
func EnsureProjectID(projectRoot string) (string, error) {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return "", nil
	}
	if existing := ReadProjectID(projectRoot); existing != "" {
		return existing, nil
	}
	id, err := GenerateProjectID()
	if err != nil {
		return "", err
	}
	if err := WriteProjectID(projectRoot, id); err != nil {
		return "", err
	}
	return id, nil
}

// ProjectRootHash computes the canonical SHA-256 hex binding for a workspace root.
func ProjectRootHash(projectRoot string) string {
	canon := canonDir(projectRoot)
	if canon == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(canon))
	return SanitizeDigest(hex.EncodeToString(sum[:]))
}

// IsSignedCredentialEnvelope reports whether raw carries the v1 signed envelope prefix.
func IsSignedCredentialEnvelope(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), CredentialEnvelopePrefix)
}

func splitSignedCredentialEnvelope(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if !IsSignedCredentialEnvelope(raw) {
		return "", "", errfmt.Errorf("credential is not a signed v1 envelope")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != credentialPartCount || parts[0] != "zqkcred" || parts[1] != CredentialEnvelopeVersion {
		return "", "", errfmt.Errorf("malformed signed credential envelope")
	}
	return parts[2], parts[3], nil
}

// InspectCredentialEnvelopeUnverified parses the payload metadata of a signed v1 envelope WITHOUT
// verifying its HMAC signature or project binding. Callers must NEVER use this for authentication;
// it is intended strictly for diagnostics, --dry-run previews, and audit diffing.
func InspectCredentialEnvelopeUnverified(raw string) (CredentialEnvelope, error) {
	payloadB64, _, err := splitSignedCredentialEnvelope(raw)
	if err != nil {
		return CredentialEnvelope{}, err
	}
	payloadBytes, err := base64.RawURLEncoding.Strict().DecodeString(payloadB64)
	if err != nil {
		return CredentialEnvelope{}, errfmt.Errorf("invalid payload encoding")
	}
	var env CredentialEnvelope
	if err := json.Unmarshal(payloadBytes, &env); err != nil {
		return CredentialEnvelope{}, errfmt.Newf("malformed payload").Wrap(err)
	}
	return env, nil
}

// RecoveryHintForCredentialError returns an actionable CLI recovery hint when err represents
// a credential project/root mismatch, missing signing key, or signature verification failure.
// Inside a container or shared mount, it suppresses destructive host-wide rebind/reissue commands
// and directs the operator to per-seat API key authentication.
func RecoveryHintForCredentialError(err error) string {
	return RecoveryHintForCredentialErrorInContext(err, isContainerEnvironment())
}

// RecoveryHintForCredentialErrorInContext formats the recovery hint for either a container/shared-mount
// context (suppressing destructive host-wide rebind/reissue commands) or a local host context.
func RecoveryHintForCredentialErrorInContext(err error, inContainerOrShared bool) string {
	if err == nil {
		return ""
	}
	if inContainerOrShared {
		switch {
		case errors.Is(err, ErrProjectRootMismatch), errors.Is(err, ErrProjectIdentityMismatch):
			return secondHostSeatCredentialHint + "; do not run host-wide auth rebind from inside a container or shared mount"
		case errors.Is(err, ErrSigningKeyUnavailable), errors.Is(err, ErrCredentialSignatureInvalid):
			return secondHostSeatCredentialHint + "; do not run host-wide auth rebind or keystore reissue from inside a container or shared mount, as that would invalidate the host kernel credentials"
		default:
			return ""
		}
	}

	dryRunCmd := paths.CLIUsage("auth", "rebind", "--dry-run")
	confirmCmd := paths.CLIUsage("auth", "rebind", "--confirm")
	reissueCmd := paths.CLIUsage("auth", "rebind", "--reissue-keystore", "--confirm")
	switch {
	case errors.Is(err, ErrProjectRootMismatch):
		return fmt.Sprintf("if this repository was renamed or moved, run '%s' to inspect and '%s' to rebind credentials to a stable project ID", dryRunCmd, confirmCmd)
	case errors.Is(err, ErrProjectIdentityMismatch):
		return fmt.Sprintf("if you intentionally cloned or relocated this repository and are authorized for this workspace, run '%s' to inspect and '%s' to rebind credentials", dryRunCmd, confirmCmd)
	case errors.Is(err, ErrSigningKeyUnavailable):
		return fmt.Sprintf("%s; WARNING: only on the host that owns the kernel if the out-of-tree signing key was lost, run '%s' to inspect and '%s' to rebind, or '%s' for keystore disaster recovery. %s", secondHostSeatCredentialHint, dryRunCmd, confirmCmd, reissueCmd, rebindInvalidatesOtherHoldersHint)
	case errors.Is(err, ErrCredentialSignatureInvalid):
		return fmt.Sprintf("%s; WARNING: only on the host that owns the kernel if this repository was cloned from another host or the keystore was rotated, run '%s' to inspect and '%s' to rebind credentials. %s", secondHostSeatCredentialHint, dryRunCmd, confirmCmd, rebindInvalidatesOtherHoldersHint)
	default:
		return ""
	}
}

func isContainerEnvironment() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := fileutil.Stat(marker); err == nil {
			return true
		}
	}
	for _, envKey := range []string{"container", "ZQK_CONTAINER", "REMOTE_CONTAINERS", "KUBERNETES_SERVICE_HOST", "CODESPACES"} {
		if strings.TrimSpace(os.Getenv(envKey)) != "" {
			return true
		}
	}
	return false
}

// secondHostSeatCredentialHint points a host that cannot verify the shared project
// credentials at the per-seat API key path, which does not use the signing key.
var secondHostSeatCredentialHint = "if this is a second host or container that shares this project directory, authenticate with a per-seat API key instead: on the host that owns the kernel, issue one for a non-admin seat account with '" +
	paths.CLIUsage("keystore", "issue", "--account-id", "ACC-AGENT-<SEAT>", "--title", "<title>", "--no-seating-file") + "', give this host only that key, and set " + zqkenv.APIKey().Name() + " to it here " +
	"(see docs/guides/AUTHENTICATION_CREDENTIAL_AND_SEAT_SECURITY_GUIDE.md, section 'Second host or container access with a per-seat credential')"

// rebindInvalidatesOtherHoldersHint states how rebinding affects other holders of the shared credentials.
var rebindInvalidatesOtherHoldersHint = "Rebinding rewrites the shared .zqk/credentials and signs it with this host's signing key, so any other host that verifies it with a different signing key, including the host that owns the kernel, can no longer verify it. " +
	"'" + paths.CLIUsage("auth", "rebind", "--reissue-keystore", "--confirm") + "' also replaces the workstation signing key ~/.zqk/keystore/cred_signing.key, which invalidates signed credentials of other repositories on this workstation that used the previous key"

// SignCredentialEnvelope signs accountID (bound to the stable project ID when projectRoot is non-empty)
// using the out-of-tree HMAC-SHA256 signing key.
func SignCredentialEnvelope(projectRoot, accountID string, ttl time.Duration) (string, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errfmt.Errorf("cannot sign credential envelope with empty account_id")
	}
	key, err := EnsureCredentialSigningKey()
	if err != nil {
		return "", err
	}
	var projectID string
	if strings.TrimSpace(projectRoot) != "" {
		projectID, err = EnsureProjectID(projectRoot)
		if err != nil {
			return "", err
		}
	}
	now := time.Now().UTC()
	env := CredentialEnvelope{
		Version:         CredentialEnvelopeVersion,
		AccountID:       accountID,
		ProjectID:       projectID,
		ProjectRootHash: ProjectRootHash(projectRoot),
		IssuedAt:        now.Format(time.RFC3339),
	}
	if ttl != 0 {
		env.ExpiresAt = now.Add(ttl).Format(time.RFC3339)
	}
	payloadBytes, err := json.Marshal(env)
	if err != nil {
		return "", errfmt.Newf("marshal credential envelope").Wrap(err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := computeEnvelopeMAC(key, payloadB64)
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)
	return CredentialEnvelopePrefix + payloadB64 + "." + sigB64, nil
}

// WriteSignedCredential signs accountID and atomically writes the envelope with 0600 permissions.
func WriteSignedCredential(path, projectRoot, accountID string, ttl time.Duration) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errfmt.Errorf("cannot write signed credential to empty path")
	}
	token, err := SignCredentialEnvelope(projectRoot, accountID, ttl)
	if err != nil {
		return err
	}
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return errfmt.Newf("ensure credential directory").Wrap(err)
	}
	if err := fileutil.WriteSecureFile(path, []byte(token+"\n")); err != nil {
		return errfmt.Newf("write signed credential %s", path).Wrap(err)
	}
	credTokens.Delete(path)
	return nil
}

// VerifyCredentialEnvelope verifies the HMAC-SHA256 signature, expiration, and project binding
// of a signed credential envelope. Fails closed on any mismatch or missing signing key.
//
// Binding rules when projectRoot is non-empty:
//   - Project-ID-bound envelopes (ProjectID != "") must match <projectRoot>/.zqk/project_id,
//     surviving directory rename/relocation while rejecting cross-project replay.
//   - Legacy path-bound envelopes (ProjectID == "" && ProjectRootHash != "") must match
//     ProjectRootHash(projectRoot), surfacing an actionable rebind hint on mismatch.
func VerifyCredentialEnvelope(raw, projectRoot string) (CredentialEnvelope, error) {
	payloadB64, sigB64, err := splitSignedCredentialEnvelope(raw)
	if err != nil {
		return CredentialEnvelope{}, err
	}

	key, err := LoadCredentialSigningKey()
	if err != nil {
		return CredentialEnvelope{}, fmt.Errorf("credential verification failed: %w: %v", ErrSigningKeyUnavailable, err)
	}
	gotSig, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil {
		return CredentialEnvelope{}, fmt.Errorf("credential verification failed: %w (invalid signature encoding)", ErrCredentialSignatureInvalid)
	}
	wantSig := computeEnvelopeMAC(key, payloadB64)
	if !hmac.Equal(gotSig, wantSig) {
		return CredentialEnvelope{}, fmt.Errorf("credential verification failed: %w (possible tampering or foreign host keystore)", ErrCredentialSignatureInvalid)
	}

	payloadBytes, err := base64.RawURLEncoding.Strict().DecodeString(payloadB64)
	if err != nil {
		return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: invalid payload encoding")
	}
	var env CredentialEnvelope
	if err := json.Unmarshal(payloadBytes, &env); err != nil {
		return CredentialEnvelope{}, errfmt.Newf("credential verification failed: malformed payload").Wrap(err)
	}
	if env.Version != CredentialEnvelopeVersion || strings.TrimSpace(env.AccountID) == "" {
		return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: incomplete envelope fields")
	}
	if env.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339, env.ExpiresAt)
		if parseErr != nil {
			return CredentialEnvelope{}, errfmt.Newf("credential verification failed: invalid expires_at").Wrap(parseErr)
		}
		if time.Now().UTC().After(exp) {
			return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: credential envelope expired at %s", env.ExpiresAt)
		}
	}
	if strings.TrimSpace(projectRoot) != "" {
		if env.ProjectID != "" {
			localID := ReadProjectID(projectRoot)
			if localID == "" || !hmac.Equal([]byte(env.ProjectID), []byte(localID)) {
				return CredentialEnvelope{}, fmt.Errorf(
					"credential verification failed: %w (cross-project replay rejected)",
					ErrProjectIdentityMismatch,
				)
			}
		} else if env.ProjectRootHash != "" {
			wantHash := ProjectRootHash(projectRoot)
			if !hmac.Equal([]byte(env.ProjectRootHash), []byte(wantHash)) {
				return CredentialEnvelope{}, fmt.Errorf(
					"credential verification failed: %w (cross-project replay rejected; %s)",
					ErrProjectRootMismatch,
					RecoveryHintForCredentialError(ErrProjectRootMismatch),
				)
			}
		}
	}
	return env, nil
}

// CheckCredentialFilePermissions rejects group- or world-writable credential files on Unix hosts.
func CheckCredentialFilePermissions(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := fileutil.Stat(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return errfmt.Newf("stat credentials file %s", path).Wrap(err)
	}
	mode := info.Mode().Perm()
	if mode&unsafeWriteMask != 0 {
		return errfmt.Errorf("credentials file %s has unsafe writable permissions %04o (expected 0600)", path, mode)
	}
	return nil
}

// IsBareAccountToken reports whether raw is an unauthenticated bare account identifier.
func IsBareAccountToken(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || IsSignedCredentialEnvelope(trimmed) {
		return false
	}
	return strings.HasPrefix(trimmed, "ACC-") || trimmed == "agent-session-token"
}

// ResolveFileCredential reads and verifies a credentials file.
//   - Group/world-writable files fail closed.
//   - Signed envelopes are verified against the out-of-tree signing key and projectRoot.
//   - When an out-of-tree signing key is active, unsigned bare ACC-* tokens inside the
//     project-local .zqk/credentials file fail closed to prevent local privilege escalation (#1918).
//   - Legacy/transitional bare tokens remain readable only when no signing key has been provisioned yet.
func ResolveFileCredential(path, projectRoot string) (string, bool, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", false, nil
	}
	if !fileutil.IsRegularFile(path) {
		return "", false, nil
	}
	if permErr := CheckCredentialFilePermissions(path); permErr != nil {
		return "", false, permErr
	}
	raw := ReadCredentialToken(path)
	if raw == "" {
		return "", false, nil
	}
	if IsSignedCredentialEnvelope(raw) {
		env, err := VerifyCredentialEnvelope(raw, projectRoot)
		if err != nil {
			return "", false, errfmt.Newf("unauthorized: %s", path).Wrap(err)
		}
		return env.AccountID, true, nil
	}
	if IsBareAccountToken(raw) && HasCredentialSigningKey() && isProjectLocalCredential(path, projectRoot) {
		return "", false, errfmt.Errorf(
			"unauthorized: unsigned project credentials file %s rejected while out-of-tree signing key is active (re-authenticate via '%s' or '%s')",
			path,
			paths.CLIUsage("auth login"),
			paths.CLIUsage("system init --force"),
		)
	}
	return raw, false, nil
}

// NeedsSignedCredentialUpgrade reports whether the project-local credentials file at path
// is missing, empty, unsigned (bare token), or fails cryptographic verification for projectRoot.
// Valid signed envelopes return false so callers preserve existing valid credentials.
// Reads directly from disk to avoid stale mtime-memoized reads when a credentials file is
// tampered in-place with an identical byte length within the same filesystem mtime tick.
func NeedsSignedCredentialUpgrade(path, projectRoot string) bool {
	path = strings.TrimSpace(path)
	if path == "" || !fileutil.IsRegularFile(path) {
		return true
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return true
	}
	raw := strings.TrimSpace(string(data))
	if raw == "" || !IsSignedCredentialEnvelope(raw) {
		return true
	}
	_, verifyErr := VerifyCredentialEnvelope(raw, projectRoot)
	return verifyErr != nil
}

func isProjectLocalCredential(credPath, projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	local := paths.CredentialsPath(projectRoot)
	return canonDir(credPath) == canonDir(local)
}

func computeEnvelopeMAC(key []byte, payloadB64 string) []byte {
	mac := hmac.New(sha256.New, key)
	if _, err := mac.Write([]byte(CredentialEnvelopePrefix + payloadB64)); err != nil {
		return nil
	}
	return mac.Sum(nil)
}
