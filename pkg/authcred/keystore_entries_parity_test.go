package authcred

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func writeCASKeystoreEntry(t *testing.T, projectRoot string, entry map[string]any, updateIndex bool) (string, string) {
	t.Helper()
	entriesDir := KeystoreEntriesDirPath(projectRoot)
	if err := fileutil.EnsureDir(entriesDir); err != nil {
		t.Fatalf("ensure keystore_entries dir: %v", err)
	}
	data, err := yaml.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal keystore entry: %v", err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	blobPath := filepath.Join(entriesDir, hash+paths.YAMLExtension)
	if err := fileutil.WriteSecureFile(blobPath, data); err != nil {
		t.Fatalf("write CAS keystore blob: %v", err)
	}
	if updateIndex {
		keyID, _ := entry[objects.FieldKeyID].(string)
		upsertCASKeystoreIndex(t, entriesDir, keyID, hash)
	}
	return hash, blobPath
}

func upsertCASKeystoreIndex(t *testing.T, entriesDir, keyID, hash string) {
	t.Helper()
	indexPath := filepath.Join(entriesDir, keystoreEntryIndexFile)
	mappings := make(map[string]string)
	if existing, err := fileutil.ReadFile(indexPath); err == nil {
		var parsed listingIndexFile
		if unmarshalErr := json.Unmarshal(existing, &parsed); unmarshalErr == nil && parsed.Mappings != nil {
			mappings = parsed.Mappings
		}
	}
	mappings[keyID] = hash
	payload, err := json.Marshal(listingIndexFile{Mappings: mappings})
	if err != nil {
		t.Fatalf("marshal keystore index: %v", err)
	}
	if err := fileutil.WriteSecureFile(indexPath, payload); err != nil {
		t.Fatalf("write keystore index: %v", err)
	}
}

