package system

import (
	"path/filepath"
	"runtime"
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

	// Tampered signed envelope -> Tier 1 integrity violation
	raw := authcred.ReadCredentialToken(credPath)
	tampered := raw[:len(raw)-2] + "ZZ"
	if tampered == raw {
		tampered = raw[:len(raw)-2] + "YY"
	}
	if err := fileutil.WriteSecureFile(credPath, []byte(tampered+"\n")); err != nil {
		t.Fatal(err)
	}
	res := checkCredentialsIntegrity(projectRoot)
	if len(res) != 1 || res[0].ObjectID != credentialsSignatureTamperedID {
		t.Fatalf("expected %s violation, got %+v", credentialsSignatureTamperedID, res)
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
