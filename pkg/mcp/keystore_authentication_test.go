package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// setupKeystoreAuthTest prepares an isolated project tree via [testkit.PrepareIsolatedTempProject].
// Callers must not use t.Parallel(): ZQK_TEST_ROOT uses t.Setenv.
func setupKeystoreAuthTest(t *testing.T) (string, *Server) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     "pkg.mcp.keystore_auth",
		SkipSetupTestEnvironment: true,
		AppendStagesBeforeStorage: func(root string) []testkit.NamedTestStep {
			return []testkit.NamedTestStep{{
				Name: "keystore_layout",
				Fn: func() error {
					if err := paths.LayoutUnder(root).
						Dir(paths.ProcessDir, paths.DirPerm755).
						Dir(paths.ProcessKeystoreDir, paths.DirPerm700).
						Dir(paths.ProcessAccountsDir, paths.DirPerm755).
						Dir(paths.ProcessAuthStrategiesDir, paths.DirPerm755).
						Err(); err != nil {
						return err
					}
					// Mock .account.index for AccountCASPath resolution
					idxPath := filepath.Join(root, paths.ProcessAccountsDir, ".account.index")
					return fileutil.WriteFile(idxPath, []byte(`{"mappings":{"ACC-1785920548450214003-23d25bd5":"ACC-1785920548450214003-23d25bd5","ACC-AUTO-123":"ACC-AUTO-123"}}`), paths.FilePerm644)
				},
			}}
		},
	})
	tmpDir := proj.Root

	server := NewServer()
	initCtx := pkgctx.NewCliInitializationContext(func(string) string { return tmpDir }, tmpDir)
	server.SetCliInitializationContext(initCtx)

	return tmpDir, server
}

func TestValidateKeystoreKey_ValidKey(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	// Create account
	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	// loadAccountObject(ACC-*) reads <id>.yaml (not account-<username>.yaml).
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	data, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, data, paths.FilePerm644) //nolint:errcheck // Test setup

	// Create keystore entry
	const rawKey = "zqk_ak_valid_keystore_token"
	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-001",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawKey),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-001.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	// Validate keystore key with real cryptographic proof
	accountID, roles, permissions, err := server.validateKeystoreAPIKey(ctx, "KEY-001", rawKey, tmpDir)
	if err != nil {
		t.Fatalf("Failed to validate keystore key: %v", err)
	}

	if accountID != "ACC-1785920548450214003-23d25bd5" {
		t.Errorf("Expected account_id 'ACC-1785920548450214003-23d25bd5', got '%s'", accountID)
	}
	if len(roles) != 1 || roles[0] != "developer" {
		t.Errorf("Expected roles ['developer'], got %v", roles)
	}
	_ = permissions // Suppress unused variable warning
}

// TestValidateUsernamePassword_ValidPassword checks that username/password succeeds when
// account has a password keystore entry and bcrypt hash matches.
func TestValidateUsernamePassword_ValidPassword(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	password := "testpassword"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword: %v", err)
	}

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PW",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        "password",
		objects.FieldKeyCredentialHash: string(hash),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PW.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	accountID, roles, permissions, err := server.validateUsernamePassword(ctx, "developer", password, tmpDir)
	if err != nil {
		t.Fatalf("validateUsernamePassword: %v", err)
	}
	if accountID != "ACC-1785920548450214003-23d25bd5" {
		t.Errorf("accountID: got %s", accountID)
	}
	if len(roles) != 1 || roles[0] != "developer" {
		t.Errorf("roles: got %v", roles)
	}
	_ = permissions
}

// TestValidateUsernamePassword_WrongPassword checks that wrong password returns "invalid username or password".
func TestValidateUsernamePassword_WrongPassword(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	hash, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword: %v", err)
	}

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PW",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        "password",
		objects.FieldKeyCredentialHash: string(hash),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PW.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	_, _, _, err = server.validateUsernamePassword(ctx, "developer", "wrongpassword", tmpDir)
	if err == nil {
		t.Fatal("expected error for wrong password")
	}
	if err.Error() != "invalid username or password" {
		t.Errorf("error: got %q", err.Error())
	}
}

// TestValidateUsernamePassword_NoPasswordKeystoreEntry checks that when no password
// keystore entry exists for the account, validation returns "invalid username or password".
func TestValidateUsernamePassword_NoPasswordKeystoreEntry(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup
	// No keystore entry with key_type password for this account

	_, _, _, err := server.validateUsernamePassword(ctx, "developer", "anypassword", tmpDir)
	if err == nil {
		t.Fatal("expected error when no password keystore entry")
	}
	if err.Error() != "invalid username or password" {
		t.Errorf("error: got %q", err.Error())
	}
}

