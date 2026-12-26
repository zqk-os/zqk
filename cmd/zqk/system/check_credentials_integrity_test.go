package system

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCheckCredentialsIntegrity_ValidSignedPassesAndTamperedFlagsViolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)

	// Missing credentials file -> clean
	if res := checkCredentialsIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 results when credentials file is absent, got %d", len(res))
	}

	// Valid signed credential -> clean
	if err := authcred.WriteSignedCredential(credPath, projectRoot, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}
	if res := checkCredentialsIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 results for valid signed credentials, got %+v", res)
	}

	// Tampered interior signature byte -> Tier 1 integrity violation (100% deterministic)
	raw := authcred.ReadCredentialToken(credPath)
	dotIdx := strings.LastIndexByte(raw, '.')
	if dotIdx < 0 || dotIdx+1 >= len(raw) {
		t.Fatalf("expected signed envelope with signature segment, got %q", raw)
	}
	sigStart := dotIdx + 1
	flipped := byte('A')
	if raw[sigStart] == 'A' {
		flipped = 'B'
	}
	tampered := raw[:sigStart] + string(flipped) + raw[sigStart+1:]
	if err := fileutil.WriteSecureFile(credPath, []byte(tampered+"\n")); err != nil {
		t.Fatal(err)
	}
	res := checkCredentialsIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != credentialsSignatureTamperedID {
		t.Fatalf("expected %s violation for interior tamper, got %+v", credentialsSignatureTamperedID, res)
	}

	// Non-canonical trailing base64url bit on valid signature -> Tier 1 integrity violation
	trailingTampered := mutateEnvelopeTrailingSigBit(t, raw)
	if err := fileutil.WriteSecureFile(credPath, []byte(trailingTampered+"\n")); err != nil {
		t.Fatal(err)
	}
	res = checkCredentialsIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != credentialsSignatureTamperedID {
		t.Fatalf("expected %s violation for trailing-bit tamper, got %+v", credentialsSignatureTamperedID, res)
	}

	// Out-of-band rewrite `echo ACC-SYSTEM > .zqk/credentials` -> Tier 1 integrity violation
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatal(err)
	}
	res = checkCredentialsIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != credentialsUnsignedTamperedObjID {
		t.Fatalf("expected %s violation, got %+v", credentialsUnsignedTamperedObjID, res)
	}

	// Unsafe group/world-writable permissions -> Tier 1 integrity violation
	if runtime.GOOS != "windows" {
		if err := authcred.WriteSignedCredential(credPath, projectRoot, "ACC-SYSTEM", 0); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Chmod(credPath, 0o664); err != nil {
			t.Fatal(err)
		}
		res = checkCredentialsIntegrity(projectRoot)
		if len(res) != 1 || res[0].ObjectID != credentialsPermsInsecureObjID {
			t.Fatalf("expected %s violation, got %+v", credentialsPermsInsecureObjID, res)
		}
	}
}

func mutateEnvelopeTrailingSigBit(t *testing.T, raw string) string {
	t.Helper()
	const b64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	if len(raw) == 0 {
		t.Fatalf("empty signed envelope")
	}
	idx := strings.IndexByte(b64URL, raw[len(raw)-1])
	if idx < 0 {
		t.Fatalf("final signature char %q not in base64url alphabet", raw[len(raw)-1])
	}
	mutated := raw[:len(raw)-1] + string(b64URL[idx|1])
	if mutated == raw {
		t.Fatalf("trailing-bit mutation did not alter canonical signature char %q", raw[len(raw)-1])
	}
	return mutated
}

func TestCheckCredentialsIntegrity_LegacyWithoutSigningKeyPasses(t *testing.T) {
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
	if res := appendCredentialsIntegrityResults(nil, projectRoot, nil); len(res) != 0 {
		t.Fatalf("expected legacy workspace without signing key to pass, got %+v", res)
	}
}