func newIssuedKeystoreEntryMap(keyID, accountID, rawKey, status string, revoked bool, expiresAt any) map[string]any {
	entry := map[string]any{
		objects.FieldKeyID:             keyID,
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		objects.FieldKeyTitle:          "Issued seat key " + keyID,
		objects.FieldKeyAccountID:      accountID,
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: HashIdentity(rawKey),
		objects.FieldKeySalt:           "",
		objects.FieldKeyRevoked:        revoked,
		objects.FieldKeyStatus:         status,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	if expiresAt != nil {
		entry[objects.FieldKeyExpiresAt] = expiresAt
	}
	return entry
}

// TestResolveAPIKey_KeystoreEntriesParity verifies the Three-Fold Proof for
// canonical CAS keystore_entries/ and legacy keystore/ authentication parity.
func TestResolveAPIKey_KeystoreEntriesParity(t *testing.T) {
	t.Run("static_floor_dual_dir_scan_dedup_and_stamp_invalidation", testKeystoreEntriesStaticFloor)
	t.Run("operational_dynamic_proof_issued_cas_key_resolves_for_cli_env", testKeystoreEntriesOperationalDynamicProof)
	t.Run("negative_adversarial_boundary_rejects_revoked_inactive_expired_and_wrong_keys", testKeystoreEntriesNegativeBoundaries)
}

func testKeystoreEntriesStaticFloor(t *testing.T) {
	root := t.TempDir()
	const (
		casKey     = AgentPrefix + "parity_static_cas_001"
		legacyKey  = AgentPrefix + "parity_static_legacy_001"
		oldRotKey  = AgentPrefix + "parity_static_rotated_old"
		newRotKey  = AgentPrefix + "parity_static_rotated_new"
		orphanKey  = AgentPrefix + "parity_static_orphan_stale"
		liveCASKey = AgentPrefix + "parity_static_live_cas"
	)

	// 1. Seed legacy keystore/ first and warm cache.
	writeKeystoreEntryFixture(t, paths.KeystoreDirPath(root), "KEY-LEGACY-ONLY.yaml",
		keystoreEntryBody("KEY-LEGACY-ONLY", "ACC-LEGACY-ONLY", legacyKey, "false", objects.ObjectStatusActive))
	writeKeystoreEntryFixture(t, paths.KeystoreDirPath(root), "KEY-ROTATED-BOTH.yaml",
		keystoreEntryBody("KEY-ROTATED-BOTH", "ACC-ROTATED", oldRotKey, "false", objects.ObjectStatusActive))

	recs, err := ListKeystoreRecords(root)
	if err != nil {
		t.Fatalf("initial ListKeystoreRecords: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("initial records = %d, want 2", len(recs))
	}

	// 2. Write CAS keystore_entries/ WITHOUT calling InvalidateKeystore — stamp must invalidate immediately.
	_, casBlobPath := writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-CAS-ONLY", "ACC-CAS-ONLY", casKey, objects.ObjectStatusActive, false, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-ROTATED-BOTH", "ACC-ROTATED", newRotKey, objects.ObjectStatusActive, false, nil), true)

	// Simulate an unindexed orphan CAS blob alongside an indexed live blob for the same KeyID.
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-INDEX-WIN", "ACC-INDEX-WIN", orphanKey, objects.ObjectStatusActive, false, nil), false)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-INDEX-WIN", "ACC-INDEX-WIN", liveCASKey, objects.ObjectStatusActive, false, nil), true)

	recs, err = ListKeystoreRecords(root)
	if err != nil {
		t.Fatalf("post-CAS ListKeystoreRecords: %v", err)
	}
	if len(recs) != 4 {
		t.Fatalf("merged deduplicated records = %d, want 4", len(recs))
	}
	foundCASPath := false
	for _, r := range recs {
		if r.KeyID == "KEY-CAS-ONLY" && filepath.Clean(r.FilePath) == filepath.Clean(casBlobPath) {
			foundCASPath = true
		}
	}
	if !foundCASPath {
		t.Fatalf("expected KEY-CAS-ONLY record to preserve FilePath %s", casBlobPath)
	}

	assertAPIKeyResolvesTo(t, root, casKey, "ACC-CAS-ONLY", "KEY-CAS-ONLY")
	assertAPIKeyResolvesTo(t, root, legacyKey, "ACC-LEGACY-ONLY", "KEY-LEGACY-ONLY")
	assertAPIKeyResolvesTo(t, root, newRotKey, "ACC-ROTATED", "KEY-ROTATED-BOTH")
	assertAPIKeyResolvesTo(t, root, liveCASKey, "ACC-INDEX-WIN", "KEY-INDEX-WIN")

	if _, err := ResolveAPIKey(root, oldRotKey); err == nil {
		t.Fatal("stale rotated key in legacy keystore/ must be shadowed by keystore_entries/")
	}
	if _, err := ResolveAPIKey(root, orphanKey); err == nil {
		t.Fatal("unindexed orphan CAS blob must be shadowed by indexed live CAS blob")
	}

	// 3. In-place revocation in keystore_entries/ WITHOUT calling InvalidateKeystore must invalidate cache immediately.
	revokedEntry := newIssuedKeystoreEntryMap("KEY-CAS-ONLY", "ACC-CAS-ONLY", casKey, keystoreStatusRevoked, true, nil)
	revokedBytes, marshalErr := yaml.Marshal(revokedEntry)
	if marshalErr != nil {
		t.Fatalf("marshal revoked entry: %v", marshalErr)
	}
	if err := fileutil.WriteSecureFile(casBlobPath, revokedBytes); err != nil {
		t.Fatalf("overwrite CAS blob in place: %v", err)
	}
	if _, err := ResolveAPIKey(root, casKey); err == nil {
		t.Fatal("in-place revocation in keystore_entries/ must invalidate cache immediately without manual InvalidateKeystore")
	}

	// 4. Removing legacy dir while issuedDir exists must invalidate cache without leaving stale legacy keys.
	if err := fileutil.RemoveAll(paths.KeystoreDirPath(root)); err != nil {
		t.Fatalf("remove legacy keystore dir: %v", err)
	}
	if _, err := ResolveAPIKey(root, legacyKey); err == nil {
		t.Fatal("removed legacy keystore/ key must fail closed immediately")
	}
	assertAPIKeyResolvesTo(t, root, newRotKey, "ACC-ROTATED", "KEY-ROTATED-BOTH")
}

