package authcred

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func writeKeystoreEntryFixture(t *testing.T, dir, fileName, body string) {
	t.Helper()
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, fileName), []byte(body)); err != nil {
		t.Fatal(err)
	}
}

func keystoreEntryBody(keyID, accountID, rawKey, revoked, status string) string {
	return "id: " + keyID +
		"\nkind: keystore_entry" +
		"\naccount_id: " + accountID +
		"\nkey_type: api_key" +
		"\ncredential_hash: " + HashAPIKey(rawKey) +
		"\nrevoked: " + revoked +
		"\nstatus: " + status + "\n"
}

func TestResolveAPIKey_IssuedSeatKeyInKeystoreEntries_GH3128(t *testing.T) {
	root := t.TempDir()
	const seatKey = "zqk_ak_seat_fixture_3128_a"
	writeKeystoreEntryFixture(t, issuedKeystoreDirPath(root), "entry-a.yaml",
		keystoreEntryBody("KEY-SEAT-A", "ACC-AGENT-WORKER-A", seatKey, "false", "active"))
	InvalidateKeystore(root)

	match, err := ResolveAPIKey(root, seatKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey for issued seat key: %v", err)
	}
	if match.AccountID != "ACC-AGENT-WORKER-A" || match.KeyID != "KEY-SEAT-A" {
		t.Fatalf("match = %+v, want ACC-AGENT-WORKER-A / KEY-SEAT-A", match)
	}

	if _, err := ResolveAPIKey(root, "zqk_ak_seat_fixture_3128_unknown"); err == nil {
		t.Fatal("unknown key must fail closed")
	}
}

func TestResolveAPIKey_LegacyKeystoreDirectoryStillResolves_GH3128(t *testing.T) {
	root := t.TempDir()
	const legacyKey = "zqk_ak_legacy_fixture_3128"
	writeKeystoreEntryFixture(t, paths.KeystoreDirPath(root), "KEY-LEGACY.yaml",
		keystoreEntryBody("KEY-LEGACY", "ACC-AGENT-LEGACY", legacyKey, "false", "active"))
	InvalidateKeystore(root)

	match, err := ResolveAPIKey(root, legacyKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey for legacy keystore entry: %v", err)
	}
	if match.AccountID != "ACC-AGENT-LEGACY" {
		t.Fatalf("match account = %q, want ACC-AGENT-LEGACY", match.AccountID)
	}
}

