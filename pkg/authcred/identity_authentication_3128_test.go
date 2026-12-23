package authcred

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestVerifyPresentedCredential_SecondHostSeatKey_GH3128(t *testing.T) {
	ownerHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), ownerHome)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")

	root := t.TempDir()
	if err := WriteSignedCredential(paths.CredentialsPath(root), root, "ACC-SYSTEM", 0); err != nil {
		t.Fatal(err)
	}
	const seatKey = "zqk_ak_identity_fixture_3128"
	writeKeystoreEntryFixture(t, filepath.Join(root, paths.ProjectDataDir, "process", "keystore_entries"), "seat.yaml",
		keystoreEntryBody("KEY-IDENTITY", "ACC-AGENT-WORKER-A", seatKey, "false", "active"))
	InvalidateKeystore(root)

	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())

	err := VerifyPresentedCredential(root)
	if err == nil || !strings.Contains(err.Error(), ErrSigningKeyUnavailable.Error()) {
		t.Fatalf("second host without credentials must fail closed, got %v", err)
	}
	if !strings.Contains(err.Error(), "per-seat API key") {
		t.Fatalf("error should point to the per-seat credential: %v", err)
	}

	t.Setenv(zqkenv.APIKey().Name(), seatKey)
	if err := VerifyPresentedCredential(root); err != nil {
		t.Fatalf("valid seat key: %v", err)
	}
	if acct, ok := ResolveActiveAccountFromEnv(root); !ok || acct != "ACC-AGENT-WORKER-A" {
		t.Fatalf("seat identity = (%q, %v)", acct, ok)
	}

	writeKeystoreEntryFixture(t, filepath.Join(root, paths.ProjectDataDir, "process", "keystore_entries"), "seat.yaml",
		keystoreEntryBody("KEY-IDENTITY", "ACC-AGENT-WORKER-A", seatKey, "true", "active"))
	InvalidateKeystore(root)
	if err := VerifyPresentedCredential(root); err == nil {
		t.Fatal("revoked seat key must be rejected")
	}

	t.Setenv(zqkenv.APIKey().Name(), "ACC-SYSTEM")
	if err := VerifyPresentedCredential(root); err == nil {
		t.Fatal("bare account ID in ZQK_API_KEY must be rejected")
	}
}
