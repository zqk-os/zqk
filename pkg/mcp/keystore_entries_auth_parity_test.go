package mcp

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func setupMCPKeystoreEntriesProject(t *testing.T, accountID string) string {
	t.Helper()
	root := t.TempDir()
	if err := paths.LayoutUnder(root).
		Dir(paths.ProcessDir, paths.DirPerm755).
		Dir(paths.ProcessAccountsDir, paths.DirPerm755).
		Err(); err != nil {
		t.Fatalf("create project layout: %v", err)
	}
	if err := fileutil.EnsureDir(authcred.KeystoreEntriesDirPath(root)); err != nil {
		t.Fatalf("create keystore_entries dir: %v", err)
	}

	acc := map[string]any{
		objects.FieldKeyID:            accountID,
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "seat_parity_user",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyPermissions:   []string{"read:*"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	accBytes, err := yaml.Marshal(acc)
	if err != nil {
		t.Fatalf("marshal account: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, accountID+".yaml"), accBytes, paths.FilePerm644); err != nil {
		t.Fatalf("write account: %v", err)
	}
	idxBytes, err := json.Marshal(map[string]any{
		"mappings": map[string]string{accountID: accountID},
	})
	if err != nil {
		t.Fatalf("marshal account index: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, ".account.index"), idxBytes, paths.FilePerm644); err != nil {
		t.Fatalf("write account index: %v", err)
	}
	return root
}

func writeMCPKeystoreEntriesCASBlob(t *testing.T, root, keyID, accountID, rawKey, status string, revoked bool, expiresAt any) (string, string) {
	t.Helper()
	entry := map[string]any{
		objects.FieldKeyID:             keyID,
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		clientInfoAccountID:            accountID,
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawKey),
		objects.FieldKeyRevoked:        revoked,
		objects.FieldKeyStatus:         status,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}
	if expiresAt != nil {
		entry[objects.FieldKeyExpiresAt] = expiresAt
	}
	data, err := yaml.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal keystore entry: %v", err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	dir := authcred.KeystoreEntriesDirPath(root)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatalf("ensure keystore_entries dir: %v", err)
	}
	blobPath := filepath.Join(dir, hash+paths.YAMLExtension)
	if err := fileutil.WriteFile(blobPath, data, paths.FilePerm600); err != nil {
		t.Fatalf("write CAS blob: %v", err)
	}

	idxPath := filepath.Join(dir, ".keystore_entry.index")
	mappings := make(map[string]string)
	if rawIdx, readErr := fileutil.ReadFile(idxPath); readErr == nil {
		var parsed struct {
			Mappings map[string]string `json:"mappings"`
		}
		if json.Unmarshal(rawIdx, &parsed) == nil && parsed.Mappings != nil {
			mappings = parsed.Mappings
		}
	}
	mappings[keyID] = hash
	idxData, err := json.Marshal(map[string]any{"mappings": mappings})
	if err != nil {
		t.Fatalf("marshal keystore index: %v", err)
	}
	if err := fileutil.WriteFile(idxPath, idxData, paths.FilePerm600); err != nil {
		t.Fatalf("write keystore index: %v", err)
	}
	return hash, blobPath
}

func sendTCPInitializeWithCapabilities(t *testing.T, addr string, caps map[string]any) map[string]any {
	t.Helper()
	conn := dialLoopbackTCP(t, addr)
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Errorf("close conn: %v", closeErr)
		}
	}()

	payload, err := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    caps,
			"clientInfo": map[string]any{
				"name":    "keystore-parity-client",
				"version": "1.0",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal init payload: %v", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		t.Fatalf("write init payload: %v", err)
	}
	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read init response: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("unmarshal init response: %v", err)
	}
	return resp
}

