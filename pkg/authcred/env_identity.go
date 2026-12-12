package authcred

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ResolveActiveAccountFromEnv resolves an explicit caller account identity from
// environment variables (ZQK_API_KEY, ZQK_ACCOUNT_ID, or ZQK_AGENT_ID seat mapping)
// so commands that bypass session middleware (whoami, attest, pre-edit hooks)
// report the exact same per-seat account identity (#2813).
func ResolveActiveAccountFromEnv(projectRoot string) (string, bool) {
	if rawKey := strings.TrimSpace(zqkenv.APIKey().Get()); rawKey != "" {
		if LooksLikeIssuedAPIKey(rawKey) {
			if match, err := ResolveAPIKey(projectRoot, rawKey); err == nil && strings.TrimSpace(match.AccountID) != "" {
				return strings.TrimSpace(match.AccountID), true
			}
		} else if strings.HasPrefix(rawKey, "ACC-") {
			if projectRoot == "" || HasAccountInIndex(projectRoot, rawKey) {
				return rawKey, true
			}
		}
	}

	if acct := strings.TrimSpace(zqkenv.AccountID().Get()); acct != "" {
		return acct, true
	}

	if agentID := strings.TrimSpace(zqkenv.AgentID().Get()); agentID != "" && projectRoot != "" {
		seatAccountID := SeatAccountIDForAgent(agentID)
		if seatAccountID != "" && HasAccountInIndex(projectRoot, seatAccountID) {
			return seatAccountID, true
		}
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