// TestValidateUsernamePassword_RevokedPasswordEntry checks that a revoked password
// keystore entry yields "invalid username or password".
func TestValidateUsernamePassword_RevokedPasswordEntry(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	password := "testpassword"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword: %v", err)
	}

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PW",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        "password",
		objects.FieldKeyCredentialHash: string(hash),
		objects.FieldKeyRevoked:        true,
		objects.FieldKeyRevokedAt:      "2026-01-01T00:00:00Z",
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PW.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	_, _, _, err = server.validateUsernamePassword(ctx, "developer", password, tmpDir)
	if err == nil {
		t.Fatal("expected error for revoked password entry")
	}
	if err.Error() != "invalid username or password" {
		t.Errorf("error: got %q", err.Error())
	}
}

func TestValidateKeystoreKey_RevokedKey(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	// Create keystore entry that is revoked
	const rawKey = "zqk_ak_revoked_keystore_token"
	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-002",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawKey),
		objects.FieldKeyRevoked:        true,
		objects.FieldKeyRevokedAt:      "2026-01-01T00:00:00Z",
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-002.yaml")
	data, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, data, paths.FilePerm600) //nolint:errcheck // Test setup

	// Should fail with revoked error even when matching proof is supplied
	_, _, _, err := server.validateKeystoreAPIKey(ctx, "KEY-002", rawKey, tmpDir)
	if err == nil {
		t.Errorf("Expected error for revoked key, but got none")
	}
	if err != nil && err.Error() != "keystore key has been revoked" {
		t.Errorf("Expected 'keystore key has been revoked' error, got: %v", err)
	}
}

func TestValidateKeystoreKey_ExpiredKey(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	// Create keystore entry that is expired
	const rawKey = "zqk_ak_expired_keystore_token"
	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-003",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawKey),
		objects.FieldKeyExpiresAt:      "2020-01-01T00:00:00Z", // Expired
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-003.yaml")
	data, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, data, paths.FilePerm600) //nolint:errcheck // Test setup

	// Should fail with expired error even when matching proof is supplied
	_, _, _, err := server.validateKeystoreAPIKey(ctx, "KEY-003", rawKey, tmpDir)
	if err == nil {
		t.Errorf("Expected error for expired key, but got none")
	}
	if err != nil && err.Error() != "keystore key has expired" {
		t.Errorf("Expected 'keystore key has expired' error, got: %v", err)
	}
}

func TestLoadEnabledAuthStrategies(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	// Create auth strategy objects
	strategies := []map[string]any{
		{
			objects.FieldKeyID:            "AUTH-001",
			objects.FieldKeyKind:          "auth_strategy",
			objects.FieldKeyStrategyType:  "keystore",
			objects.FieldKeyEnabled:       true,
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyPriority:      1,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyOriginProject: "zqk",
			objects.FieldKeyOriginSystem:  "zqk",
		},
		{
			objects.FieldKeyID:            "AUTH-002",
			objects.FieldKeyKind:          "auth_strategy",
			objects.FieldKeyStrategyType:  "username_password",
			objects.FieldKeyEnabled:       true,
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyPriority:      2,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyOriginProject: "zqk",
			objects.FieldKeyOriginSystem:  "zqk",
		},
		{
			objects.FieldKeyID:            "AUTH-003",
			objects.FieldKeyKind:          "auth_strategy",
			objects.FieldKeyStrategyType:  "oauth",
			objects.FieldKeyEnabled:       false, // Disabled
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyPriority:      3,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyOriginProject: "zqk",
			objects.FieldKeyOriginSystem:  "zqk",
		},
	}

	authStrategiesDir := filepath.Join(tmpDir, paths.ProcessAuthStrategiesDir)
	for _, strategy := range strategies {
		strategyFile := filepath.Join(authStrategiesDir, strategy[objects.FieldKeyID].(string)+".yaml")
		data, _ := yaml.Marshal(strategy)
		_ = fileutil.WriteFile(strategyFile, data, paths.FilePerm644) //nolint:errcheck // Test setup
	}

	// Load enabled strategies
	enabled, err := server.loadEnabledAuthStrategies(ctx)
	if err != nil {
		t.Fatalf("Failed to load auth strategies: %v", err)
	}

	// Should have keystore and username_password enabled, but not oauth
	if !enabled["keystore"] {
		t.Errorf("Expected keystore to be enabled")
	}
	if !enabled["username_password"] {
		t.Errorf("Expected username_password to be enabled")
	}
	if enabled["oauth"] {
		t.Errorf("Expected oauth to be disabled")
	}
}

