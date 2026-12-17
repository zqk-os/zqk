package authcred

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSignedCredentialEnvelope_RoundTripProjectAndGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)

	if err := WriteSignedCredential(credPath, projectRoot, "ACC-AGENT-CODER", time.Hour); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}
	raw := ReadCredentialToken(credPath)
	if !IsSignedCredentialEnvelope(raw) {
		t.Fatalf("expected signed envelope prefix, got %q", raw)
	}
	env, err := VerifyCredentialEnvelope(raw, projectRoot)
	if err != nil {
		t.Fatalf("VerifyCredentialEnvelope failed: %v", err)
	}
	if env.AccountID != "ACC-AGENT-CODER" {
		t.Fatalf("account_id=%q want ACC-AGENT-CODER", env.AccountID)
	}
	if env.ProjectRootHash != ProjectRootHash(projectRoot) {
		t.Fatalf("project_root_hash=%q want %q", env.ProjectRootHash, ProjectRootHash(projectRoot))
	}

	gotToken, verified, err := ResolveFileCredential(credPath, projectRoot)
	if err != nil {
		t.Fatalf("ResolveFileCredential failed: %v", err)
	}
	if !verified || gotToken != "ACC-AGENT-CODER" {
		t.Fatalf("ResolveFileCredential=(%q, %v), want (ACC-AGENT-CODER, true)", gotToken, verified)
	}

	// Global credential (empty projectRoot) verifies against any projectRoot
	globalPath := filepath.Join(home, paths.ProjectDataDir, paths.CredentialsFile)
	if err := WriteSignedCredential(globalPath, "", "ZS-SESSION-123", 0); err != nil {
		t.Fatalf("WriteSignedCredential global failed: %v", err)
	}
	gotGlobal, globalVerified, err := ResolveFileCredential(globalPath, projectRoot)
	if err != nil {
		t.Fatalf("ResolveFileCredential global failed: %v", err)
	}
	if !globalVerified || gotGlobal != "ZS-SESSION-123" {
		t.Fatalf("global=(%q, %v), want (ZS-SESSION-123, true)", gotGlobal, globalVerified)
	}
}

func TestSignedCredentialEnvelope_RejectsTamperingAndCrossProjectReplay(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectA := t.TempDir()
	projectB := t.TempDir()

	token, err := SignCredentialEnvelope(projectA, "ACC-AGENT-CODER", 0)
	if err != nil {
		t.Fatalf("SignCredentialEnvelope failed: %v", err)
	}

	// Tampered signature must fail closed
	tampered := token[:len(token)-2] + "AA"
	if tampered == token {
		tampered = token[:len(token)-2] + "BB"
	}
	if _, err := VerifyCredentialEnvelope(tampered, projectA); err == nil {
		t.Fatalf("expected tampered signature to fail verification")
	}

	// Cross-project replay must fail closed
	if _, err := VerifyCredentialEnvelope(token, projectB); err == nil {
		t.Fatalf("expected cross-project replay to fail verification")
	}

	// Expired envelope must fail closed
	expired, err := SignCredentialEnvelope(projectA, "ACC-AGENT-CODER", -time.Minute)
	if err != nil {
		t.Fatalf("SignCredentialEnvelope expired failed: %v", err)
	}
	if _, err := VerifyCredentialEnvelope(expired, projectA); err == nil {
		t.Fatalf("expected expired envelope to fail verification")
	}
}

func TestResolveFileCredential_RejectsUnsignedRewriteWhenSigningKeyActive(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)

	// Provision out-of-tree signing key via signed credential write
	if err := WriteSignedCredential(credPath, projectRoot, "ACC-AGENT-CODER", 0); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}

	// Simulate local privilege escalation: `echo ACC-SYSTEM > .zqk/credentials`
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatalf("overwrite credentials failed: %v", err)
	}

	_, _, err := ResolveFileCredential(credPath, projectRoot)
	if err == nil {
		t.Fatalf("expected unsigned project credential rewrite to fail closed when signing key is active")
	}
	if !strings.Contains(err.Error(), "unsigned project credentials") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), "auth login") || !strings.Contains(err.Error(), "system init --force") {
		t.Fatalf("expected actionable remediation commands in error, got: %v", err)
	}
}

