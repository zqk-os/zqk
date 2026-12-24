package authcred

import (
	"crypto/subtle"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ResolveSeatAccountFromAgentEnv resolves a registered per-seat account ID from
// ZQK_AGENT_ID (e.g. "worker-a" -> "ACC-AGENT-WORKER-A") (#2813).
func ResolveSeatAccountFromAgentEnv(projectRoot string) (string, bool) {
	if agentID := strings.TrimSpace(zqkenv.AgentID().Get()); agentID != "" && projectRoot != "" {
		seatAccountID := SeatAccountIDForAgent(agentID)
		if canonicalID, ok := LookupAccountIDInIndex(projectRoot, seatAccountID); ok {
			return canonicalID, true
		}
	}
	return "", false
}

// lookupAccountIDForIssuedToken returns the public account ID (ACC-*) associated
// with an active keystore record matching digestHex, without returning any credential material.
func lookupAccountIDForIssuedToken(projectRoot, digestHex string) (string, bool) {
	recs, err := ListKeystoreRecords(projectRoot)
	if err != nil {
		return "", false
	}
	now := time.Now().UTC()
	for _, rec := range recs {
		kt := rec.KeyType()
		if kt != keyTypeAPIKey && kt != keyTypePersonalAccessToken {
			continue
		}
		if rec.Revoked() {
			continue
		}
		if expiresAt := strings.TrimSpace(rec.ExpiresAt()); expiresAt != "" {
			if t, parseErr := time.Parse(time.RFC3339Nano, expiresAt); parseErr == nil && now.After(t) {
				continue
			}
		}
		if subtle.ConstantTimeCompare([]byte(NormalizeCredentialHash(rec.CredentialHash())), []byte(digestHex)) != 1 {
			continue
		}
		if accID := strings.TrimSpace(rec.AccountID()); accID != "" {
			return accID, true
		}
	}
	return "", false
}

func resolveAccountFromAPIKeyInput(projectRoot, input string) (string, bool) {
	switch {
	case LooksLikeSessionToken(input):
		return resolvePresentedSessionAccount(projectRoot)
	case LooksLikeIssuedAPIKey(input):
		digest := NormalizeCredentialHash(HashIdentity(input))
		return lookupAccountIDForIssuedToken(projectRoot, digest)
	case strings.HasPrefix(input, "ACC-"):
		return LookupAccountIDInIndex(projectRoot, input)
	default:
		return "", false
	}
}

// ResolveActiveAccountFromEnv resolves an explicit caller account identity from
// environment variables (ZQK_API_KEY, ZQK_ACCOUNT_ID, or ZQK_AGENT_ID seat mapping)
// so commands that bypass session middleware (whoami, pre-edit hooks)
// report the exact same per-seat account identity (#2813).
func ResolveActiveAccountFromEnv(projectRoot string) (string, bool) {
	if input := strings.TrimSpace(zqkenv.APIKey().Get()); input != "" && projectRoot != "" {
		if accID, ok := resolveAccountFromAPIKeyInput(projectRoot, input); ok {
			return accID, true
		}
	}

	if acct := strings.TrimSpace(zqkenv.AccountID().Get()); acct != "" {
		return acct, true
	}

	if acct, ok := ResolveSeatAccountFromAgentEnv(projectRoot); ok {
		return acct, true
	}

	// A signed login credential can carry the session ID. Report the account
	// bound to that stored session when no explicit environment identity is set.
	if strings.TrimSpace(zqkenv.APIKey().Get()) == "" {
		return resolvePresentedSessionAccount(projectRoot)
	}
	return "", false
}

// SeatAccountIDForAgent normalizes an agent seat name (e.g. "worker-a") to its
// canonical kernel account ID ("ACC-AGENT-WORKER-A").
func SeatAccountIDForAgent(agentID string) string {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToUpper(trimmed), "ACC-") {
		return strings.ToUpper(trimmed)
	}
	var b strings.Builder
	b.WriteString("ACC-AGENT-")
	for _, r := range strings.ToUpper(trimmed) {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}