func startMCPKeystoreParityTCPServer(t *testing.T, root string) (*Server, string) {
	t.Helper()
	s := NewServer()
	s.SetProjectRoot(root)
	s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.Profile = ToolProfileFull
	s.SetConfig(cfg)
	if err := s.SetToolProfile(ToolProfileFull); err != nil {
		t.Fatalf("SetToolProfile: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if closeErr := ln.Close(); closeErr != nil {
		t.Fatalf("close probe listener: %v", closeErr)
	}

	serveDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_mcp_keystore_entries_parity", "serve TCP for keystore entries parity").
		StartSimple(func() {
			serveDone <- s.ServeTCP(addr)
		})
	t.Cleanup(func() {
		s.RequestProcessShutdown("test complete")
		<-serveDone
	})
	return s, addr
}

// TestMCPKeystoreEntriesAuthParity verifies MCP capabilities.api_key authentication
// against canonical CAS .zqk/process/keystore_entries/ entries, fail-closed negative
// boundaries, cache invalidation on revocation, and CAS-safe updateKeystoreEntry behavior.
func TestMCPKeystoreEntriesAuthParity(t *testing.T) {
	t.Run("tcp_capabilities_api_key_accepts_cas_keystore_entry_and_invalidates_on_revoke", testMCPTCPCapabilitiesAPIKeyParity)
	t.Run("negative_boundaries_reject_revoked_inactive_expired_and_wrong_keys", testMCPKeystoreEntriesNegativeBoundaries)
	t.Run("update_keystore_entry_preserves_cas_blob_integrity_and_updates_non_hash_entries", testMCPUpdateKeystoreEntryCASSafety)
}

func testMCPTCPCapabilitiesAPIKeyParity(t *testing.T) {
	const (
		accountID = "ACC-MCP-PARITY-001"
		keyID     = "KEY-MCP-PARITY-001"
		rawKey    = authcred.AgentPrefix + "mcp_tcp_parity_active_key"
	)
	root := setupMCPKeystoreEntriesProject(t, accountID)
	_, blobPath := writeMCPKeystoreEntriesCASBlob(t, root, keyID, accountID, rawKey, objects.ObjectStatusActive, false, nil)
	s, addr := startMCPKeystoreParityTCPServer(t, root)

	// 1. Live TCP initialize with capabilities.api_key must succeed.
	resp := sendTCPInitializeWithCapabilities(t, addr, map[string]any{
		"api_key": rawKey,
	})
	if errObj, hasErr := resp["error"]; hasErr {
		t.Fatalf("expected capabilities.api_key TCP initialize to succeed, got error: %v", errObj)
	}

	// 2. Direct validateCredentialsAndResolveAccount with capabilities.api_key resolves exact account.
	ctx := pkgctx.NewSystemContext()
	gotAcc, roles, _, err := s.validateCredentialsAndResolveAccount(ctx, map[string]any{}, InitializeParams{
		Capabilities: map[string]any{"api_key": rawKey},
	})
	if err != nil {
		t.Fatalf("validateCredentialsAndResolveAccount(capabilities.api_key): %v", err)
	}
	if gotAcc != accountID || len(roles) != 1 || roles[0] != "developer" {
		t.Fatalf("got account=%q roles=%v, want %q [developer]", gotAcc, roles, accountID)
	}

	// 3. Revoking the CAS entry in place without calling InvalidateKeystore must fail closed on next TCP handshake.
	revokedEntry := map[string]any{
		objects.FieldKeyID:             keyID,
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		clientInfoAccountID:            accountID,
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawKey),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         "revoked",
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}
	revokedBytes, err := yaml.Marshal(revokedEntry)
	if err != nil {
		t.Fatalf("marshal revoked entry: %v", err)
	}
	if err := fileutil.WriteFile(blobPath, revokedBytes, paths.FilePerm600); err != nil {
		t.Fatalf("overwrite blob with revoked status: %v", err)
	}

	revokedResp := sendTCPInitializeWithCapabilities(t, addr, map[string]any{
		"api_key": rawKey,
	})
	if _, hasErr := revokedResp["error"]; !hasErr {
		t.Fatalf("expected revoked keystore_entries key to fail closed on MCP TCP, got: %v", revokedResp)
	}
}

func testMCPKeystoreEntriesNegativeBoundaries(t *testing.T) {
	const accountID = "ACC-MCP-NEG-001"
	root := setupMCPKeystoreEntriesProject(t, accountID)

	const (
		revokedStatusKey = authcred.AgentPrefix + "mcp_neg_revoked_status"
		revokedFlagKey   = authcred.AgentPrefix + "mcp_neg_revoked_flag"
		inactiveKey      = authcred.AgentPrefix + "mcp_neg_inactive"
		expiredStrKey    = authcred.AgentPrefix + "mcp_neg_expired_str"
		expiredTimeKey   = authcred.AgentPrefix + "mcp_neg_expired_time"
		wrongKey         = authcred.AgentPrefix + "mcp_neg_wrong_secret"
	)

	pastTime := time.Now().UTC().Add(-1 * time.Hour)
	writeMCPKeystoreEntriesCASBlob(t, root, "KEY-NEG-1", accountID, revokedStatusKey, "revoked", false, nil)
	writeMCPKeystoreEntriesCASBlob(t, root, "KEY-NEG-2", accountID, revokedFlagKey, objects.ObjectStatusActive, true, nil)
	writeMCPKeystoreEntriesCASBlob(t, root, "KEY-NEG-3", accountID, inactiveKey, "inactive", false, nil)
	writeMCPKeystoreEntriesCASBlob(t, root, "KEY-NEG-4", accountID, expiredStrKey, objects.ObjectStatusActive, false, pastTime.Format(time.RFC3339))
	writeMCPKeystoreEntriesCASBlob(t, root, "KEY-NEG-5", accountID, expiredTimeKey, objects.ObjectStatusActive, false, pastTime)

	_, addr := startMCPKeystoreParityTCPServer(t, root)

	cases := map[string]string{
		"status_revoked":    revokedStatusKey,
		"revoked_flag":      revokedFlagKey,
		"status_inactive":   inactiveKey,
		"expired_string":    expiredStrKey,
		"expired_yaml_time": expiredTimeKey,
		"wrong_secret":      wrongKey,
		"empty_secret":      "",
	}
	for name, presented := range cases {
		resp := sendTCPInitializeWithCapabilities(t, addr, map[string]any{
			"api_key": presented,
		})
		if _, hasErr := resp["error"]; !hasErr {
			t.Errorf("%s: expected TCP initialize error, got success: %v", name, resp)
		}
	}
}

