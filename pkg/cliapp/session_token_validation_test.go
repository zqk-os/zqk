package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

type stubSessionStorage struct {
	storage.ObjectStorageProvider
	mu       sync.RWMutex
	sessions map[string]map[string]any
	readErr  error
}

func (s *stubSessionStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.readErr != nil {
		return nil, s.readErr
	}
	obj, ok := s.sessions[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return obj, nil
}

func registerStubSessions(t *testing.T, root string, sessions map[string]map[string]any, readErr error) *stubSessionStorage {
	t.Helper()
	stub := &stubSessionStorage{sessions: sessions, readErr: readErr}
	RegisterStorageForProjectRoot(root, stub)
	t.Cleanup(func() {
		UnregisterStorageForProjectRoot(root)
	})
	return stub
}

func activeSessionFixture(accountID string, updatedAt, expiresAt any) map[string]any {
	return map[string]any{
		objects.FieldKeyKind:      objects.KindZqkSession,
		objects.FieldKeyAccountID: accountID,
		objects.FieldKeyStatus:    zqksession.StatusActive,
		objects.FieldKeyUpdatedAt: updatedAt,
		objects.FieldKeyExpiresAt: expiresAt,
	}
}

func setupTempSessionStore(t *testing.T, sessions map[string]map[string]any) string {
	t.Helper()
	root := t.TempDir()
	registerStubSessions(t, root, sessions, nil)
	return root
}

func TestValidateStoredSessionToken_ValidAndTokenHandling(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	future := now.Add(2 * time.Hour).Format(time.RFC3339Nano)
	root := setupTempSessionStore(t, map[string]map[string]any{
		"ZS-VALID-01": activeSessionFixture("  ACC-ALICE  ", now.Format(time.RFC3339Nano), future),
	})

	acct, err := ValidateStoredSessionToken(root, "ZS-VALID-01")
	require.NoError(t, err)
	assert.Equal(t, "ACC-ALICE", acct)

	acctWithSuffix, err := ValidateStoredSessionToken(root, "  ZS-VALID-01|secret-material-do-not-echo  ")
	require.NoError(t, err)
	assert.Equal(t, "ACC-ALICE", acctWithSuffix)
}

func TestSessionTokenValidator_WiredIntoAuthcredInit(t *testing.T) {
	now := time.Now().UTC()
	root := setupTempSessionStore(t, map[string]map[string]any{
		"ZS-WIRE-01": activeSessionFixture("ACC-WIRED", now, now.Add(time.Hour)),
	})

	t.Setenv(zqkenv.TestBypassAuth().Key, "0")
	t.Setenv(zqkenv.APIKey().Key, "ZS-WIRE-01|opaque")
	require.NoError(t, authcred.VerifyPresentedCredential(root))

	t.Setenv(zqkenv.APIKey().Key, "ZS-UNKNOWN-99|opaque")
	require.Error(t, authcred.VerifyPresentedCredential(root))
}

func TestValidateStoredSessionToken_NegativeBoundariesAndNoSecretEcho(t *testing.T) {
	t.Parallel()

	root := setupTempSessionStore(t, map[string]map[string]any{
		"ZS-NIL-OBJ": nil,
	})

	const secretPart = "top-secret-token-value-9988"
	cases := []struct {
		name      string
		root      string
		token     string
		wantError string
	}{
		{name: "empty_token", root: root, token: "   ", wantError: "session not found"},
		{name: "empty_id_before_pipe", root: root, token: "|" + secretPart, wantError: "session not found"},
		{name: "empty_project_root", root: "   ", token: "ZS-X|" + secretPart, wantError: "session not found"},
		{name: "missing_session", root: root, token: "ZS-MISSING|" + secretPart, wantError: "session not found"},
		{name: "nil_stored_object", root: root, token: "ZS-NIL-OBJ|" + secretPart, wantError: "session not found"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acct, err := ValidateStoredSessionToken(tc.root, tc.token)
			require.Error(t, err)
			assert.Empty(t, acct)
			assert.Contains(t, err.Error(), tc.wantError)
			assert.NotContains(t, err.Error(), secretPart)
		})
	}

	errRoot := t.TempDir()
	registerStubSessions(t, errRoot, nil, errors.New("backend unavailable"))
	_, err := ValidateStoredSessionToken(errRoot, "ZS-ANY|"+secretPart)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
	assert.NotContains(t, err.Error(), secretPart)
}

func TestValidateStoredSessionToken_StorageInitFailure(t *testing.T) {
	t.Parallel()

	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("blocker"), paths.FilePerm644))

	_, err := ValidateStoredSessionToken(blocker, "ZS-BLOCKED|secret-xyz")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage not available to validate session")
	assert.NotContains(t, err.Error(), "secret-xyz")
}

type sessionSecurityCase struct {
	name      string
	obj       map[string]any
	wantAcct  string
	wantError string
}

