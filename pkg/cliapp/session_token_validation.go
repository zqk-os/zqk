package cli

import (
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func init() {
	authcred.RegisterSessionTokenValidator(validateStoredSessionToken)
}

// validateStoredSessionToken applies the session lookup used by AuthMiddleware:
// the session object is read from kernel storage and must carry an account_id.
// It also rejects sessions that are no longer usable: sessions whose status is
// not active, including completed sessions ended by logout or idle expiry and
// archived sessions, sessions marked revoked, and sessions whose expires_at has
// passed or whose idle timeout has elapsed.
//
// The CLI command packages that skip session middleware import this package, so
// the validator is registered wherever those commands run.
// Errors do not include the presented token.
func validateStoredSessionToken(projectRoot, token string) (string, error) {
	sessionID := strings.TrimSpace(token)
	if idx := strings.Index(sessionID, "|"); idx != -1 {
		sessionID = sessionID[:idx]
	}
	if sessionID == "" || strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("unauthorized: session not found")
	}

	sp, err := GetObjectStorageForCommand(nil, projectRoot)
	if err != nil || sp == nil {
		return "", errfmt.Errorf("unauthorized: storage not available to validate session")
	}
	sessionObj, err := sp.Read(context.Background(), pkgctx.NewSystemSecurityContext(), sessionID)
	if err != nil || sessionObj == nil {
		return "", errfmt.Errorf("unauthorized: session not found")
	}

	return ValidateStoredSessionObject(projectRoot, sessionObj)
}

// ValidateStoredSessionToken checks that token names a stored session that is
// active, unexpired, and bound to an account, and returns that account.
// Middleware session lookup and VerifyPresentedCredential share these rules.
func ValidateStoredSessionToken(projectRoot, token string) (string, error) {
	return validateStoredSessionToken(projectRoot, token)
}

// ValidateStoredSessionObject applies the usability checks for a session object
// that has already been read from kernel storage. The session must be a
// zqk_session with an account_id, must not be revoked, must have status active,
// and must be within expires_at and the idle timeout.
func ValidateStoredSessionObject(projectRoot string, sessionObj map[string]any) (string, error) {
	if sessionObj == nil {
		return "", errfmt.Errorf("unauthorized: session not found")
	}
	if kind, _ := sessionObj[objects.FieldKeyKind].(string); kind != "" && kind != objects.KindZqkSession {
		return "", errfmt.Errorf("unauthorized: session not found")
	}
	accountID, _ := sessionObj[objects.FieldKeyAccountID].(string)
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errfmt.Errorf("unauthorized: session has no account_id")
	}
	if sessionMarkedRevoked(sessionObj[objects.FieldKeyRevoked]) {
		return "", errfmt.Errorf("unauthorized: session is revoked")
	}
	status, _ := sessionObj[objects.FieldKeyStatus].(string)
	status = strings.TrimSpace(status)
	if strings.EqualFold(status, "revoked") {
		return "", errfmt.Errorf("unauthorized: session is revoked")
	}
	if status != zqksession.StatusActive {
		return "", errfmt.Errorf("unauthorized: session is not active")
	}
	if expired, bad := sessionExpiryPassed(sessionObj[objects.FieldKeyExpiresAt]); bad {
		return "", errfmt.Errorf("unauthorized: session has an invalid expires_at")
	} else if expired {
		return "", errfmt.Errorf("unauthorized: session has expired")
	}
	if idleTimeout := zqksession.GetIdleTimeout(projectRoot); idleTimeout > 0 {
		if updatedAt, ok := sessionTime(sessionObj[objects.FieldKeyUpdatedAt]); ok && time.Since(updatedAt) > idleTimeout {
			return "", errfmt.Errorf("unauthorized: session has expired")
		}
	}
	return accountID, nil
}

func sessionMarkedRevoked(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	default:
		return false
	}
}

func sessionTime(value any) (time.Time, bool) {
	switch v := value.(type) {
	case time.Time:
		return v, !v.IsZero()
	case string:
		if strings.TrimSpace(v) == "" {
			return time.Time{}, false
		}
		parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
		if err != nil {
			return time.Time{}, false
		}
		return parsed, true
	default:
		return time.Time{}, false
	}
}

// sessionExpiryPassed returns whether expires_at is in the past, and whether the
// value is present but unparseable.
func sessionExpiryPassed(value any) (expired bool, invalid bool) {
	switch v := value.(type) {
	case nil:
		return false, false
	case string:
		if strings.TrimSpace(v) == "" {
			return false, false
		}
	}
	parsed, ok := sessionTime(value)
	if !ok {
		return false, true
	}
	return time.Now().UTC().After(parsed), false
}
