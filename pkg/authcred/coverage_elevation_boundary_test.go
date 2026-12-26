// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package authcred

import (
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func makeNonEmptyDirBlocker(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "keep"), []byte("x")); err != nil {
		t.Fatal(err)
	}
}

func TestEnvelope_HomeErrorsProjectIDAndWriteBoundaries(t *testing.T) {
	t.Setenv(zqkenv.OSHome().Name(), "")
	if _, err := CredentialSigningKeyPath(); err == nil {
		t.Fatal("expected error with empty HOME")
	}
	if HasCredentialSigningKey() {
		t.Fatal("HasCredentialSigningKey should be false with empty HOME")
	}
	if _, err := LoadCredentialSigningKey(); err == nil {
		t.Fatal("LoadCredentialSigningKey expected error with empty HOME")
	}
	if _, err := RotateCredentialSigningKey(); err == nil {
		t.Fatal("RotateCredentialSigningKey expected error with empty HOME")
	}
	if _, err := SignCredentialEnvelope(t.TempDir(), "ACC-1", 0); err == nil {
		t.Fatal("SignCredentialEnvelope expected error with empty HOME")
	}
	if _, err := SignMCPDelegationToken(t.TempDir(), &pkgctx.SecurityContext{AccountID: "ACC-1"}, 1, time.Minute); err == nil {
		t.Fatal("SignMCPDelegationToken expected error with empty HOME")
	}

	// File blocking $HOME/.zqk causes MkdirAll to fail in RotateCredentialSigningKey.
	blockedHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), blockedHome)
	if err := fileutil.WriteSecureFile(filepath.Join(blockedHome, paths.ProjectDataDir), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := RotateCredentialSigningKey(); err == nil {
		t.Fatal("expected MkdirAll failure when $HOME/.zqk is a file")
	}

	// Non-empty directory at cred_signing.key causes WriteSecureFile to fail.
	dirKeyHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), dirKeyHome)
	keyPath, err := CredentialSigningKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	makeNonEmptyDirBlocker(t, keyPath)
	if _, err := RotateCredentialSigningKey(); err == nil {
		t.Fatal("expected WriteSecureFile failure when key path is a non-empty dir")
	}

	// Malformed key content triggers invalid signing key error.
	badKeyHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), badKeyHome)
	badKeyPath, err := CredentialSigningKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Dir(badKeyPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(badKeyPath, []byte("not-hex\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredentialSigningKey(); err == nil {
		t.Fatal("expected invalid signing key error for malformed hex")
	}
}

func TestEnvelope_ProjectIDValidationAndWriteSignedBoundaries(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	if _, err := RotateCredentialSigningKey(); err != nil {
		t.Fatal(err)
	}

	if IsValidProjectID(ProjectIDPrefix + "short") {
		t.Fatal("short project ID should be invalid")
	}
	if id, err := EnsureProjectID("   "); err != nil || id != "" {
		t.Fatalf("EnsureProjectID(blank) = (%q, %v), want empty nil", id, err)
	}
	validID, err := GenerateProjectID()
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteProjectID("", validID); err == nil {
		t.Fatal("WriteProjectID empty root expected error")
	}
	root := t.TempDir()
	if err := WriteProjectID(root, "bad-project-id"); err == nil {
		t.Fatal("WriteProjectID invalid id expected error")
	}
	idPath := paths.ProjectIDPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(idPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(idPath, []byte("corrupt-id\n")); err != nil {
		t.Fatal(err)
	}
	if got := ReadProjectID(root); got != "" {
		t.Fatalf("ReadProjectID(corrupt) = %q, want empty", got)
	}

	blockedRoot := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := WriteProjectID(blockedRoot, validID); err == nil {
		t.Fatal("WriteProjectID on blocked .zqk expected error")
	}
	if _, err := EnsureProjectID(blockedRoot); err == nil {
		t.Fatal("EnsureProjectID on blocked .zqk expected error")
	}
	if _, err := SignCredentialEnvelope(blockedRoot, "ACC-1", 0); err == nil {
		t.Fatal("SignCredentialEnvelope on blocked project_id expected error")
	}

	dirTargetRoot := t.TempDir()
	makeNonEmptyDirBlocker(t, paths.ProjectIDPath(dirTargetRoot))
	if err := WriteProjectID(dirTargetRoot, validID); err == nil {
		t.Fatal("WriteProjectID on non-empty dir expected error")
	}

	// WriteSignedCredential boundaries.
	if err := WriteSignedCredential("", root, "ACC-1", 0); err == nil {
		t.Fatal("WriteSignedCredential empty path expected error")
	}
	if err := WriteSignedCredential(filepath.Join(root, "cred"), root, "", 0); err == nil {
		t.Fatal("WriteSignedCredential empty account expected error")
	}
	regFile := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteSecureFile(regFile, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := WriteSignedCredential(filepath.Join(regFile, "cred"), "", "ACC-1", 0); err == nil {
		t.Fatal("WriteSignedCredential blocked parent dir expected error")
	}
	dirCred := filepath.Join(t.TempDir(), "cred-dir")
	makeNonEmptyDirBlocker(t, dirCred)
	if err := WriteSignedCredential(dirCred, "", "ACC-1", 0); err == nil {
		t.Fatal("WriteSignedCredential dir target expected error")
	}
}

func TestEnvelope_InspectVerifyRecoveryAndDelegationPayloadBoundaries(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	key, err := RotateCredentialSigningKey()
	if err != nil {
		t.Fatal(err)
	}

	if RecoveryHintForCredentialError(nil) != "" {
		t.Fatal("nil err hint should be empty")
	}
	if RecoveryHintForCredentialError(errors.New("unrelated")) != "" {
		t.Fatal("unrelated err hint should be empty")
	}
	if isProjectLocalCredential(filepath.Join(home, "cred"), "") {
		t.Fatal("empty projectRoot isProjectLocalCredential should be false")
	}
	if _, err := InspectCredentialEnvelopeUnverified(CredentialEnvelopePrefix + "!!!bad!!!.sig"); err == nil {
		t.Fatal("expected invalid base64 payload error")
	}
	badJSONB64 := base64.RawURLEncoding.EncodeToString([]byte("{not-json"))
	if _, err := InspectCredentialEnvelopeUnverified(CredentialEnvelopePrefix + badJSONB64 + ".sig"); err == nil {
		t.Fatal("expected malformed json payload error")
	}
	if _, err := VerifyCredentialEnvelope("plain-token", ""); err == nil {
		t.Fatal("expected non-envelope error")
	}

	// Sign crafted payloads with the active workstation key to test post-MAC validation paths.
	signRaw := func(payload string) string {
		b64 := base64.RawURLEncoding.EncodeToString([]byte(payload))
		sig := base64.RawURLEncoding.EncodeToString(computeEnvelopeMAC(key, b64))
		return CredentialEnvelopePrefix + b64 + "." + sig
	}
	if _, err := VerifyCredentialEnvelope(signRaw("{bad-json"), ""); err == nil {
		t.Fatal("expected malformed payload error after valid MAC")
	}
	if _, err := VerifyCredentialEnvelope(signRaw(`{"version":"v1","account_id":""}`), ""); err == nil {
		t.Fatal("expected incomplete envelope error")
	}
	if _, err := VerifyCredentialEnvelope(signRaw(`{"version":"v1","account_id":"ACC-1","expires_at":"not-rfc3339"}`), ""); err == nil {
		t.Fatal("expected invalid expires_at error")
	}

	// MCP delegation token post-MAC payload decode and JSON unmarshal errors.
	badDelB64 := "!!!bad-b64!!!"
	badDelSig := base64.RawURLEncoding.EncodeToString(computeDelegationMAC(key, badDelB64))
	if _, err := VerifyMCPDelegationToken(MCPDelegationTokenPrefix+badDelB64+"."+badDelSig, ""); err == nil {
		t.Fatal("expected invalid payload encoding error for MCP delegation")
	}
	badDelJSONSig := base64.RawURLEncoding.EncodeToString(computeDelegationMAC(key, badJSONB64))
	if _, err := VerifyMCPDelegationToken(MCPDelegationTokenPrefix+badJSONB64+"."+badDelJSONSig, ""); err == nil {
		t.Fatal("expected malformed JSON payload error for MCP delegation")
	}
}

func TestIdentityAuthAndEnvResolution_SessionFileAndBypassBoundaries(t *testing.T) {
	home, root, credPath := setupIsolatedCredProject(t)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "")

	t.Cleanup(func() { RegisterSessionTokenValidator(nil) })

	// Default test bypass returns nil immediately.
	if err := VerifyPresentedCredential(root); err != nil {
		t.Fatalf("VerifyPresentedCredential with test bypass = %v", err)
	}
	if got := SeatAccountIDForAgent("   "); got != "" {
		t.Fatalf("SeatAccountIDForAgent(blank) = %q", got)
	}
	if got := canonDir(filepath.Join(home, "nonexistent-sub")); !strings.HasSuffix(got, "nonexistent-sub") {
		t.Fatalf("canonDir(nonexistent) = %q", got)
	}
	if _, ok := lookupAccountIDForIssuedToken("", "deadbeef"); ok {
		t.Fatal("lookupAccountIDForIssuedToken empty root should fail")
	}

	// Disable test bypass to exercise real file credential verification paths.
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	// World-writable credentials file fails closed with no rebind hint (hits direct return err).
	writeLegacyCredentialFile(t, credPath, "ACC-LEGACY\n")
	if err := fileutil.Chmod(credPath, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPresentedCredential(root); err == nil {
		t.Fatal("expected permission error for 0666 credentials file")
	}
	if _, ok := resolvePresentedSessionAccount(root); ok {
		t.Fatal("resolvePresentedSessionAccount should fail when credentials file errors")
	}

	// Signed non-session credential succeeds in VerifyPresentedCredential and returns false for session lookup.
	if err := fileutil.Chmod(credPath, 0o600); err != nil {
		t.Fatal(err)
	}
	writeSignedCredentialForTest(t, credPath, root, "ACC-USER-1", time.Hour)
	if err := VerifyPresentedCredential(root); err != nil {
		t.Fatalf("VerifyPresentedCredential(signed ACC) = %v", err)
	}
	if _, ok := resolvePresentedSessionAccount(root); ok {
		t.Fatal("signed ACC credential is not a session token")
	}

	// Signed session credential in file exercises validator error and success paths.
	writeSignedCredentialForTest(t, credPath, root, "ZS-FILE-1", time.Hour)
	RegisterSessionTokenValidator(func(_, _ string) (string, error) {
		return "", errors.New("expired session")
	})
	if err := VerifyPresentedCredential(root); err == nil {
		t.Fatal("expected session validation failure")
	}
	if _, ok := resolvePresentedSessionAccount(root); ok {
		t.Fatal("expected false when session validator errors")
	}
	RegisterSessionTokenValidator(func(_, _ string) (string, error) {
		return "ACC-SESSION-OWNER", nil
	})
	if err := VerifyPresentedCredential(root); err != nil {
		t.Fatalf("VerifyPresentedCredential(signed session) = %v", err)
	}
	if acc, ok := ResolveActiveAccountFromEnv(root); !ok || acc != "ACC-SESSION-OWNER" {
		t.Fatalf("ResolveActiveAccountFromEnv(file session) = (%q, %v)", acc, ok)
	}

	// Non-empty unrecognized ZQK_API_KEY skips file session fallback and returns false.
	t.Setenv(zqkenv.APIKey().Name(), "unknown-opaque-key")
	if acc, ok := ResolveActiveAccountFromEnv(root); ok || acc != "" {
		t.Fatalf("ResolveActiveAccountFromEnv(unknown key) = (%q, %v), want empty false", acc, ok)
	}
}

func TestKeystoreCacheAndDedupe_ErrorAndAliasBoundaries(t *testing.T) {
	t.Parallel()

	// readKeystoreDir error when path is a regular file.
	tmp := t.TempDir()
	regFile := filepath.Join(tmp, "not-a-dir")
	if err := fileutil.WriteSecureFile(regFile, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readKeystoreDir(regFile); err == nil {
		t.Fatal("readKeystoreDir(file) expected error")
	}
	if got := appendKeystoreDirStamp(nil, regFile); !strings.Contains(string(got), "E") {
		t.Fatalf("appendKeystoreDirStamp(file) missing error marker: %q", string(got))
	}

	// appendKeystoreDirStamp skips subdirectories; keystoreDirsStamp dedupes duplicate dirs.
	dirWithSub := filepath.Join(tmp, "ks")
	if err := fileutil.EnsureDir(filepath.Join(dirWithSub, "nested")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dirWithSub, keystoreEntryIndexFile), []byte("{bad-json")); err != nil {
		t.Fatal(err)
	}
	if m := readKeystoreIndexMappings(dirWithSub); m != nil {
		t.Fatalf("readKeystoreIndexMappings(bad json) = %v, want nil", m)
	}
	if s1, s2 := keystoreDirsStamp(dirWithSub, dirWithSub), keystoreDirsStamp(dirWithSub); s1 != s2 {
		t.Fatalf("duplicate dir stamp mismatch: %v vs %v", s1, s2)
	}

	// dedupeIssuedKeystoreRecords unindexed duplicate fails closed when second copy is revoked.
	dupActive := KeystoreRecord{
		FileID: "h1",
		KeyID:  "KEY-DUP",
		Entry:  map[string]any{objects.FieldKeyStatus: objects.ObjectStatusActive},
	}
	dupRevoked := KeystoreRecord{
		FileID: "h2",
		KeyID:  "KEY-DUP",
		Entry:  map[string]any{objects.FieldKeyRevoked: true},
	}
	deduped := dedupeIssuedKeystoreRecords([]KeystoreRecord{dupActive, dupRevoked}, nil)
	if len(deduped) != 1 || !deduped[0].Revoked() {
		t.Fatalf("expected unindexed duplicate revocation to fail closed, got %+v", deduped)
	}
}

func TestListKeystoreRecords_BlockedAndUnifiedAliasBoundaries(t *testing.T) {
	t.Parallel()

	// ListKeystoreRecords error when issuedDir or legacyDir is blocked by regular file.
	blockedIssued := t.TempDir()
	issuedPath := issuedKeystoreDirPath(blockedIssued)
	if err := fileutil.EnsureDir(filepath.Dir(issuedPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(issuedPath, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := ListKeystoreRecords(blockedIssued); err == nil {
		t.Fatal("expected ListKeystoreRecords error when keystore_entries is a file")
	}

	blockedLegacy := t.TempDir()
	legacyPath := paths.KeystoreDirPath(blockedLegacy)
	if err := fileutil.EnsureDir(filepath.Dir(legacyPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(legacyPath, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := ListKeystoreRecords(blockedLegacy); err == nil {
		t.Fatal("expected ListKeystoreRecords error when legacy keystore is a file")
	}

	// Alias keystore -> keystore_entries exercises legacyDir == issuedDir branch (missing & present).
	sameDirRoot := t.TempDir()
	paths.AddPathAlias(sameDirRoot, paths.PathAliasKeystore, filepath.Join(paths.ProjectDataDir, "process", keystoreEntriesDirName))
	if _, err := ListKeystoreRecords(sameDirRoot); err == nil {
		t.Fatal("expected error when unified keystore dir is missing")
	}
	if err := fileutil.EnsureDir(issuedKeystoreDirPath(sameDirRoot)); err != nil {
		t.Fatal(err)
	}
	if recs, err := ListKeystoreRecords(sameDirRoot); err != nil || len(recs) != 0 {
		t.Fatalf("expected empty unified keystore records, got (%v, %v)", recs, err)
	}
}

func TestCASAccountsRolesStatusAndSeating_Boundaries(t *testing.T) {
	t.Parallel()

	if loadActiveAccounts("") != nil || loadRoleRecords("") != nil {
		t.Fatal("empty root loaders should return nil")
	}

	// casYAML ReadFile error when target <hash>.yaml is a directory.
	root := t.TempDir()
	accDir := paths.AccountsDirPath(root)
	if err := fileutil.EnsureDir(accDir); err != nil {
		t.Fatal(err)
	}
	dirHash := filepath.Join(accDir, "dirhash.yaml")
	if err := fileutil.EnsureDir(dirHash); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(accDir, "badyaml.yaml"), []byte(": [invalid")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(accDir, "noid.yaml"), []byte("username: anon\nstatus: active\n")); err != nil {
		t.Fatal(err)
	}
	accIndex := `{"mappings":{"NOT-ACC":"noid","ACC-DIR":"dirhash","ACC-MISS":"missing","ACC-BAD":"badyaml","ACC-NOID":"noid"}}`
	if err := fileutil.WriteSecureFile(paths.AccountIndexPath(root), []byte(accIndex)); err != nil {
		t.Fatal(err)
	}
	accs, err := collectActiveAccounts(root)
	if err != nil {
		t.Fatalf("collectActiveAccounts error = %v", err)
	}
	if len(accs) != 1 || accs[0].ID != "ACC-NOID" {
		t.Fatalf("collectActiveAccounts = %+v, want single ACC-NOID", accs)
	}

	// collectRoleRecords via index: missing file, empty id fallback, and duplicate role dedup.
	rolesDir := paths.RolesDirPath(root)
	if err := fileutil.EnsureDir(rolesDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(rolesDir, "r1.yaml"), []byte("role_id: planner\nstatus: active\npermissions:\n  - agent:orchestrate\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(rolesDir, "r2.yaml"), []byte("id: ROL-DUP\nrole_id: dup\nstatus: active\n")); err != nil {
		t.Fatal(err)
	}
	roleIndex := `{"mappings":{"ROL-MISS":"missing","ROL-NOID":"r1","ROL-DUP-A":"r2","ROL-DUP-B":"r2"}}`
	if err := fileutil.WriteSecureFile(paths.RoleIndexPath(root), []byte(roleIndex)); err != nil {
		t.Fatal(err)
	}
	roles, err := collectRoleRecords(root)
	if err != nil {
		t.Fatalf("collectRoleRecords error = %v", err)
	}
	if len(roles) < 2 {
		t.Fatalf("expected at least 2 parsed roles, got %+v", roles)
	}

	// findPlannerAccount & accountIsPlanner branches.
	memDir := MemoryDirectory{
		RoleList: []RoleRecord{
			{ID: "ROL-PLANNER", RoleID: "planner", Permissions: []string{PermissionAgentOrchestrate}},
		},
		AccountList: []AccountRecord{
			{ID: "ACC-PLAN", Roles: []string{"planner"}},
			{ID: "ACC-DOER", Roles: []string{"doer"}},
		},
	}
	if got := findPlannerAccount(memDir, "planner"); got != "ACC-PLAN" {
		t.Fatalf("findPlannerAccount = %q, want ACC-PLAN", got)
	}
	if accountIsPlanner(memDir, AccountRecord{ID: "ACC-DOER", Roles: []string{"doer"}}) {
		t.Fatal("doer account should not be planner")
	}

	// WriteIdentityStatus write error when target is a non-empty directory.
	statusRoot := t.TempDir()
	makeNonEmptyDirBlocker(t, IdentityStatusPath(statusRoot))
	WriteIdentityStatus(statusRoot, IdentityStatus{AccountID: "ACC-ERR"})

	// WriteSeatKey write error when target is a non-empty directory.
	seatRoot := t.TempDir()
	makeNonEmptyDirBlocker(t, SeatKeyPath(seatRoot, "ACC-SEAT-DIR"))
	if err := WriteSeatKey(seatRoot, "ACC-SEAT-DIR", "secret"); err == nil {
		t.Fatal("WriteSeatKey on non-empty dir expected error")
	}
}
