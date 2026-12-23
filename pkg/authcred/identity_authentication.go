package authcred

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// SessionTokenValidator checks that a session-shaped credential names a stored,
// usable session and returns the account bound to it.
type SessionTokenValidator func(projectRoot, token string) (string, error)

var sessionTokenValidator atomic.Pointer[SessionTokenValidator]

// RegisterSessionTokenValidator installs the session lookup used by
// VerifyPresentedCredential. The CLI registers the lookup backed by kernel
// session storage. Until a validator is registered, session-shaped credentials
// are rejected.
func RegisterSessionTokenValidator(validator SessionTokenValidator) {
	if validator == nil {
		sessionTokenValidator.Store(nil)
		return
	}
	sessionTokenValidator.Store(&validator)
}

// validatedSessionAccount returns the account bound to a stored session token
// after the registered session lookup confirms that the session is usable.
func validatedSessionAccount(projectRoot, token string) (string, error) {
	validator := sessionTokenValidator.Load()
	if validator == nil || *validator == nil {
		return "", errfmt.Errorf("unauthorized: session token cannot be validated because session storage is unavailable")
	}
	accountID, err := (*validator)(projectRoot, token)
	if err != nil {
		return "", err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errfmt.Errorf("unauthorized: session has no account_id")
	}
	return accountID, nil
}

func verifySessionToken(projectRoot, token string) error {
	_, err := validatedSessionAccount(projectRoot, token)
	return err
}

// resolvePresentedSessionAccount returns the account bound to a valid session
// token presented in ZQK_API_KEY or, when ZQK_API_KEY is unset, in the verified
// credentials file. Invalid session tokens yield no account.
func resolvePresentedSessionAccount(projectRoot string) (string, bool) {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return "", false
	}
	token := strings.TrimSpace(zqkenv.APIKey().Get())
	if token == "" {
		fileToken, _, err := ResolveFileCredential(ResolveCredentialPath(projectRoot), projectRoot)
		if err != nil {
			return "", false
		}
		token = strings.TrimSpace(fileToken)
	}
	if !LooksLikeSessionToken(token) {
		return "", false
	}
	accountID, err := validatedSessionAccount(projectRoot, token)
	if err != nil {
		return "", false
	}
	return accountID, true
}

// VerifyPresentedCredential checks the credential presented by commands that do
// not pass through session middleware, such as `auth whoami` and `attest record`.
// It applies the same fail-closed rules as the middleware:
//   - an issued API key in ZQK_API_KEY must match an active keystore entry;
//   - a session token in ZQK_API_KEY, or in the verified credentials file, must
//     name a stored session that is active, unexpired, and bound to an account;
//   - without ZQK_API_KEY, the credentials file must verify against the
//     out-of-tree signing key.
//
// Unit tests that bypass authentication keep their existing behavior.
func VerifyPresentedCredential(projectRoot string) error {
	if testing.Testing() && zqkenv.TestBypassAuth().Get() != "0" {
		return nil
	}
	projectRoot = strings.TrimSpace(projectRoot)
	if input := strings.TrimSpace(zqkenv.APIKey().Get()); input != "" {
		if LooksLikeSessionToken(input) {
			return verifySessionToken(projectRoot, input)
		}
		if !LooksLikeIssuedAPIKey(input) {
			return errfmt.Errorf("unauthorized: invalid API key — bare account ID cannot be used directly in %s; supply an issued API key or session token", zqkenv.APIKey().Name())
		}
		if _, err := ResolveAPIKey(projectRoot, input); err != nil {
			return errfmt.Errorf("unauthorized: invalid API key (not an ACC-* id and no keystore match); see POL-AGENT-API-KEY-001")
		}
		return nil
	}

	credPath := ResolveCredentialPath(projectRoot)
	token, _, err := ResolveFileCredential(credPath, projectRoot)
	if err != nil {
		if hint := RecoveryHintForCredentialError(err); hint != "" && !strings.Contains(err.Error(), "auth rebind") {
			return errfmt.Newf("%v (%s)", err, hint)
		}
		return err
	}
	if token == "" {
		return errfmt.Errorf("unauthorized: missing token in credentials file or %s", zqkenv.APIKey().Name())
	}
	if LooksLikeSessionToken(token) {
		return verifySessionToken(projectRoot, token)
	}
	return nil
}