func sessionObjectRejectionCases(now time.Time) []sessionSecurityCase {
	// Intentionally outside the zqk_session lifecycle to verify case-insensitive revoked rejection.
	revokedStatus := "ReVoKeD"
	return []sessionSecurityCase{
		{name: "nil_object", obj: nil, wantError: "session not found"},
		{
			name:      "wrong_kind",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive},
			wantError: "session not found",
		},
		{
			name:      "missing_account_id",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "   ", objects.FieldKeyStatus: zqksession.StatusActive},
			wantError: "session has no account_id",
		},
		{
			name:      "revoked_bool_true",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyRevoked: true},
			wantError: "session is revoked",
		},
		{
			name:      "revoked_string_true",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyRevoked: " TRUE "},
			wantError: "session is revoked",
		},
		{
			name:      "status_revoked_case_insensitive",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: revokedStatus},
			wantError: "session is revoked",
		},
		{
			name:      "status_completed_not_active",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusCompleted},
			wantError: "session is not active",
		},
		{
			name:      "invalid_expires_at_malformed_string",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyExpiresAt: "not-a-valid-timestamp"},
			wantError: "invalid expires_at",
		},
		{
			name:      "invalid_expires_at_zero_time",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyExpiresAt: time.Time{}},
			wantError: "invalid expires_at",
		},
		{
			name:      "expired_expires_at_rfc3339",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyExpiresAt: now.Add(-time.Hour).Format(time.RFC3339Nano)},
			wantError: "session has expired",
		},
		{
			name:      "idle_timeout_elapsed",
			obj:       map[string]any{objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-1", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyExpiresAt: now.Add(time.Hour), objects.FieldKeyUpdatedAt: now.Add(-10 * time.Minute)},
			wantError: "session has expired",
		},
	}
}

func TestValidateStoredSessionObject_SecurityMatrix(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(cfgDir, "zqk.yaml"),
		[]byte("session:\n  idle_timeout: \"2m\"\n"),
		paths.FilePerm644,
	))

	now := time.Now().UTC()
	cases := append(sessionObjectRejectionCases(now), sessionSecurityCase{
		name: "valid_active_with_empty_kind_and_empty_expiry",
		obj: map[string]any{
			objects.FieldKeyAccountID: "ACC-BOB",
			objects.FieldKeyStatus:    zqksession.StatusActive,
			objects.FieldKeyRevoked:   false,
			objects.FieldKeyExpiresAt: "   ",
			objects.FieldKeyUpdatedAt: now,
		},
		wantAcct: "ACC-BOB",
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acct, err := ValidateStoredSessionObject(root, tc.obj)
			if tc.wantError != "" {
				require.Error(t, err)
				assert.Empty(t, acct)
				assert.Contains(t, err.Error(), tc.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantAcct, acct)
		})
	}
}

func TestSessionHelpers_RevokedTimeAndExpiry(t *testing.T) {
	t.Parallel()

	assert.True(t, sessionMarkedRevoked(true))
	assert.False(t, sessionMarkedRevoked(false))
	assert.True(t, sessionMarkedRevoked("true"))
	assert.True(t, sessionMarkedRevoked(" True "))
	assert.False(t, sessionMarkedRevoked("false"))
	assert.False(t, sessionMarkedRevoked(42))

	now := time.Now().UTC().Truncate(time.Microsecond)
	parsedTime, ok := sessionTime(now)
	assert.True(t, ok)
	assert.Equal(t, now, parsedTime)

	_, ok = sessionTime(time.Time{})
	assert.False(t, ok)

	parsedStr, ok := sessionTime(" " + now.Format(time.RFC3339Nano) + " ")
	assert.True(t, ok)
	assert.True(t, now.Equal(parsedStr))

	_, ok = sessionTime("   ")
	assert.False(t, ok)
	_, ok = sessionTime("bad-ts")
	assert.False(t, ok)
	_, ok = sessionTime(12345)
	assert.False(t, ok)

	expired, invalid := sessionExpiryPassed(nil)
	assert.False(t, expired)
	assert.False(t, invalid)

	expired, invalid = sessionExpiryPassed("  ")
	assert.False(t, expired)
	assert.False(t, invalid)

	expired, invalid = sessionExpiryPassed(12345)
	assert.False(t, expired)
	assert.True(t, invalid)

	expired, invalid = sessionExpiryPassed(now.Add(-time.Minute))
	assert.True(t, expired)
	assert.False(t, invalid)

	expired, invalid = sessionExpiryPassed(now.Add(time.Minute))
	assert.False(t, expired)
	assert.False(t, invalid)
}

func TestValidateStoredSessionToken_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	root := setupTempSessionStore(t, map[string]map[string]any{
		"ZS-RACE-OK":  activeSessionFixture("ACC-RACE", now, now.Add(time.Hour)),
		"ZS-RACE-REV": {objects.FieldKeyKind: objects.KindZqkSession, objects.FieldKeyAccountID: "ACC-RACE", objects.FieldKeyStatus: zqksession.StatusActive, objects.FieldKeyRevoked: true},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("session_token_race_worker", "concurrent session token validation").StartSimple(func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			if idx%2 == 0 {
				acct, err := ValidateStoredSessionToken(root, "ZS-RACE-OK|nonce")
				if err != nil || acct != "ACC-RACE" {
					errCh <- errors.New("expected active session validation to succeed")
				}
				return
			}
			_, err := ValidateStoredSessionToken(root, "ZS-RACE-REV|nonce")
			if err == nil || !strings.Contains(err.Error(), "revoked") {
				errCh <- errors.New("expected revoked session rejection")
			}
		})
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent validation failure: %v", err)
	}
}