func TestWriteSystemAccount_UpgradesLegacyUnsignedCredentials_Issue2699(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)

	// Provision signing key out-of-tree (simulates prior `auth login` on host).
	if _, err := authcred.EnsureCredentialSigningKey(); err != nil {
		t.Fatalf("EnsureCredentialSigningKey: %v", err)
	}

	// Seed a legacy v0.11.11 workspace with bare ACC-SYSTEM credentials and existing system account.
	if err := fileutil.EnsureDir(filepath.Dir(credPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatal(err)
	}
	// Precondition: ResolveFileCredential fails closed and integrity check flags Tier 1 violation.
	if _, _, err := authcred.ResolveFileCredential(credPath, projectRoot); err == nil {
		t.Fatalf("expected bare ACC-SYSTEM to fail closed while signing key is active")
	}
	if res := checkCredentialsIntegrity(projectRoot); len(res) != 1 {
		t.Fatalf("expected 1 integrity violation before repair, got %d", len(res))
	}

	// Running writeSystemAccount (called by `zqk system init --force` / `zqk init --force`) repairs credentials.
	if err := writeSystemAccount(projectRoot); err != nil {
		t.Fatalf("writeSystemAccount (first): %v", err)
	}
	tok, verified, err := authcred.ResolveFileCredential(credPath, projectRoot)
	if err != nil || !verified || tok != "ACC-SYSTEM" {
		t.Fatalf("expected repaired signed ACC-SYSTEM credential, got (%q, %v, %v)", tok, verified, err)
	}
	if res := checkCredentialsIntegrity(projectRoot); len(res) != 0 {
		t.Fatalf("expected 0 integrity violations after repair, got %+v", res)
	}

	// Running writeSystemAccount again when ACC-SYSTEM already exists in CAS must still upgrade a bare token.
	if err := fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")); err != nil {
		t.Fatal(err)
	}
	if err := writeSystemAccount(projectRoot); err != nil {
		t.Fatalf("writeSystemAccount (second, existing CAS): %v", err)
	}
	tok, verified, err = authcred.ResolveFileCredential(credPath, projectRoot)
	if err != nil || !verified || tok != "ACC-SYSTEM" {
		t.Fatalf("expected repaired signed ACC-SYSTEM credential on existing CAS, got (%q, %v, %v)", tok, verified, err)
	}

	// Existing valid signed credential for a different account must be preserved.
	if err := authcred.WriteSignedCredential(credPath, projectRoot, "ACC-CUSTOM-USER", 0); err != nil {
		t.Fatal(err)
	}
	if err := writeSystemAccount(projectRoot); err != nil {
		t.Fatalf("writeSystemAccount (preserve valid): %v", err)
	}
	tok, verified, err = authcred.ResolveFileCredential(credPath, projectRoot)
	if err != nil || !verified || tok != "ACC-CUSTOM-USER" {
		t.Fatalf("expected valid signed credential to be preserved, got (%q, %v, %v)", tok, verified, err)
	}
}

func TestCheckCredentialsIntegrity_MismatchSurfacesAuthRebindHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	projectA := t.TempDir()
	projectB := t.TempDir()

	if err := authcred.WriteSignedCredential(paths.CredentialsPath(projectA), projectA, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("WriteSignedCredential projectA: %v", err)
	}
	if _, err := authcred.EnsureProjectID(projectB); err != nil {
		t.Fatalf("EnsureProjectID projectB: %v", err)
	}
	rawA, err := fileutil.ReadFile(paths.CredentialsPath(projectA))
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(paths.CredentialsPath(projectB), rawA); err != nil {
		t.Fatal(err)
	}

	res := checkCredentialsIntegrity(projectB)
	if len(res) != 1 || len(res[0].Issues) != 1 {
		t.Fatalf("expected 1 credentials integrity violation for cross-project replay, got %+v", res)
	}
	issue := res[0].Issues[0]
	if issue.FixCommand == "" || issue.FixCommand != paths.CLIUsage("auth", "rebind", "--confirm") {
		t.Fatalf("expected FixCommand %q, got %q", paths.CLIUsage("auth", "rebind", "--confirm"), issue.FixCommand)
	}
}