func TestNeedsSignedCredentialUpgrade_Issue2699(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectA := t.TempDir()
	projectB := t.TempDir()
	credPath := paths.CredentialsPath(projectA)

	// Missing file -> needs upgrade
	if !NeedsSignedCredentialUpgrade(credPath, projectA) {
		t.Fatalf("expected missing credentials file to need upgrade")
	}

	// Legacy bare ACC-SYSTEM token (v0.11.11) -> needs upgrade
	if err := fileutil.EnsureDir(filepath.Dir(credPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatal(err)
	}
	if !NeedsSignedCredentialUpgrade(credPath, projectA) {
		t.Fatalf("expected bare ACC-SYSTEM credentials file to need upgrade")
	}

	// Valid signed envelope for projectA -> does NOT need upgrade for projectA
	if err := WriteSignedCredential(credPath, projectA, "ACC-SYSTEM", 0); err != nil {
		t.Fatal(err)
	}
	if NeedsSignedCredentialUpgrade(credPath, projectA) {
		t.Fatalf("expected valid signed credentials file not to need upgrade")
	}

	// Same envelope evaluated against projectB (cross-project mismatch) -> needs upgrade
	if !NeedsSignedCredentialUpgrade(credPath, projectB) {
		t.Fatalf("expected cross-project signed credentials file to need upgrade")
	}

	// Tampered envelope -> needs upgrade
	raw := ReadCredentialToken(credPath)
	tampered := raw[:len(raw)-2] + "XX"
	if tampered == raw {
		tampered = raw[:len(raw)-2] + "YY"
	}
	if err := fileutil.WriteSecureFile(credPath, []byte(tampered+"\n")); err != nil {
		t.Fatal(err)
	}
	if !NeedsSignedCredentialUpgrade(credPath, projectA) {
		t.Fatalf("expected tampered signed credentials file to need upgrade")
	}
}

func TestResolveFileCredential_RejectsWorldWritablePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits not enforced on windows")
	}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)

	if err := WriteSignedCredential(credPath, projectRoot, "ACC-AGENT-CODER", 0); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}
	if err := fileutil.Chmod(credPath, 0o666); err != nil {
		t.Fatalf("chmod failed: %v", err)
	}

	_, _, err := ResolveFileCredential(credPath, projectRoot)
	if err == nil {
		t.Fatalf("expected world-writable credentials file to fail closed")
	}
	if !strings.Contains(err.Error(), "unsafe writable permissions") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveFileCredential_LegacyTransitionalWhenNoSigningKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(credPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatal(err)
	}

	tok, verified, err := ResolveFileCredential(credPath, projectRoot)
	if err != nil {
		t.Fatalf("expected legacy credential without signing key to resolve, got: %v", err)
	}
	if verified || tok != "ACC-SYSTEM" {
		t.Fatalf("got (%q, %v), want (ACC-SYSTEM, false)", tok, verified)
	}
}

func TestVerifyCredentialEnvelope_FailsClosedWithoutSigningKey(t *testing.T) {
	homeA := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), homeA)
	projectRoot := t.TempDir()

	token, err := SignCredentialEnvelope(projectRoot, "ACC-SYSTEM", 0)
	if err != nil {
		t.Fatal(err)
	}

	// Switch to a home directory with no signing key
	homeB := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), homeB)
	if _, err := VerifyCredentialEnvelope(token, projectRoot); err == nil {
		t.Fatalf("expected verification without signing key to fail closed")
	} else if !errors.Is(err, ErrSigningKeyUnavailable) {
		t.Fatalf("expected ErrSigningKeyUnavailable, got: %v", err)
	}
}

func TestSignedCredentialEnvelope_SurvivesDirectoryRename(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	parent := t.TempDir()
	origDir := filepath.Join(parent, "proj-orig")
	movedDir := filepath.Join(parent, "proj-renamed")
	if err := os.MkdirAll(origDir, 0o750); err != nil {
		t.Fatal(err)
	}

	origCredPath := paths.CredentialsPath(origDir)
	if err := WriteSignedCredential(origCredPath, origDir, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}
	origProjectID := ReadProjectID(origDir)
	if !IsValidProjectID(origProjectID) {
		t.Fatalf("expected valid project_id persisted at init, got %q", origProjectID)
	}

	// Simulate `mv /a/proj-orig /a/proj-renamed` (GH-3021 repro).
	if err := os.Rename(origDir, movedDir); err != nil {
		t.Fatalf("rename project dir: %v", err)
	}

	movedCredPath := paths.CredentialsPath(movedDir)
	accountID, verified, err := ResolveFileCredential(movedCredPath, movedDir)
	if err != nil {
		t.Fatalf("expected renamed project to keep working without rebind, got error: %v", err)
	}
	if !verified || accountID != "ACC-SYSTEM" {
		t.Fatalf("got (%q, %v), want (ACC-SYSTEM, true)", accountID, verified)
	}
	if ReadProjectID(movedDir) != origProjectID {
		t.Fatalf("project_id changed across rename: got %q want %q", ReadProjectID(movedDir), origProjectID)
	}
	if NeedsSignedCredentialUpgrade(movedCredPath, movedDir) {
		t.Fatalf("expected moved project with stable project_id not to require credential upgrade")
	}
}

func setupIsolatedCredTestRoots(t *testing.T, count int) []string {
	t.Helper()
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	roots := make([]string, count)
	for i := range roots {
		roots[i] = t.TempDir()
	}
	return roots
}

