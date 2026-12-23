package mcp

import (
	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"context"
	"crypto/subtle"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/id_generation"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// key_type values for keystore entries
const (
	keyTypePassword            = "password"
	keyTypePersonalAccessToken = "personal_access_token"
	keyTypeAPIKey              = "api_key"
)

// In-memory pre-auth session bounds (GH-1637: unauthenticated initialize must not write disk files).
const (
	pendingAuthSessionPrefix = "MCP-PENDING-"
	pendingAuthSessionTTL    = 10 * time.Minute
	maxPendingAuthSessions   = 256
)

type pendingAuthSession struct {
	SessionID  string
	ClientID   string
	ClientName string
	CreatedAt  time.Time
}

// createPendingAuthSession allocates a bounded in-memory pre-auth session ID without
// touching .zqk/state/mcp_sessions/ on disk. The session is only persisted once
// authentication succeeds (GH-1637).
func (s *Server) createPendingAuthSession(clientID, clientName string) string {
	now := time.Now().UTC()
	sessionID := fmt.Sprintf("%s%d", pendingAuthSessionPrefix, s.pendingAuthSeq.Add(1))

	s.pendingAuthSessionsMu.Lock()
	defer s.pendingAuthSessionsMu.Unlock()

	if s.pendingAuthSessions == nil {
		s.pendingAuthSessions = make(map[string]pendingAuthSession)
	}
	for id, entry := range s.pendingAuthSessions {
		if now.Sub(entry.CreatedAt) > pendingAuthSessionTTL {
			delete(s.pendingAuthSessions, id)
		}
	}
	if len(s.pendingAuthSessions) >= maxPendingAuthSessions {
		var oldestID string
		var oldestAt time.Time
		for id, entry := range s.pendingAuthSessions {
			if oldestID == emptyValue || entry.CreatedAt.Before(oldestAt) {
				oldestID = id
				oldestAt = entry.CreatedAt
			}
		}
		if oldestID != emptyValue {
			delete(s.pendingAuthSessions, oldestID)
		}
	}
	s.pendingAuthSessions[sessionID] = pendingAuthSession{
		SessionID:  sessionID,
		ClientID:   clientID,
		ClientName: clientName,
		CreatedAt:  now,
	}
	return sessionID
}

// consumePendingAuthSession removes and returns a pending in-memory pre-auth session
// if it exists and has not expired.
func (s *Server) consumePendingAuthSession(sessionID string) (pendingAuthSession, bool) {
	if sessionID == emptyValue {
		return pendingAuthSession{}, false
	}
	s.pendingAuthSessionsMu.Lock()
	defer s.pendingAuthSessionsMu.Unlock()

	entry, ok := s.pendingAuthSessions[sessionID]
	if !ok {
		return pendingAuthSession{}, false
	}
	delete(s.pendingAuthSessions, sessionID)
	if time.Since(entry.CreatedAt) > pendingAuthSessionTTL {
		return pendingAuthSession{}, false
	}
	return entry, true
}

// validateProjectRootForProcessData ensures project root is the real repo root, not source (pkg/mcp, cmd/, etc.).
// Prevents writing process data (mcp_sessions, etc.) into package or command directories.
func validateProjectRootForProcessData(projectRoot string) error {
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not available")
	}
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		abs = filepath.Clean(projectRoot)
	}
	normalized := filepath.ToSlash(abs)
	// Reject if project root is inside pkg/mcp or cmd (would corrupt source tree)
	if strings.Contains(normalized, "/pkg/mcp") || strings.Contains(normalized, "/cmd/") {
		return errfmt.Errorf("project root must be the repository root, not a package or command path (got %s)", projectRoot)
	}
	// Require .zqk/process to exist so we don't write into wrong place
	docsProcess := datacell.ProcessPrimaryDir(abs)
	if info, err := fileutil.Stat(docsProcess); err != nil || !info.IsDir() {
		return errfmt.Errorf("project root must contain %s directory (got %s)", paths.ProcessDir, projectRoot)
	}
	return nil
}

// mcpSessionsDir returns the directory for transient MCP session files.
// Transient MCP session traces and .next_MCP_seq are written under .zqk/state/mcp_sessions/
// so they never dirty or block git checkout and branch switching in .zqk/process/ (GH-966).
func mcpSessionsDir(projectRoot string) string {
	return paths.MCPSessionsDirPath(projectRoot)
}

// migrateLegacyMCPSessionsIfPresent migrates any legacy .next_MCP_seq and session traces from
// .zqk/process/mcp_sessions to .zqk/state/mcp_sessions and cleans up legacy files (GH-966).
func migrateLegacyMCPSessionsIfPresent(projectRoot, stateDir string) {
	legacyDir := datacell.CellCASPrimaryDir(projectRoot, "mcp_sessions")
	if info, err := fileutil.Stat(legacyDir); err != nil || !info.IsDir() {
		return
	}

	legacySeq := filepath.Join(legacyDir, ".next_MCP_seq")
	stateSeq := filepath.Join(stateDir, ".next_MCP_seq")

	if _, err := fileutil.Stat(legacySeq); err == nil {
		if _, err := fileutil.Stat(stateSeq); fileutil.IsNotExist(err) {
			if data, err := fileutil.ReadFile(legacySeq); err == nil {
				_ = fileutil.WriteFile(stateSeq, data, paths.FilePerm600)
			}
		}
		_ = fileutil.Remove(legacySeq)
	}

	entries, err := fileutil.ReadDir(legacyDir)
	if err == nil {
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "MCP-") && strings.HasSuffix(entry.Name(), ".yaml") {
				oldPath := filepath.Join(legacyDir, entry.Name())
				newPath := filepath.Join(stateDir, entry.Name())
				if _, err := fileutil.Stat(newPath); fileutil.IsNotExist(err) {
					_ = fileutil.Rename(oldPath, newPath)
				} else {
					_ = fileutil.Remove(oldPath)
				}
			}
		}
		_ = fileutil.Remove(legacyDir)
	}
}