func TestHasCredentials(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		clientInfo map[string]any
		expected   bool
	}{
		{
			name:       "keystore_key_id",
			clientInfo: map[string]any{"keystore_key_id": "KEY-001"},
			expected:   true,
		},
		{
			name:       "username_password",
			clientInfo: map[string]any{objects.FieldKeyUsername: "developer", "password": "pass123"},
			expected:   true,
		},
		{
			name:       "oauth_token",
			clientInfo: map[string]any{"oauth_token": "token123"},
			expected:   true,
		},
		{
			name:       "personal_access_token",
			clientInfo: map[string]any{"personal_access_token": "pat123"},
			expected:   true,
		},
		{
			name:       "no_credentials",
			clientInfo: map[string]any{},
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := hasCredentials(tt.clientInfo)
			if result != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func patHashHex(pat string) string {
	h := sha256.Sum256([]byte(pat))
	return hex.EncodeToString(h[:])
}

func TestValidatePersonalAccessToken_ValidPAT(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	pat := "my-secret-pat-token"
	credHash := "sha256:" + patHashHex(pat)

	account := map[string]any{
		objects.FieldKeyID:            "ACC-AUTO-123",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "automation",
		objects.FieldKeyRoles:         []string{"automation"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-AUTO-123.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PAT",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-AUTO-123",
		objects.FieldKeyKeyType:        "personal_access_token",
		objects.FieldKeyCredentialHash: credHash,
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PAT.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	accountID, roles, permissions, err := server.validatePersonalAccessToken(ctx, pat, tmpDir)
	if err != nil {
		t.Fatalf("validatePersonalAccessToken: %v", err)
	}
	if accountID != "ACC-AUTO-123" {
		t.Errorf("accountID: got %s", accountID)
	}
	if len(roles) != 1 || roles[0] != "automation" {
		t.Errorf("roles: got %v", roles)
	}
	_ = permissions
}

func TestValidatePersonalAccessToken_InvalidPAT(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	pat := "valid-pat"
	credHash := "sha256:" + patHashHex(pat)

	account := map[string]any{
		objects.FieldKeyID:            "ACC-AUTO-123",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "automation",
		objects.FieldKeyRoles:         []string{"automation"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-AUTO-123.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PAT",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-AUTO-123",
		objects.FieldKeyKeyType:        "personal_access_token",
		objects.FieldKeyCredentialHash: credHash,
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PAT.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	_, _, _, err := server.validatePersonalAccessToken(ctx, "wrong-pat", tmpDir)
	if err == nil {
		t.Fatal("expected error for invalid PAT")
	}
	if err.Error() != "personal access token authentication not yet implemented" {
		t.Errorf("error: got %q", err.Error())
	}
}

func TestValidatePersonalAccessToken_RevokedPAT(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	pat := "my-pat"
	credHash := "sha256:" + patHashHex(pat)

	account := map[string]any{
		objects.FieldKeyID:            "ACC-AUTO-123",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "automation",
		objects.FieldKeyRoles:         []string{"automation"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-AUTO-123.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PAT",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-AUTO-123",
		objects.FieldKeyKeyType:        "personal_access_token",
		objects.FieldKeyCredentialHash: credHash,
		objects.FieldKeyRevoked:        true,
		objects.FieldKeyRevokedAt:      "2026-01-01T00:00:00Z",
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PAT.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	_, _, _, err := server.validatePersonalAccessToken(ctx, pat, tmpDir)
	if err == nil {
		t.Fatal("expected error for revoked PAT")
	}
	if err.Error() != "personal access token has been revoked" {
		t.Errorf("error: got %q", err.Error())
	}
}

func TestValidatePersonalAccessToken_ExpiredPAT(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	pat := "my-pat"
	credHash := "sha256:" + patHashHex(pat)

	account := map[string]any{
		objects.FieldKeyID:            "ACC-AUTO-123",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "automation",
		objects.FieldKeyRoles:         []string{"automation"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-AUTO-123.yaml")
	accountData, _ := yaml.Marshal(account)
	_ = fileutil.WriteFile(accountFile, accountData, paths.FilePerm644) //nolint:errcheck // Test setup

	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PAT",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-AUTO-123",
		objects.FieldKeyKeyType:        "personal_access_token",
		objects.FieldKeyCredentialHash: credHash,
		objects.FieldKeyExpiresAt:      "2020-01-01T00:00:00Z",
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PAT.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	_ = fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600) //nolint:errcheck // Test setup

	_, _, _, err := server.validatePersonalAccessToken(ctx, pat, tmpDir)
	if err == nil {
		t.Fatal("expected error for expired PAT")
	}
	if err.Error() != "personal access token has expired" {
		t.Errorf("error: got %q", err.Error())
	}
}

func TestValidateKeystoreKey_RejectsUnverifiedKeyID(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	if err := fileutil.WriteFile(accountFile, accountData, paths.FilePerm644); err != nil {
		t.Fatalf("write account: %v", err)
	}

	rawAPIKey := "zqk_ak_real_keystore_secret_123"
	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-UNVERIFIED",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        keyTypeAPIKey,
		objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawAPIKey),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-UNVERIFIED.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	if err := fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600); err != nil {
		t.Fatalf("write keystore: %v", err)
	}

	// 1. Direct validateKeystoreKey without secret MUST fail closed.
	if _, _, _, err := server.validateKeystoreKey(ctx, "KEY-UNVERIFIED", tmpDir); err == nil {
		t.Fatal("F-SEC-001: validateKeystoreKey without secret must fail closed")
	}

	// 2. validateCredentialsAndResolveAccount with keystore_key_id alone MUST fail closed.
	if _, _, _, err := server.validateCredentialsAndResolveAccount(ctx, map[string]any{
		clientInfoKeystoreKeyID: "KEY-UNVERIFIED",
	}); err == nil {
		t.Fatal("F-SEC-001: capabilities.keystore_key_id alone must never grant authenticated access")
	}

	// 3. validateCredentialsAndResolveAccount with wrong secret MUST fail closed.
	if _, _, _, err := server.validateCredentialsAndResolveAccount(ctx, map[string]any{
		clientInfoKeystoreKeyID: "KEY-UNVERIFIED",
	}, InitializeParams{
		Capabilities: map[string]any{
			clientInfoKeystoreKeyID: "KEY-UNVERIFIED",
			"secret":                "wrong-secret",
		},
	}); err == nil {
		t.Fatal("F-SEC-001: keystore_key_id with wrong secret must fail closed")
	}

	// 4. validateCredentialsAndResolveAccount with matching secret MUST succeed.
	gotAcc, _, _, err := server.validateCredentialsAndResolveAccount(ctx, map[string]any{
		clientInfoKeystoreKeyID: "KEY-UNVERIFIED",
	}, InitializeParams{
		Capabilities: map[string]any{
			clientInfoKeystoreKeyID: "KEY-UNVERIFIED",
			"secret":                rawAPIKey,
		},
	})
	if err != nil || gotAcc != "ACC-1785920548450214003-23d25bd5" {
		t.Fatalf("expected verified keystore_key_id+secret to succeed, got account=%q err=%v", gotAcc, err)
	}
}

func TestValidateKeystoreKey_PasswordKeyType(t *testing.T) {
	tmpDir, server := setupKeystoreAuthTest(t)
	ctx := pkgctx.NewSystemContext()

	account := map[string]any{
		objects.FieldKeyID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "developer",
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
	}
	accountFile := filepath.Join(tmpDir, paths.ProcessAccountsDir, "ACC-1785920548450214003-23d25bd5.yaml")
	accountData, _ := yaml.Marshal(account)
	if err := fileutil.WriteFile(accountFile, accountData, paths.FilePerm644); err != nil {
		t.Fatalf("write account: %v", err)
	}

	pw := "pw-keystore-check"
	pwHash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	keystoreEntry := map[string]any{
		objects.FieldKeyID:             "KEY-PW-CHECK",
		objects.FieldKeyKind:           "keystore_entry",
		clientInfoAccountID:            "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        keyTypePassword,
		objects.FieldKeyCredentialHash: string(pwHash),
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  "zqk",
		objects.FieldKeyOriginSystem:   "zqk",
	}
	keystoreFile := filepath.Join(tmpDir, paths.ProcessKeystoreDir, "KEY-PW-CHECK.yaml")
	keystoreData, _ := yaml.Marshal(keystoreEntry)
	if err := fileutil.WriteFile(keystoreFile, keystoreData, paths.FilePerm600); err != nil {
		t.Fatalf("write keystore: %v", err)
	}

	if _, _, _, err := server.validateCredentialsAndResolveAccount(ctx, map[string]any{
		clientInfoKeystoreKeyID: "KEY-PW-CHECK",
	}, InitializeParams{
		Capabilities: map[string]any{
			clientInfoKeystoreKeyID: "KEY-PW-CHECK",
			"password":              "wrong-pw",
		},
	}); err == nil {
		t.Fatal("expected wrong password for password keystore key to fail closed")
	}

	gotAcc, _, _, err := server.validateCredentialsAndResolveAccount(ctx, map[string]any{
		clientInfoKeystoreKeyID: "KEY-PW-CHECK",
	}, InitializeParams{
		Capabilities: map[string]any{
			clientInfoKeystoreKeyID: "KEY-PW-CHECK",
			"password":              pw,
		},
	})
	if err != nil || gotAcc != "ACC-1785920548450214003-23d25bd5" {
		t.Fatalf("expected verified password keystore_key_id to succeed, got account=%q err=%v", gotAcc, err)
	}
}