func TestSignedCredentialEnvelope_CrossProjectReplayRejectedWithDistinctProjectIDs(t *testing.T) {
	roots := setupIsolatedCredTestRoots(t, 3)
	projectA, projectB, emptyProj := roots[0], roots[1], roots[2]

	if err := WriteSignedCredential(paths.CredentialsPath(projectA), projectA, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("write projectA creds: %v", err)
	}
	if err := WriteSignedCredential(paths.CredentialsPath(projectB), projectB, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("write projectB creds: %v", err)
	}
	if ReadProjectID(projectA) == ReadProjectID(projectB) {
		t.Fatalf("expected distinct project IDs for distinct projects, both got %q", ReadProjectID(projectA))
	}

	// Replay projectA's signed credential against projectB -> must fail closed with ErrProjectIdentityMismatch.
	rawA := ReadCredentialToken(paths.CredentialsPath(projectA))
	if _, err := VerifyCredentialEnvelope(rawA, projectB); err == nil {
		t.Fatalf("expected cross-project replay between distinct project IDs to fail closed")
	} else if !errors.Is(err, ErrProjectIdentityMismatch) {
		t.Fatalf("expected ErrProjectIdentityMismatch, got: %v", err)
	}

	// Copying .zqk/credentials to a workspace with NO .zqk/project_id must also fail closed.
	if _, err := VerifyCredentialEnvelope(rawA, emptyProj); err == nil {
		t.Fatalf("expected credential replay into workspace missing project_id to fail closed")
	} else if !errors.Is(err, ErrProjectIdentityMismatch) {
		t.Fatalf("expected ErrProjectIdentityMismatch for missing local project_id, got: %v", err)
	}
}

func TestSignedCredentialEnvelope_LegacyPathBoundMismatchReportsRebindHint(t *testing.T) {
	roots := setupIsolatedCredTestRoots(t, 2)
	oldDir, newDir := roots[0], roots[1]

	key, err := EnsureCredentialSigningKey()
	if err != nil {
		t.Fatal(err)
	}

	// Craft a legacy path-bound v1 envelope (empty ProjectID, non-empty ProjectRootHash).
	legacyEnv := CredentialEnvelope{
		Version:         CredentialEnvelopeVersion,
		AccountID:       "ACC-SYSTEM",
		ProjectRootHash: ProjectRootHash(oldDir),
		IssuedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	payloadBytes, err := json.Marshal(legacyEnv)
	if err != nil {
		t.Fatal(err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sigB64 := base64.RawURLEncoding.EncodeToString(computeEnvelopeMAC(key, payloadB64))
	legacyToken := CredentialEnvelopePrefix + payloadB64 + "." + sigB64

	// Still verifies at its original path.
	if env, err := VerifyCredentialEnvelope(legacyToken, oldDir); err != nil || env.AccountID != "ACC-SYSTEM" {
		t.Fatalf("expected legacy envelope to verify at original path, got (%+v, %v)", env, err)
	}

	// Fails closed at moved path with ErrProjectRootMismatch and actionable `auth rebind` hint.
	_, verifyErr := VerifyCredentialEnvelope(legacyToken, newDir)
	if verifyErr == nil {
		t.Fatalf("expected legacy path-bound envelope at moved path to fail closed")
	}
	if !errors.Is(verifyErr, ErrProjectRootMismatch) {
		t.Fatalf("expected ErrProjectRootMismatch, got: %v", verifyErr)
	}
	if !strings.Contains(verifyErr.Error(), "auth rebind") {
		t.Fatalf("expected actionable 'auth rebind' hint in error, got: %v", verifyErr)
	}

	// Unverified inspector recovers metadata safely for dry-run/audit without trusting it for auth.
	inspected, err := InspectCredentialEnvelopeUnverified(legacyToken)
	if err != nil {
		t.Fatalf("InspectCredentialEnvelopeUnverified failed: %v", err)
	}
	if inspected.AccountID != "ACC-SYSTEM" || inspected.ProjectID != "" || inspected.ProjectRootHash != ProjectRootHash(oldDir) {
		t.Fatalf("unexpected inspected metadata: %+v", inspected)
	}
}

func TestRotateCredentialSigningKey_InvalidatesPriorSignature(t *testing.T) {
	projectRoot := setupIsolatedCredTestRoots(t, 1)[0]

	token, err := SignCredentialEnvelope(projectRoot, "ACC-SYSTEM", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCredentialEnvelope(token, projectRoot); err != nil {
		t.Fatalf("verify before rotation: %v", err)
	}
	if _, err := RotateCredentialSigningKey(); err != nil {
		t.Fatalf("RotateCredentialSigningKey: %v", err)
	}
	if _, err := VerifyCredentialEnvelope(token, projectRoot); err == nil {
		t.Fatalf("expected old token to fail after signing key rotation")
	} else if !errors.Is(err, ErrCredentialSignatureInvalid) {
		t.Fatalf("expected ErrCredentialSignatureInvalid, got: %v", err)
	}
	for _, sentinel := range []error{
		ErrProjectRootMismatch,
		ErrProjectIdentityMismatch,
		ErrSigningKeyUnavailable,
		ErrCredentialSignatureInvalid,
	} {
		hint := RecoveryHintForCredentialError(sentinel)
		if !strings.Contains(hint, "auth rebind") {
			t.Fatalf("expected 'auth rebind' recovery hint for %v, got %q", sentinel, hint)
		}
	}
}
