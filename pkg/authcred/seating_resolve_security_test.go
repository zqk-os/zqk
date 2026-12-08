package authcred

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSeatKeyPath_RejectsTraversalAndEmptyIDs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	invalid := []string{"", "   ", ".", "..", " .. ", "ACC\x00evil"}
	for _, id := range invalid {
		if got := SeatKeyPath(root, id); got != "" {
			t.Errorf("SeatKeyPath(%q) = %q, want empty", id, got)
		}
		if err := WriteSeatKey(root, id, "secret"); err == nil {
			t.Errorf("WriteSeatKey(%q) expected error, got nil", id)
		}
		if _, err := LoadSeatCredential(root, id); err == nil {
			t.Errorf("LoadSeatCredential(%q) expected error, got nil", id)
		}
	}

	// Both forward and back slashes are flattened so the path stays inside credentials dir.
	credDir := filepath.Join(root, paths.ProjectDataDir, SeatingCredentialsDir)
	got := SeatKeyPath(root, `../escape\nested`)
	if filepath.Dir(got) != credDir {
		t.Fatalf("SeatKeyPath escaped credentials dir: got %q, want parent %q", got, credDir)
	}
	if strings.Contains(filepath.Base(got), "/") || strings.Contains(filepath.Base(got), `\`) {
		t.Fatalf("SeatKeyPath base still contains path separator: %q", filepath.Base(got))
	}
}

func TestResolveAPIKey_EnforcesUnquotedYAMLExpiresAtTimestamp(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dir := filepath.Join(root, paths.ProcessKeystoreDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}

	expiredKey := APIKeyPrefix + "expired-unquoted-exp"
	validKey := APIKeyPrefix + "valid-unquoted-exp"

	writeEntry := func(filename, keyID, rawKey, expiresAt string) {
		t.Helper()
		// Intentionally unquoted expires_at so yaml.v3 decodes it as time.Time.
		body := "account_id: ACC-SEC-001\n" +
			"credential_hash: " + HashAPIKey(rawKey) + "\n" +
			"id: " + keyID + "\n" +
			"key_type: api_key\n" +
			"kind: keystore_entry\n" +
			"revoked: false\n" +
			"expires_at: " + expiresAt + "\n"
		if err := fileutil.WriteSecureFile(filepath.Join(dir, filename), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	writeEntry("01_expired.yaml", "KEY-EXPIRED", expiredKey, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339))
	writeEntry("02_valid.yaml", "KEY-VALID", validKey, time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano))

	InvalidateKeystore(root)

	if _, err := ResolveAPIKey(root, expiredKey); err == nil {
		t.Fatal("expected unquoted expired YAML timestamp to be rejected, got nil error")
	}
	m, err := ResolveAPIKey(root, validKey)
	if err != nil {
		t.Fatalf("expected valid future unquoted RFC3339Nano key to resolve, got %v", err)
	}
	if m.KeyID != "KEY-VALID" || m.AccountID != "ACC-SEC-001" {
		t.Fatalf("unexpected match: %+v", m)
	}
}
