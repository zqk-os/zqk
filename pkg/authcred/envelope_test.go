package authcred

import (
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
	}
}