func testMCPUpdateKeystoreEntryCASSafety(t *testing.T) {
	const (
		accountID = "ACC-MCP-UPD-001"
		casKey    = authcred.AgentPrefix + "mcp_upd_cas_blob"
		directKey = authcred.AgentPrefix + "mcp_upd_direct_entry"
		legacyKey = authcred.AgentPrefix + "mcp_upd_legacy_entry"
	)
	root := setupMCPKeystoreEntriesProject(t, accountID)
	s := NewServer()
	s.SetProjectRoot(root)

	// 1. CAS <sha256>.yaml blob with nil storageProvider must NOT be mutated in place.
	origHash, casBlobPath := writeMCPKeystoreEntriesCASBlob(t, root, "KEY-CAS-BLOB", accountID, casKey, objects.ObjectStatusActive, false, nil)
	if err := s.updateKeystoreEntry("KEY-CAS-BLOB", root, map[string]any{objects.FieldKeyLastUsedAt: "2026-12-23T00:00:00Z"}); err != nil {
		t.Fatalf("updateKeystoreEntry on CAS blob without storageProvider: %v", err)
	}
	afterBytes, err := fileutil.ReadFile(casBlobPath)
	if err != nil {
		t.Fatalf("read CAS blob after update: %v", err)
	}
	afterSum := sha256.Sum256(afterBytes)
	if gotHash := hex.EncodeToString(afterSum[:]); gotHash != origHash {
		t.Fatalf("CAS blob hash corrupted: got %s, want %s", gotHash, origHash)
	}

	// 2. Non-hash file in keystore_entries/ is updated cleanly.
	directPath := filepath.Join(authcred.KeystoreEntriesDirPath(root), "KEY-DIRECT.yaml")
	directData, err := yaml.Marshal(map[string]any{
		objects.FieldKeyID:             "KEY-DIRECT",
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		clientInfoAccountID:            accountID,
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(directKey),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
	})
	if err != nil {
		t.Fatalf("marshal direct entry: %v", err)
	}
	if err := fileutil.WriteFile(directPath, directData, paths.FilePerm600); err != nil {
		t.Fatalf("write direct entry: %v", err)
	}
	const wantStamp = "2026-12-23T01:02:03Z"
	if err := s.updateKeystoreEntry("KEY-DIRECT", root, map[string]any{objects.FieldKeyLastUsedAt: wantStamp}); err != nil {
		t.Fatalf("updateKeystoreEntry on non-hash keystore_entries file: %v", err)
	}
	updatedDirect, err := fileutil.ReadFile(directPath)
	if err != nil {
		t.Fatalf("read updated direct entry: %v", err)
	}
	if !strings.Contains(string(updatedDirect), wantStamp) {
		t.Fatalf("expected direct keystore_entries file to contain last_used_at %s, got:\n%s", wantStamp, string(updatedDirect))
	}

	// 3. Legacy .zqk/process/keystore/<id>.yaml continues to update cleanly.
	legacyDir := paths.KeystoreDirPath(root)
	if err := fileutil.EnsureDir(legacyDir); err != nil {
		t.Fatalf("ensure legacy keystore dir: %v", err)
	}
	legacyPath := filepath.Join(legacyDir, "KEY-LEGACY.yaml")
	legacyData, err := yaml.Marshal(map[string]any{
		objects.FieldKeyID:             "KEY-LEGACY",
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		clientInfoAccountID:            accountID,
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(legacyKey),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
	})
	if err != nil {
		t.Fatalf("marshal legacy entry: %v", err)
	}
	if err := fileutil.WriteFile(legacyPath, legacyData, paths.FilePerm600); err != nil {
		t.Fatalf("write legacy entry: %v", err)
	}
	if err := s.updateKeystoreEntry("KEY-LEGACY", root, map[string]any{objects.FieldKeyLastUsedAt: wantStamp}); err != nil {
		t.Fatalf("updateKeystoreEntry on legacy keystore file: %v", err)
	}
	updatedLegacy, err := fileutil.ReadFile(legacyPath)
	if err != nil {
		t.Fatalf("read updated legacy entry: %v", err)
	}
	if !strings.Contains(string(updatedLegacy), wantStamp) {
		t.Fatalf("expected legacy keystore file to contain last_used_at %s, got:\n%s", wantStamp, string(updatedLegacy))
	}
}