func testKeystoreEntriesOperationalDynamicProof(t *testing.T) {
	ownerHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), ownerHome)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")

	root := t.TempDir()
	if err := WriteSignedCredential(paths.CredentialsPath(root), root, "ACC-SYSTEM", 0); err != nil {
		t.Fatalf("write signed credential: %v", err)
	}

	const issuedKey = AgentPrefix + "parity_operational_cas_key_9f8e7d6c"
	futureExp := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-CAS-OP-001", "ACC-SEAT-PARITY-001", issuedKey, objects.ObjectStatusActive, false, futureExp), true)

	// Switch to a second host with no admin signing key; only ZQK_API_KEY authenticates.
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	t.Setenv(zqkenv.APIKey().Name(), issuedKey)

	match, err := ResolveAPIKey(root, issuedKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey for CAS issued key: %v", err)
	}
	if match.AccountID != "ACC-SEAT-PARITY-001" || match.KeyID != "KEY-CAS-OP-001" {
		t.Fatalf("match = %+v, want ACC-SEAT-PARITY-001 / KEY-CAS-OP-001", match)
	}

	if err := VerifyPresentedCredential(root); err != nil {
		t.Fatalf("VerifyPresentedCredential with ZQK_API_KEY from keystore_entries/: %v", err)
	}
	if acct, ok := ResolveActiveAccountFromEnv(root); !ok || acct != "ACC-SEAT-PARITY-001" {
		t.Fatalf("ResolveActiveAccountFromEnv = (%q, %v), want ACC-SEAT-PARITY-001", acct, ok)
	}
}

func testKeystoreEntriesNegativeBoundaries(t *testing.T) {
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	root := t.TempDir()

	const (
		revokedFlagKey    = AgentPrefix + "parity_neg_revoked_flag"
		revokedStatusKey  = AgentPrefix + "parity_neg_revoked_status"
		archivedStatusKey = AgentPrefix + "parity_neg_archived_status"
		inactiveStatusKey = AgentPrefix + "parity_neg_inactive_status"
		originatedKey     = AgentPrefix + "parity_neg_originated_status"
		expiredStringKey  = AgentPrefix + "parity_neg_expired_string"
		expiredTimeKey    = AgentPrefix + "parity_neg_expired_time"
		wrongSecretKey    = AgentPrefix + "parity_neg_wrong_secret"
	)

	pastTime := time.Now().UTC().Add(-2 * time.Hour)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-REV-FLAG", "ACC-NEG-1", revokedFlagKey, objects.ObjectStatusActive, true, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-REV-STAT", "ACC-NEG-1", revokedStatusKey, keystoreStatusRevoked, false, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-ARCH", "ACC-NEG-1", archivedStatusKey, keystoreStatusArchived, false, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-INACTIVE", "ACC-NEG-1", inactiveStatusKey, "inactive", false, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-ORIG", "ACC-NEG-1", originatedKey, "originated", false, nil), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-EXP-STR", "ACC-NEG-1", expiredStringKey, objects.ObjectStatusActive, false, pastTime.Format(time.RFC3339)), true)
	writeCASKeystoreEntry(t, root,
		newIssuedKeystoreEntryMap("KEY-NEG-EXP-TIME", "ACC-NEG-1", expiredTimeKey, objects.ObjectStatusActive, false, pastTime), true)

	cases := map[string]string{
		"revoked_flag":      revokedFlagKey,
		"status_revoked":    revokedStatusKey,
		"status_archived":   archivedStatusKey,
		"status_inactive":   inactiveStatusKey,
		"status_originated": originatedKey,
		"expired_string":    expiredStringKey,
		"expired_yaml_time": expiredTimeKey,
		"wrong_secret":      wrongSecretKey,
	}

	for name, key := range cases {
		if match, err := ResolveAPIKey(root, key); err == nil {
			t.Errorf("%s: ResolveAPIKey unexpectedly resolved to %+v", name, match)
		}
		t.Setenv(zqkenv.APIKey().Name(), key)
		verifyErr := VerifyPresentedCredential(root)
		if verifyErr == nil || !strings.Contains(verifyErr.Error(), "unauthorized") {
			t.Errorf("%s: VerifyPresentedCredential expected unauthorized error, got %v", name, verifyErr)
		}
	}

	if _, err := ResolveAPIKey(t.TempDir(), AgentPrefix+"missing_dirs"); err == nil {
		t.Fatal("missing keystore directories must fail closed")
	}
}

func assertAPIKeyResolvesTo(t *testing.T, root, rawKey, wantAccount, wantKeyID string) {
	t.Helper()
	match, err := ResolveAPIKey(root, rawKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey(%s): %v", wantKeyID, err)
	}
	if match.AccountID != wantAccount || match.KeyID != wantKeyID {
		t.Fatalf("ResolveAPIKey(%s) = %+v, want %s / %s", wantKeyID, match, wantAccount, wantKeyID)
	}
}