func TestResolveAPIKey_RevokedAndRotatedSeatKeysRejected_GH3128(t *testing.T) {
	root := t.TempDir()
	issuedDir := issuedKeystoreDirPath(root)
	legacyDir := paths.KeystoreDirPath(root)

	const revokedKey = "zqk_ak_seat_fixture_3128_revoked"
	const statusRevokedKey = "zqk_ak_seat_fixture_3128_status_revoked"
	const otherSeatKey = "zqk_ak_seat_fixture_3128_b"
	const oldRotatedKey = "zqk_ak_seat_fixture_3128_old"
	const newRotatedKey = "zqk_ak_seat_fixture_3128_new"
	const legacyRevokedKey = "zqk_ak_seat_fixture_3128_legacy_revoked"

	writeKeystoreEntryFixture(t, issuedDir, "revoked.yaml",
		keystoreEntryBody("KEY-REVOKED", "ACC-AGENT-WORKER-A", revokedKey, "true", "active"))
	writeKeystoreEntryFixture(t, issuedDir, "status-revoked.yaml",
		keystoreEntryBody("KEY-STATUS-REVOKED", "ACC-AGENT-WORKER-A", statusRevokedKey, "false", "revoked"))
	writeKeystoreEntryFixture(t, issuedDir, "other.yaml",
		keystoreEntryBody("KEY-OTHER", "ACC-AGENT-WORKER-B", otherSeatKey, "false", "active"))
	writeKeystoreEntryFixture(t, issuedDir, "rotated.yaml",
		keystoreEntryBody("KEY-ROTATED", "ACC-AGENT-WORKER-A", newRotatedKey, "false", "active"))
	writeKeystoreEntryFixture(t, legacyDir, "rotated.yaml",
		keystoreEntryBody("KEY-ROTATED", "ACC-AGENT-WORKER-A", oldRotatedKey, "false", "active"))
	writeKeystoreEntryFixture(t, issuedDir, "legacy-revoked.yaml",
		keystoreEntryBody("KEY-LEGACY-REVOKED", "ACC-AGENT-WORKER-A", legacyRevokedKey, "false", "active"))
	writeKeystoreEntryFixture(t, legacyDir, "legacy-revoked.yaml",
		keystoreEntryBody("KEY-LEGACY-REVOKED", "ACC-AGENT-WORKER-A", legacyRevokedKey, "true", "active"))
	InvalidateKeystore(root)

	for name, key := range map[string]string{
		"revoked flag":           revokedKey,
		"revoked status":         statusRevokedKey,
		"rotated previous key":   oldRotatedKey,
		"revoked in legacy copy": legacyRevokedKey,
	} {
		if match, err := ResolveAPIKey(root, key); err == nil {
			t.Errorf("%s: expected rejection, resolved to %+v", name, match)
		}
	}

	match, err := ResolveAPIKey(root, otherSeatKey)
	if err != nil || match.AccountID != "ACC-AGENT-WORKER-B" {
		t.Fatalf("independent seat key = (%+v, %v), want ACC-AGENT-WORKER-B", match, err)
	}
	match, err = ResolveAPIKey(root, newRotatedKey)
	if err != nil || match.AccountID != "ACC-AGENT-WORKER-A" {
		t.Fatalf("rotated replacement key = (%+v, %v), want ACC-AGENT-WORKER-A", match, err)
	}
}

func TestRecoveryHint_SigningKeyErrorsPointToSeatCredential_GH3120(t *testing.T) {
	for _, sentinel := range []error{ErrSigningKeyUnavailable, ErrCredentialSignatureInvalid} {
		hint := RecoveryHintForCredentialError(sentinel)
		for _, want := range []string{
			"per-seat API key",
			"keystore issue",
			"--no-seating-file",
			"AUTHENTICATION_CREDENTIAL_AND_SEAT_SECURITY_GUIDE.md",
			"can no longer verify it",
			"reissue-keystore",
			"auth rebind",
		} {
			if !strings.Contains(hint, want) {
				t.Errorf("hint for %v missing %q: %s", sentinel, want, hint)
			}
		}
	}

	root := t.TempDir()
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	token, err := SignCredentialEnvelope(root, "ACC-SYSTEM", 0)
	if err != nil {
		t.Fatal(err)
	}
	credPath := paths.CredentialsPath(root)
	if err := fileutil.WriteSecureFile(credPath, []byte(token+"\n")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	_, _, verifyErr := ResolveFileCredential(credPath, root)
	if verifyErr == nil || !errors.Is(verifyErr, ErrSigningKeyUnavailable) {
		t.Fatalf("shared credential without signing key must fail closed, got %v", verifyErr)
	}
}

func TestRecoveryHint_ContainerSuppressesDestructiveRebindAndReissue(t *testing.T) {
	t.Setenv("ZQK_CONTAINER", "1")
	for _, sentinel := range []error{
		ErrSigningKeyUnavailable,
		ErrCredentialSignatureInvalid,
		ErrProjectRootMismatch,
		ErrProjectIdentityMismatch,
	} {
		hint := RecoveryHintForCredentialError(sentinel)
		if strings.Contains(hint, "--confirm") || strings.Contains(hint, "--reissue-keystore") {
			t.Errorf("container hint for %v must not suggest destructive flags: %s", sentinel, hint)
		}
		if !strings.Contains(hint, "per-seat API key") {
			t.Errorf("container hint for %v must suggest per-seat API key: %s", sentinel, hint)
		}
	}
}