// createAuthenticationSession persists an MCP session object for an authenticated client.
// Refuses to write disk state when accountID is empty (GH-1637).
// Returns the session ID if successful, or empty string and error if creation fails.
// Uses direct file I/O to avoid import cycle with storage package.
func (s *Server) createAuthenticationSession(ctx context.Context, clientID, clientName, accountID string) (string, error) {
	if strings.TrimSpace(accountID) == emptyValue {
		return "", errfmt.Errorf("cannot persist unauthenticated MCP session without account_id")
	}

	// Get project root and ensure it is the real repo root (never pkg/mcp or cmd/)
	projectRoot := s.GetProjectRoot()
	if err := validateProjectRootForProcessData(projectRoot); err != nil {
		return "", err
	}

	// Sessions directory (must exist before we allocate an ID so the sequence file can be created)
	// Stored under .zqk/state/mcp_sessions/ so it never dirties .zqk/process/ or blocks git checkout (GH-966).
	sessionsDir := mcpSessionsDir(projectRoot)
	if err := fileutil.MkdirAll(sessionsDir, paths.DirPerm755); err != nil {
		return "", errfmt.Newf("failed to create sessions directory").Wrap(err)
	}

	// Migrate legacy sequence file and sessions from .zqk/process/mcp_sessions/ if present
	migrateLegacyMCPSessionsIfPresent(projectRoot, sessionsDir)

	// Generate session ID using the same sequential mechanism as other kinds (cross-process safe)
	generator := id_generation.GetBatchIDGenerator(ctx, sessionsDir, objects.KindMcpSession, "MCP", 3, 1)
	sessionID, err := generator.GenerateNextID()
	if err != nil {
		return "", errfmt.Newf("failed to generate session ID").Wrap(err)
	}

	// Get namespace_id for mcp_session kind (required for validation)
	registry := validation.GetNamespaceRegistry()
	namespaceID := registry.GetNamespaceForKind(objects.KindMcpSession)

	// Create session object
	nowRFC3339 := zqktime.NowRFC3339UTC()
	sessionObj := map[string]any{
		fieldKind:                        objects.KindMcpSession,
		fieldID:                          sessionID,
		fieldNamespaceID:                 namespaceID,
		sessionFieldClientID:             clientID,
		sessionFieldClientName:           clientName,
		sessionFieldAuthenticationStatus: mcpSessionAuthPending,
		sessionFieldLastActivity:         nowRFC3339,
		fieldCreatedAt:                   nowRFC3339,
		fieldCreatedBy:                   pkgctx.SystemAccountID,
		fieldUpdatedAt:                   nowRFC3339,
		fieldUpdatedBy:                   pkgctx.SystemAccountID,
		fieldStatus:                      objects.ObjectStatusInProgress,
		fieldOriginProject:               "zqk",
		fieldOriginSystem:                "zqk",
		fieldSchemaVersion:               objects.DefaultSchemaVersion,
	}
	if accountID != emptyValue {
		sessionObj[clientInfoAccountID] = accountID
	}

	// Write session object directly to file (avoiding storage import cycle)
	sessionFile := filepath.Join(sessionsDir, fmt.Sprintf("%s.yaml", sessionID))

	yamlBytes, err := yaml.Marshal(sessionObj)
	if err != nil {
		return "", errfmt.Newf("failed to marshal session YAML").Wrap(err)
	}
	if err := fileutil.WriteFile(sessionFile, yamlBytes, paths.FilePerm600); err != nil {
		return "", errfmt.Newf("failed to create session file").Wrap(err)
	}

	return sessionID, nil
}

