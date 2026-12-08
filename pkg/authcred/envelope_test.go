package authcred

import (
	"encoding/base64"
	"encoding/json"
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

func TestVerifyCredentialEnvelope_RejectsMalformedEnvelopes(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	key, err := EnsureCredentialSigningKey()
	if err != nil {
		t.Fatal(err)
	}

	signedPayload := func(t *testing.T, payload []byte) string {
		t.Helper()
		payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
		sigB64 := base64.RawURLEncoding.EncodeToString(computeEnvelopeMAC(key, payloadB64))
		return CredentialEnvelopePrefix + payloadB64 + "." + sigB64
	}
	marshalEnvelope := func(t *testing.T, env CredentialEnvelope) []byte {
		t.Helper()
		payload, marshalErr := json.Marshal(env)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return payload
	}

	tests := map[string]string{
		"missing signature part": CredentialEnvelopePrefix + "payload",
		"invalid signature encoding": CredentialEnvelopePrefix +
			base64.RawURLEncoding.EncodeToString([]byte(`{}`)) + ".%%%",
		"malformed payload": signedPayload(t, []byte(`{`)),
		"incomplete fields": signedPayload(t, marshalEnvelope(t, CredentialEnvelope{
			Version: CredentialEnvelopeVersion,
		})),
		"invalid expiry": signedPayload(t, marshalEnvelope(t, CredentialEnvelope{
			Version:   CredentialEnvelopeVersion,
			AccountID: "ACC-SYSTEM",
			ExpiresAt: "not-a-timestamp",
		})),
	}
	for name, token := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := VerifyCredentialEnvelope(token, projectRoot); err == nil {
				t.Fatal("expected malformed credential envelope to fail closed")
			}
		})
	}
}

func TestWriteSignedCredential_FailureAndPermissionRepair(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits not enforced on windows")
	}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()

	directoryTarget := filepath.Join(projectRoot, "credential-directory")
	if err := fileutil.MkdirAll(directoryTarget, paths.DirPerm700); err != nil {
		t.Fatal(err)
	}
	if err := WriteSignedCredential(directoryTarget, projectRoot, "ACC-SYSTEM", 0); err == nil {
		t.Fatal("expected credential write to a directory to fail")
	}

	credPath := paths.CredentialsPath(projectRoot)
	if err := WriteSignedCredential(credPath, projectRoot, "ACC-SYSTEM", 0); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chmod(credPath, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := WriteSignedCredential(credPath, projectRoot, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("repair credential permissions: %v", err)
	}
	info, err := fileutil.Stat(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("credential mode = %04o, want 0600", got)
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
	if !strings.Contains(err.Error(), paths.CLIUsage("auth login")) ||
		!strings.Contains(err.Error(), paths.CLIUsage("init --force")) {
		t.Fatalf("expected actionable repair commands, got: %v", err)
	}
}

func TestResolveFileCredential_RejectsUnsafeWritablePermissions(t *testing.T) {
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
	for name, mode := range map[string]fileutil.FileMode{
		"group writable": 0o620,
		"world writable": 0o602,
	} {
		t.Run(name, func(t *testing.T) {
			if err := fileutil.Chmod(credPath, mode); err != nil {
				t.Fatalf("chmod failed: %v", err)
			}
			_, _, err := ResolveFileCredential(credPath, projectRoot)
			if err == nil {
				t.Fatal("expected unsafe credentials permissions to fail closed")
			}
			if !strings.Contains(err.Error(), "unsafe writable permissions") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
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
