package authcred

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// CredentialEnvelopePrefix identifies a v1 HMAC-SHA256 signed credential envelope.
	CredentialEnvelopePrefix = "zqkcred.v1." //nolint:gosec // format prefix identifier, not a credential
	// CredentialEnvelopeVersion is the current signed credential schema version.
	CredentialEnvelopeVersion = "v1"

	credentialSigningKeyDir  = "keystore"
	credentialSigningKeyFile = "cred_signing.key"
	credentialSigningKeySize = 32
	credentialPartCount      = 4
	unsafeWriteMask          = 0o022
)

// CredentialEnvelope is the signed payload stored inside .zqk/credentials.
type CredentialEnvelope struct {
	Version         string `json:"version"`
	AccountID       string `json:"account_id"`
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

// SignCredentialEnvelope signs accountID (optionally bound to projectRoot and ttl) using the
// out-of-tree HMAC-SHA256 signing key.
func SignCredentialEnvelope(projectRoot, accountID string, ttl time.Duration) (string, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errfmt.Errorf("cannot sign credential envelope with empty account_id")
	}
	key, err := EnsureCredentialSigningKey()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	env := CredentialEnvelope{
		Version:         CredentialEnvelopeVersion,
		AccountID:       accountID,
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

// VerifyCredentialEnvelope verifies the HMAC-SHA256 signature, expiration, and project root binding
// of a signed credential envelope. Fails closed on any mismatch or missing signing key.
func VerifyCredentialEnvelope(raw, projectRoot string) (CredentialEnvelope, error) {
	raw = strings.TrimSpace(raw)
	if !IsSignedCredentialEnvelope(raw) {
		return CredentialEnvelope{}, errfmt.Errorf("credential is not a signed v1 envelope")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != credentialPartCount || parts[0] != "zqkcred" || parts[1] != CredentialEnvelopeVersion {
		return CredentialEnvelope{}, errfmt.Errorf("malformed signed credential envelope")
	}
	payloadB64 := parts[2]
	sigB64 := parts[3]

	key, err := LoadCredentialSigningKey()
	if err != nil {
		return CredentialEnvelope{}, errfmt.Newf("credential verification failed: out-of-tree signing key unavailable").Wrap(err)
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: invalid signature encoding")
	}
	wantSig := computeEnvelopeMAC(key, payloadB64)
	if !hmac.Equal(gotSig, wantSig) {
		return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: invalid signature (possible tampering)")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(payloadB64)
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
	if env.ProjectRootHash != "" && strings.TrimSpace(projectRoot) != "" {
		wantHash := ProjectRootHash(projectRoot)
		if !hmac.Equal([]byte(env.ProjectRootHash), []byte(wantHash)) {
			return CredentialEnvelope{}, errfmt.Errorf("credential verification failed: project root mismatch (cross-project replay rejected)")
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
	_, _ = mac.Write([]byte(CredentialEnvelopePrefix + payloadB64))
	return mac.Sum(nil)
}