// updateAuthenticationSession updates an authentication session when authentication succeeds
// Uses direct file I/O to avoid import cycle with storage package
func (s *Server) updateAuthenticationSession(_ context.Context, sessionID string, secCtx *pkgctx.SecurityContext, _ map[string]any) error {
	projectRoot := s.GetProjectRoot()
	if err := validateProjectRootForProcessData(projectRoot); err != nil {
		return err
	}

	// Read existing session file: prefer state directory, fallback to legacy process directory
	sessionsDir := mcpSessionsDir(projectRoot)
	sessionFile := filepath.Join(sessionsDir, fmt.Sprintf("%s.yaml", sessionID))

	// Check if file exists in state dir, falling back to legacy process directory
	if _, err := fileutil.Stat(sessionFile); fileutil.IsNotExist(err) {
		legacyDir := datacell.CellCASPrimaryDir(projectRoot, "mcp_sessions")
		legacyFile := filepath.Join(legacyDir, fmt.Sprintf("%s.yaml", sessionID))
		if _, lerr := fileutil.Stat(legacyFile); lerr == nil {
			sessionFile = legacyFile
		} else {
			return errfmt.Errorf("authentication session not found: %s", sessionID)
		}
	}

	// For now, just log the update - full YAML parsing/updating would require more complex logic
	// In production, this should properly parse and update the YAML file
	// For MVP, we'll just append update info or rewrite the file
	file, err := fileutil.OpenFile(sessionFile, fileutil.O_APPEND|fileutil.O_WRONLY, paths.FilePerm644)
	if err != nil {
		return errfmt.Newf("failed to open session file").Wrap(err)
	}
	defer file.Close()

	// Append update information
	fmt.Fprintf(file, "\n# Authentication completed\n")
	fmt.Fprintf(file, "%s: %s\n", sessionFieldAuthenticationStatus, mcpSessionAuthAuthenticated)
	fmt.Fprintf(file, "%s: %s\n", sessionFieldLastActivity, zqktime.NowRFC3339UTC())
	if secCtx != nil {
		if secCtx.AccountID != emptyValue {
			fmt.Fprintf(file, "%s: %s\n", clientInfoAccountID, secCtx.AccountID)
		}
		if len(secCtx.Roles) > 0 {
			fmt.Fprintf(file, "%s:\n", clientInfoRoles)
			for _, role := range secCtx.Roles {
				fmt.Fprintf(file, "  - %s\n", role)
			}
		}
		if len(secCtx.Permissions) > 0 {
			fmt.Fprintf(file, "%s:\n", clientInfoPermissions)
			for _, perm := range secCtx.Permissions {
				fmt.Fprintf(file, "  - %s\n", perm)
			}
		}
	}
	fmt.Fprintf(file, "%s: %s\n", fieldUpdatedAt, zqktime.NowRFC3339UTC())
	fmt.Fprintf(file, "%s: %s\n", fieldUpdatedBy, pkgctx.SystemAccountID)

	return nil
}

// hasCredentials checks if any credentials are provided in clientInfo
func hasCredentials(clientInfo map[string]any) bool {
	if keystoreKeyID, ok := clientInfo[clientInfoKeystoreKeyID].(string); ok && keystoreKeyID != emptyValue {
		return true
	}
	if username, ok := clientInfo[clientInfoUsername].(string); ok && username != emptyValue {
		return true
	}
	if password, ok := clientInfo[clientInfoPassword].(string); ok && password != emptyValue {
		return true
	}
	if oauthToken, ok := clientInfo[clientInfoOAuthTok].(string); ok && oauthToken != emptyValue {
		return true
	}
	if pat, ok := clientInfo[clientInfoPersonalAccessToken].(string); ok && pat != emptyValue {
		return true
	}
	if apiKey, ok := clientInfo["api_key"].(string); ok && strings.TrimSpace(apiKey) != emptyValue {
		return true
	}
	return false
}

// validateCredentialsAndResolveAccount validates credentials and resolves the account
// Returns: accountID, roles, permissions, error
func (s *Server) validateCredentialsAndResolveAccount(ctx context.Context, clientInfo map[string]any, initParams ...InitializeParams) (accountID string, roles, permissions []string, err error) {
	projectRoot := s.GetProjectRoot()
	if projectRoot == emptyValue {
		return "", nil, nil, errfmt.Errorf("project root not available")
	}

	// Check for keystore key ID authentication (requires verifying credential proof)
	if keystoreKeyID, ok := clientInfo[clientInfoKeystoreKeyID].(string); ok && keystoreKeyID != emptyValue {
		return s.validateKeystoreKeyFromClient(ctx, keystoreKeyID, projectRoot, clientInfo, initParams...)
	}

	// Check for username/password authentication
	if username, ok := clientInfo[clientInfoUsername].(string); ok && username != emptyValue {
		password, hasPassword := clientInfo[clientInfoPassword].(string)
		if (!hasPassword || password == emptyValue) && len(initParams) > 0 && initParams[0].Capabilities != nil {
			password, hasPassword = initParams[0].Capabilities["password"].(string)
		}
		if !hasPassword || password == emptyValue {
			return "", nil, nil, errfmt.Errorf("password required for username authentication")
		}
		return s.validateUsernamePassword(ctx, username, password, projectRoot)
	}

	// Check for OAuth token authentication
	if oauthToken, ok := clientInfo[clientInfoOAuthTok].(string); ok && oauthToken != emptyValue {
		return s.validateOAuthToken(ctx, oauthToken, projectRoot)
	}

	// Check for Personal Access Token (PAT) or API key authentication
	if pat, ok := clientInfo[clientInfoPersonalAccessToken].(string); ok && strings.TrimSpace(pat) != emptyValue {
		return s.validatePersonalAccessToken(ctx, pat, projectRoot)
	}
	if apiKey := extractPresentedAPIKey(clientInfo, initParams...); apiKey != emptyValue {
		return s.validatePersonalAccessToken(ctx, apiKey, projectRoot)
	}

	return "", nil, nil, errfmt.Errorf("no valid credentials provided")
}

