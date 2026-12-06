package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestIsSystemAccount_RejectsPrefixSpoofing(t *testing.T) {
	t.Parallel()

	assert.True(t, isSystemAccount(pkgctx.SystemAccountID))
	assert.True(t, isSystemAccount("system:scheduler"))

	for _, spoofed := range []string{
		pkgctx.SystemAccountID + "-FAKE",
		pkgctx.SystemAccountID + "2",
		pkgctx.SystemAccountID + "_attacker",
		"viewer",
		"",
	} {
		assert.False(t, isSystemAccount(spoofed), "spoofed account ID %q must not match system account", spoofed)
		sec := InitializeSecurityContextFromMCP(map[string]any{"account_id": spoofed})
		assert.NotContains(t, sec.Roles, "admin", "spoofed account ID %q must not escalate to admin", spoofed)
		assert.Equal(t, []string{"viewer"}, sec.Roles)
		assert.Equal(t, []string{"read:*"}, sec.Permissions)
	}
}