// extractPresentedAPIKey retrieves a standalone API key or PAT presented in
// MCP initialize capabilities (capabilities.api_key / capabilities.personal_access_token)
// or clientInfo.api_key without touching password fields.
func extractPresentedAPIKey(clientInfo map[string]any, initParams ...InitializeParams) string {
	if len(initParams) > 0 && initParams[0].Capabilities != nil {
		if v, ok := initParams[0].Capabilities["api_key"].(string); ok && strings.TrimSpace(v) != emptyValue {
			return strings.TrimSpace(v)
		}
		if v, ok := initParams[0].Capabilities[clientInfoPersonalAccessToken].(string); ok && strings.TrimSpace(v) != emptyValue {
			return strings.TrimSpace(v)
		}
	}
	if clientInfo != nil {
		if v, ok := clientInfo["api_key"].(string); ok && strings.TrimSpace(v) != emptyValue {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isKeystoreEntryRevokedOrInactive(entry map[string]any) (revoked, inactive bool) {
	if r, ok := entry[objects.FieldKeyRevoked].(bool); ok && r {
		return true, false
	}
	status, _ := entry[objects.FieldKeyStatus].(string)
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", objects.ObjectStatusActive:
		return false, false
	case "revoked", "archived":
		return true, false
	default:
		return false, true
	}
}

func isKeystoreEntryExpired(entry map[string]any, now time.Time) bool {
	switch v := entry[objects.FieldKeyExpiresAt].(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == emptyValue {
			return false
		}
		if expiresTime, parseErr := time.Parse(time.RFC3339Nano, trimmed); parseErr == nil {
			return now.After(expiresTime)
		}
		return false
	case time.Time:
		return !v.IsZero() && now.After(v)
	default:
		return false
	}
}

// validateUsernamePassword validates username/password and resolves account.
// Password is checked against a keystore entry with key_type "password" for the account
// (credential_hash must be a bcrypt hash). If no password keystore entry exists, returns
// "invalid username or password".
func (s *Server) validateUsernamePassword(_ context.Context, username, password, projectRoot string) (accountID string, roles, permissions []string, err error) {
	// Prefer ACC-* via migrate map / username index (account:username files are retired).
	// TRACK: / f021fe6f02
	accountID = authcred.CanonicalAccountID(projectRoot, "account:"+strings.ToLower(username))
	var accountObj map[string]any
	if accountID != emptyValue {
		accountObj, err = s.loadAccountObject(accountID, projectRoot)
	}
	if err != nil || accountObj == nil {
		accountObj, err = s.loadAccountByEmail(username, projectRoot)
		if err != nil {
			return "", nil, nil, errfmt.Errorf("invalid username or password")
		}
	}
	if id, ok := accountObj[objects.FieldKeyID].(string); ok && id != emptyValue {
		accountID = id
	}

	status, _ := accountObj[objects.FieldKeyStatus].(string)
	if status != objects.ObjectStatusActive {
		return "", nil, nil, errfmt.Errorf("account is not active")
	}

	// Find password keystore entry for this account
	keyEntry, _, err := s.findKeystoreEntryByAccountAndType(projectRoot, accountID, keyTypePassword)
	if err != nil || keyEntry == nil {
		return "", nil, nil, errfmt.Errorf("invalid username or password")
	}

	// Check revoked/inactive/expired (same as validateKeystoreKey)
	if revoked, inactive := isKeystoreEntryRevokedOrInactive(keyEntry); revoked || inactive {
		return "", nil, nil, errfmt.Errorf("invalid username or password")
	}
	if isKeystoreEntryExpired(keyEntry, time.Now().UTC()) {
		return "", nil, nil, errfmt.Errorf("invalid username or password")
	}

	storedHash, ok := keyEntry[objects.FieldKeyCredentialHash].(string)
	if !ok || storedHash == emptyValue {
		return "", nil, nil, errfmt.Errorf("invalid username or password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(password)); err != nil {
		return "", nil, nil, errfmt.Errorf("invalid username or password")
	}

	roles, permissions = extractRolesAndPermissions(accountObj)
	return accountID, roles, permissions, nil
}

func lookupPasswordField(m map[string]any) string {
	if m == nil {
		return ""
	}
	for _, k := range [3]string{clientInfoPassword, "keystore_secret", "secret"} {
		if val, ok := m[k].(string); ok && strings.TrimSpace(val) != emptyValue {
			return val
		}
	}
	return ""
}

func extractPasswordProof(clientInfo map[string]any, initParams ...InitializeParams) string {
	if len(initParams) > 0 {
		if v := lookupPasswordField(initParams[0].Capabilities); v != emptyValue {
			return v
		}
	}
	return lookupPasswordField(clientInfo)
}

func lookupAPIKeyField(m map[string]any) string {
	if m == nil {
		return ""
	}
	if v, ok := m[clientInfoPersonalAccessToken].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["api_key"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["keystore_token"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["credential"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["token"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["keystore_secret"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	if v, ok := m["secret"].(string); ok && strings.TrimSpace(v) != emptyValue {
		return v
	}
	return ""
}

func extractAPIKeyProof(clientInfo map[string]any, initParams ...InitializeParams) string {
	if len(initParams) > 0 {
		if v := lookupAPIKeyField(initParams[0].Capabilities); v != emptyValue {
			return v
		}
	}
	return lookupAPIKeyField(clientInfo)
}

// validateKeystoreKey fails closed unless a verifying credential proof is provided
// via validateKeystoreAPIKey or validateKeystoreKeyFromClient. Key IDs alone are never sufficient.
//
//nolint:unparam // permissions return kept for interface consistency
func (s *Server) validateKeystoreKey(ctx context.Context, keyID, projectRoot string) (accountID string, roles, permissions []string, err error) {
	return s.validateKeystoreAPIKey(ctx, keyID, "", projectRoot)
}

func (s *Server) loadKeystoreEntryChecked(keyID, projectRoot string) (map[string]any, error) {
	keyEntry, err := s.loadKeystoreEntry(keyID, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("keystore key not found").Wrap(err)
	}
	return keyEntry, nil
}

// validateKeystoreKeyFromClient validates a keystore key using the proof matching the
// stored key_type so password credentials never flow into API key hashing.
func (s *Server) validateKeystoreKeyFromClient(_ context.Context, keyID, projectRoot string, clientInfo map[string]any, initParams ...InitializeParams) (accountID string, roles, permissions []string, err error) {

	return s.withKeystoreEntry(keyID, projectRoot, func(keyEntry map[string]any, keyType string) (string, []string, []string, error) {
		switch keyType {
		case keyTypePassword:
			passwordProof := extractPasswordProof(clientInfo, initParams...)
			return s.verifyKeystorePasswordEntry(keyEntry, keyID, passwordProof, projectRoot)
		case keyTypePersonalAccessToken, keyTypeAPIKey:
			rawKey := extractAPIKeyProof(clientInfo, initParams...)
			return s.verifyKeystoreAPIKeyEntry(keyEntry, keyID, rawKey, projectRoot)
		default:
			return "", nil, nil, errfmt.Errorf("unsupported keystore key type for authentication")
		}
	})
}

// validateKeystoreAPIKey validates an API key or PAT keystore entry using rawKey.
//
//nolint:unparam // permissions return kept for interface consistency
func (s *Server) validateKeystoreAPIKey(_ context.Context, keyID, rawKey, projectRoot string) (accountID string, roles, permissions []string, err error) {
	if strings.TrimSpace(rawKey) == emptyValue {
		return "", nil, nil, errfmt.Errorf("credential proof required for keystore key authentication")
	}

	return s.withKeystoreEntry(keyID, projectRoot, func(keyEntry map[string]any, keyType string) (string, []string, []string, error) {
		if keyType != keyTypePersonalAccessToken && keyType != keyTypeAPIKey {
			return "", nil, nil, errfmt.Errorf("unsupported keystore key type for API key authentication")
		}
		return s.verifyKeystoreAPIKeyEntry(keyEntry, keyID, rawKey, projectRoot)
	})
}

func (s *Server) verifyKeystorePasswordEntry(keyEntry map[string]any, keyID, passwordProof, projectRoot string) (accountID string, roles, permissions []string, err error) {
	if strings.TrimSpace(passwordProof) == emptyValue {
		return "", nil, nil, errfmt.Errorf("credential proof required for keystore key authentication")
	}
	storedHash, ok := keyEntry[objects.FieldKeyCredentialHash].(string)
	if !ok || strings.TrimSpace(storedHash) == emptyValue {
		return "", nil, nil, errfmt.Errorf("keystore key has no credential hash")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(passwordProof)); err != nil {
		return "", nil, nil, errfmt.Errorf("invalid keystore key credentials")
	}
	return s.finalizeKeystoreEntryAuth(keyEntry, keyID, projectRoot)
}

func (s *Server) verifyKeystoreAPIKeyEntry(keyEntry map[string]any, keyID, rawKey, projectRoot string) (accountID string, roles, permissions []string, err error) {
	if strings.TrimSpace(rawKey) == emptyValue {
		return "", nil, nil, errfmt.Errorf("credential proof required for keystore key authentication")
	}
	storedHash, ok := keyEntry[objects.FieldKeyCredentialHash].(string)
	if !ok || strings.TrimSpace(storedHash) == emptyValue {
		return "", nil, nil, errfmt.Errorf("keystore key has no credential hash")
	}
	normalized := normalizeCredentialHashForPAT(storedHash)
	keyHashHex := authcred.NormalizeCredentialHash(authcred.HashAPIKey(rawKey))
	if normalized == emptyValue || subtle.ConstantTimeCompare([]byte(normalized), []byte(keyHashHex)) != 1 {
		return "", nil, nil, errfmt.Errorf("invalid keystore key credentials")
	}
	return s.finalizeKeystoreEntryAuth(keyEntry, keyID, projectRoot)
}

func (s *Server) finalizeKeystoreEntryAuth(keyEntry map[string]any, keyID, projectRoot string) (accountID string, roles, permissions []string, err error) {
	// Check if key is revoked or inactive
	if revoked, inactive := isKeystoreEntryRevokedOrInactive(keyEntry); revoked {
		return "", nil, nil, errfmt.Errorf("keystore key has been revoked")
	} else if inactive {
		return "", nil, nil, errfmt.Errorf("keystore key is not active")
	}

	// Check if key is expired
	if isKeystoreEntryExpired(keyEntry, time.Now().UTC()) {
		return "", nil, nil, errfmt.Errorf("keystore key has expired")
	}

	// Get account ID from keystore entry
	accountID, ok := keyEntry[clientInfoAccountID].(string)
	if !ok || accountID == emptyValue {
		return "", nil, nil, errfmt.Errorf("keystore key has no associated account")
	}

	// Update last_used_at
	updates := map[string]any{
		objects.FieldKeyLastUsedAt: zqktime.NowRFC3339UTC(),
	}
	if err := s.updateKeystoreEntry(keyID, projectRoot, updates); err != nil {
		// Log but don't fail authentication
		if s.getTraceWriter() != nil {
			logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)
			logging.Fluent(logger).Warn("Failed to update keystore entry last_used_at").
				WithError(err).
				EmitComponent("mcp_server").
				String("trace", "true").
				Log()
		}
	}

	roles, permissions, err = s.loadAccountRolesAndPermissions(accountID, projectRoot)
	if err != nil {
		return "", nil, nil, err
	}
	return accountID, roles, permissions, nil
}

// findKeystoreEntryByAccountAndType finds a keystore entry by account_id and key_type.
// Lists .zqk/process/keystore/*.yaml, parses each, and returns the first match.
// Returns (entry, keyID, nil) or (nil, "", err) if not found.
func (s *Server) findKeystoreEntryByAccountAndType(projectRoot, accountID, keyType string) (map[string]any, string, error) {
	recs, err := authcred.ListKeystoreRecords(projectRoot)
	if err != nil {
		return nil, "", err
	}
	for _, rec := range recs {
		if rec.AccountID() == accountID && rec.KeyType() == keyType {
			return rec.Entry, rec.KeyID, nil
		}
	}
	return nil, "", errfmt.Errorf("no keystore entry for account %s with key_type %s", accountID, keyType)
}

// keystoreEntryWithID holds a keystore entry and its file key ID
type keystoreEntryWithID struct {
	Entry map[string]any
	KeyID string
}

// listKeystoreEntriesByKeyTypes lists keystore entries whose key_type is in keyTypes.
// Reads .zqk/process/keystore/*.yaml and returns matching entries with their key IDs.
func (s *Server) listKeystoreEntriesByKeyTypes(projectRoot string, keyTypes map[string]bool) ([]keystoreEntryWithID, error) {
	recs, err := authcred.ListKeystoreRecords(projectRoot)
	if err != nil {
		return nil, err
	}
	var result []keystoreEntryWithID
	for _, rec := range recs {
		if keyTypes[rec.KeyType()] {
			result = append(result, keystoreEntryWithID{Entry: rec.Entry, KeyID: rec.KeyID})
		}
	}
	return result, nil
}

// normalizeCredentialHashForPAT returns the hex part of credential_hash for PAT comparison.
// Supports stored format "sha256:hex" or plain "hex".
func normalizeCredentialHashForPAT(stored string) string {
	const prefix = "sha256:"
	if strings.HasPrefix(stored, prefix) {
		return strings.TrimSpace(stored[len(prefix):])
	}
	return strings.TrimSpace(stored)
}

// loadKeystoreEntry loads a keystore entry by ID
func (s *Server) loadKeystoreEntry(keyID, projectRoot string) (map[string]any, error) {
	recs, err := authcred.ListKeystoreRecords(projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to read keystore entry").Wrap(err)
	}
	for _, rec := range recs {
		if rec.KeyID == keyID || rec.FileID == keyID {
			return rec.Entry, nil
		}
	}
	return nil, errfmt.Errorf("failed to read keystore entry")
}

// isCASContentHashFilename reports whether fileID is a 64-character lowercase SHA-256 hex digest.
func isCASContentHashFilename(fileID string) bool {
	if len(fileID) != 64 {
		return false
	}
	for i := 0; i < len(fileID); i++ {
		c := fileID[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return false
		}
	}
	return true
}

func resolveKeystoreEntryUpdateTarget(keyID, projectRoot string) (filePath string, casImmutable bool) {
	recs, err := authcred.ListKeystoreRecords(projectRoot)
	if err == nil {
		entriesDir := filepath.Clean(authcred.KeystoreEntriesDirPath(projectRoot))
		for _, rec := range recs {
			if rec.KeyID != keyID && rec.FileID != keyID {
				continue
			}
			if rec.FilePath == emptyValue {
				break
			}
			cleanPath := filepath.Clean(rec.FilePath)
			inEntriesDir := filepath.Clean(filepath.Dir(cleanPath)) == entriesDir
			return cleanPath, inEntriesDir && isCASContentHashFilename(rec.FileID)
		}
	}
	return filepath.Join(paths.KeystoreDirPath(projectRoot), fmt.Sprintf("%s.yaml", keyID)), false
}

type keystoreStorageUpdater interface {
	Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) error
}

// updateKeystoreEntry updates a keystore entry across canonical CAS keystore_entries/
// and legacy keystore/ layouts without corrupting immutable CAS content-hash blobs.
func (s *Server) updateKeystoreEntry(keyID, projectRoot string, updates map[string]any) error {
	if strings.TrimSpace(keyID) == emptyValue || strings.TrimSpace(projectRoot) == emptyValue {
		return errfmt.Errorf("failed to read keystore entry: missing key_id or project_root")
	}

	keyFile, casImmutable := resolveKeystoreEntryUpdateTarget(keyID, projectRoot)
	if casImmutable {
		updater, ok := s.storageProvider.(keystoreStorageUpdater)
		if !ok || updater == nil {
			// Never overwrite an immutable CAS <sha256>.yaml blob in place without storage re-hashing.
			return nil
		}
		sysCtx := pkgctx.NewSystemSecurityContext()
		entry, readErr := updater.Read(context.Background(), sysCtx, keyID)
		if readErr != nil {
			return errfmt.Newf("failed to read keystore entry from storage").Wrap(readErr)
		}
		if entry == nil {
			return errfmt.Errorf("failed to read keystore entry from storage: empty entry")
		}
		for k, v := range updates {
			entry[k] = v
		}
		entry[fieldUpdatedAt] = zqktime.NowRFC3339UTC()
		entry[fieldUpdatedBy] = SystemAccountID
		if updateErr := updater.Update(context.Background(), sysCtx, keyID, entry); updateErr != nil {
			return errfmt.Newf("failed to update keystore entry in storage").Wrap(updateErr)
		}
		authcred.InvalidateKeystore(projectRoot)
		return nil
	}

	// Read existing entry
	data, err := fileutil.ReadFile(keyFile)
	if err != nil {
		return errfmt.Newf("failed to read keystore entry").Wrap(err)
	}

	var entry map[string]any
	if err := yaml.Unmarshal(data, &entry); err != nil {
		return errfmt.Newf("failed to parse keystore entry").Wrap(err)
	}

	// Apply updates
	for k, v := range updates {
		entry[k] = v
	}

	// Update metadata
	entry[fieldUpdatedAt] = zqktime.NowRFC3339UTC()
	entry[fieldUpdatedBy] = SystemAccountID

	// Write back
	updatedData, err := yaml.Marshal(entry)
	if err != nil {
		return errfmt.Newf("failed to marshal keystore entry").Wrap(err)
	}

	if err := fileutil.WriteFile(keyFile, updatedData, paths.FilePerm600); err != nil {
		return errfmt.Newf("failed to write keystore entry").Wrap(err)
	}
	authcred.InvalidateKeystore(projectRoot)
	return nil
}

// validateOAuthToken validates OAuth token and resolves account.
// Not yet implemented: JWT or OAuth introspection can be added per docs/refactoring/BLI-952-AUTH-PLAN.md Phase 3.
func (s *Server) validateOAuthToken(_ context.Context, token, projectRoot string) (accountID string, roles, permissions []string, err error) {
	return "", nil, nil, errfmt.Errorf("OAuth token authentication not yet implemented")
}

// validatePersonalAccessToken validates PAT and resolves account.
// PAT is the secret; we compare its SHA256 digest to keystore entries with key_type
// "personal_access_token" or "api_key" (credential_hash stored as hex or "sha256:hex").
// On match we check revoked/expired, then load account and return roles/permissions.
func (s *Server) validatePersonalAccessToken(_ context.Context, pat, projectRoot string) (accountID string, roles, permissions []string, err error) {
	pat = strings.TrimSpace(pat)
	if pat == emptyValue {
		return "", nil, nil, errfmt.Errorf("empty personal access token")
	}
	patHashHex := authcred.NormalizeCredentialHash(authcred.HashAPIKey(pat))

	keyTypes := map[string]bool{keyTypePersonalAccessToken: true, keyTypeAPIKey: true}
	entries, err := s.listKeystoreEntriesByKeyTypes(projectRoot, keyTypes)
	if err != nil {
		return "", nil, nil, errfmt.Newf("failed to list keystore").Wrap(err)
	}

	for _, item := range entries {
		entry := item.Entry
		storedHash, ok := entry[objects.FieldKeyCredentialHash].(string)
		if !ok || storedHash == emptyValue {
			continue
		}
		normalized := normalizeCredentialHashForPAT(storedHash)
		if normalized == emptyValue {
			continue
		}
		// Constant-time compare to avoid timing leaks
		if subtle.ConstantTimeCompare([]byte(normalized), []byte(patHashHex)) != 1 {
			continue
		}

		// Check revoked/inactive/expired (same as validateKeystoreKey)
		if revoked, inactive := isKeystoreEntryRevokedOrInactive(entry); revoked {
			return "", nil, nil, errfmt.Errorf("personal access token has been revoked")
		} else if inactive {
			return "", nil, nil, errfmt.Errorf("personal access token is not active")
		}
		if isKeystoreEntryExpired(entry, time.Now().UTC()) {
			return "", nil, nil, errfmt.Errorf("personal access token has expired")
		}

		accountID, ok = entry[clientInfoAccountID].(string)
		if !ok || accountID == emptyValue {
			return "", nil, nil, errfmt.Errorf("personal access token has no associated account")
		}

		roles, permissions, err = s.loadAccountRolesAndPermissions(accountID, projectRoot)
		if err != nil {
			return "", nil, nil, err
		}
		return accountID, roles, permissions, nil
	}

	return "", nil, nil, errfmt.Errorf("personal access token authentication not yet implemented")
}

// loadAccountObject loads an account object by ACC-* id (CAS via .account.index).
// Legacy account:username / account-username.yaml paths are retired.
// TRACK: follow-up in kernel backlog
func (s *Server) loadAccountObject(accountID, projectRoot string) (map[string]any, error) {
	accountID = strings.TrimSpace(accountID)
	if canon := authcred.CanonicalAccountID(projectRoot, accountID); canon != "" {
		accountID = canon
	}
	data, ok := authcred.AccountYAML(projectRoot, accountID)
	if !ok {
		return nil, errfmt.Errorf("account not found: %s", accountID)
	}

	var account map[string]any
	if err := yaml.Unmarshal(data, &account); err != nil {
		return nil, errfmt.Newf("failed to parse account file").Wrap(err)
	}

	return account, nil
}

// loadAccountByEmail loads an account object by email
func (s *Server) loadAccountByEmail(email, projectRoot string) (map[string]any, error) {
	var found map[string]any
	authcred.WalkAccountYAML(projectRoot, func(_ string, data []byte) bool {
		var account map[string]any
		if err := yaml.Unmarshal(data, &account); err != nil {
			return true
		}
		if accountEmail, ok := account[objects.FieldKeyEmail].(string); ok && accountEmail == email {
			found = account
			return false
		}
		return true
	})
	if found == nil {
		return nil, errfmt.Errorf("account not found for email: %s", email)
	}
	return found, nil
}

// extractRolesFromAccount is a convenience wrapper around ExtractRolesFromAccount.
// Kept for backward compatibility with existing code.
func extractRolesFromAccount(account map[string]any) []string {
	return ExtractRolesFromAccount(account)
}

// extractPermissionsFromAccount is a convenience wrapper around ExtractPermissionsFromAccount.
// Kept for backward compatibility with existing code.
func extractPermissionsFromAccount(account map[string]any) []string {
	return ExtractPermissionsFromAccount(account)
}

func extractRolesAndPermissions(account map[string]any) ([]string, []string) {
	return extractRolesFromAccount(account), extractPermissionsFromAccount(account)
}

func (s *Server) loadAccountRolesAndPermissions(accountID, projectRoot string) ([]string, []string, error) {
	accountObj, err := s.loadAccountObject(accountID, projectRoot)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to load account").Wrap(err)
	}
	if status, ok := accountObj[objects.FieldKeyStatus].(string); ok && status != emptyValue && status != objects.ObjectStatusActive {
		return nil, nil, errfmt.Errorf("account is not active")
	}
	roles, permissions := extractRolesAndPermissions(accountObj)
	return roles, permissions, nil
}

// loadEnabledAuthStrategies loads enabled authentication strategies from auth_strategy objects
// Returns a map of strategy_type -> enabled (true/false)
func (s *Server) loadEnabledAuthStrategies(_ context.Context) (map[string]bool, error) {
	projectRoot := s.GetProjectRoot()
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root not available")
	}

	strategies := make(map[string]bool)
	configStrategyIDs := make(map[string]bool)
	if cfg := s.GetConfig(); cfg != nil && len(cfg.MCPServer.Security.AuthStrategies) > 0 {
		for _, id := range cfg.MCPServer.Security.AuthStrategies {
			configStrategyIDs[id] = true
		}
	}

	for _, strategy := range authcred.ListAuthStrategyRecords(projectRoot) {
		if !s.isStrategyStatusActive(strategy.Status) {
			continue
		}
		if len(configStrategyIDs) > 0 && !configStrategyIDs[strategy.ID] {
			continue
		}
		if strategy.Enabled {
			strategies[strategy.Type] = true
		}
	}

	return strategies, nil
}

// isStrategyStatusActive checks if a strategy status is active based on lifecycle definition.
// Returns true if status is not terminal, not archived, and not system (error).
// If the auth_strategy lifecycle cannot be loaded, returns false (no fallback to status == "active").
func (s *Server) isStrategyStatusActive(status string) bool {
	loader := objects.GetGlobalLifecycleLoader()
	if loader == nil {
		if s.getTraceWriter() != nil {
			logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)
			logging.Fluent(logger).Debug("auth_strategy lifecycle loader not available; treating strategy status as inactive").
				EmitComponent("mcp_server").
				String("status", status).
				Log()
		}
		return false
	}
	lifecycle, err := loader.LoadLifecycle(objects.KindAuthStrategy)
	if err != nil || lifecycle == nil {
		if s.getTraceWriter() != nil {
			logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)
			logging.Fluent(logger).Debug("auth_strategy lifecycle load failed; treating strategy status as inactive").
				EmitComponent("mcp_server").
				String("status", status).
				WithError(err).
				Log()
		}
		return false
	}
	// Find the status in lifecycle definition
	for _, st := range lifecycle.Statuses {
		if st.Value == status {
			return !st.Terminal && !st.Archive && !st.System
		}
	}
	// Status not found in lifecycle - consider inactive
	return false
}

func (s *Server) withKeystoreEntry(keyID, projectRoot string, fn func(keyEntry map[string]any, keyType string) (string, []string, []string, error)) (string, []string, []string, error) {
	keyEntry, err := s.loadKeystoreEntryChecked(keyID, projectRoot)
	if err != nil {
		return "", nil, nil, err
	}
	keyType, _ := keyEntry[objects.FieldKeyKeyType].(string)
	return fn(keyEntry, keyType)
}
