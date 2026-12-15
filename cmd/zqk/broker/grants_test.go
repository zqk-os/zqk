package broker

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type grantFixture struct {
	projectRoot string
	store       *guard.CapabilityGrantStore
	signer      *guard.CapabilityGrantSigner
	trusted     map[string]ed25519.PublicKey
}

func newGrantFixture(t *testing.T) grantFixture {
	t.Helper()
	projectRoot := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)
	signer, err := guard.NewCapabilityGrantSigner(keyID, "ops-approver", priv)
	require.NoError(t, err)
	trusted := map[string]ed25519.PublicKey{keyID: pub}
	store, err := guard.NewCapabilityGrantStore(projectRoot, trusted)
	require.NoError(t, err)
	return grantFixture{projectRoot: projectRoot, store: store, signer: signer, trusted: trusted}
}

func (f grantFixture) issue(t *testing.T, req guard.IssueCapabilityGrantRequest) *guard.CapabilityGrant {
	t.Helper()
	if req.Reason == "" {
		req.Reason = "test"
	}
	g, err := f.store.IssueCapabilityGrant(req, f.signer)
	require.NoError(t, err)
	return g
}

func runGrantsListJSON(t *testing.T, projectRoot string, extra ...string) GrantsListReport {
	t.Helper()
	args := append([]string{"grants", "list", "--json"}, extra...)
	out, err := runBrokerCmd(t, projectRoot, args...)
	require.NoError(t, err)
	var report GrantsListReport
	require.NoError(t, json.Unmarshal([]byte(out), &report), out)
	return report
}

func TestNewBrokerCmd_GrantsAndAuditSubcommands(t *testing.T) {
	root := NewBrokerCmd()
	names := map[string]bool{}
	for _, sub := range root.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["grants"])
	assert.True(t, names["audit"])

	grantsNames := map[string]bool{}
	for _, c := range newGrantsCmd().Commands() {
		grantsNames[c.Name()] = true
	}
	assert.True(t, grantsNames["list"])
	assert.True(t, grantsNames["revoke"])
}

func TestBrokerGrantsList_EmptyInventory(t *testing.T) {
	root := t.TempDir()

	human, err := runBrokerCmd(t, root, "grants", "list")
	require.NoError(t, err)
	assert.Contains(t, human, "No capability grants found.")

	report := runGrantsListJSON(t, root)
	assert.Equal(t, 0, report.Count)
	assert.NotNil(t, report.Grants, "empty inventory must serialize as [] not null")
	assert.Empty(t, report.Grants)

	raw, err := runBrokerCmd(t, root, "grants", "list", "--json")
	require.NoError(t, err)
	assert.Contains(t, raw, `"grants": []`)
}

func TestBrokerGrantsList_StatusesAndFilters(t *testing.T) {
	f := newGrantFixture(t)

	active := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-DEV", Lifetime: guard.LifetimeStanding})
	other := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "pkg.publish", Role: "release", Lifetime: guard.LifetimeStanding})
	toRevoke := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-OPS", Lifetime: guard.LifetimeStanding})
	expired := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "docker.build", Principal: "ACC-OLD", Lifetime: guard.LifetimeUntil,
		Now: time.Now().UTC().Add(-2 * time.Hour), ExpiresIn: time.Hour,
	})
	consumed := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "secret.sync", Principal: "ACC-ONCE", Lifetime: guard.LifetimeOnce})

	_, err := f.store.RevokeCapabilityGrant(toRevoke.ID, "ops", "rotated")
	require.NoError(t, err)
	_, err = f.store.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{Capability: "secret.sync", Principal: "ACC-ONCE"})
	require.NoError(t, err)

	all := runGrantsListJSON(t, f.projectRoot)
	assert.Equal(t, 5, all.Count)
	statusByID := map[string]string{}
	for _, g := range all.Grants {
		statusByID[g.ID] = g.Status
	}
	assert.Equal(t, "active", statusByID[active.ID])
	assert.Equal(t, "active", statusByID[other.ID])
	assert.Equal(t, "revoked", statusByID[toRevoke.ID])
	assert.Equal(t, "expired", statusByID[expired.ID])
	assert.Equal(t, "consumed", statusByID[consumed.ID])
	assert.Equal(t, 2, all.StatusCount["active"])
	assert.Equal(t, 1, all.StatusCount["revoked"])

	t.Run("status filter active", func(t *testing.T) {
		r := runGrantsListJSON(t, f.projectRoot, "--status", "active")
		assert.Equal(t, 2, r.Count)
	})
	t.Run("spent alias maps to consumed", func(t *testing.T) {
		r := runGrantsListJSON(t, f.projectRoot, "--status", "SPENT")
		require.Equal(t, 1, r.Count)
		assert.Equal(t, consumed.ID, r.Grants[0].ID)
	})
	t.Run("capability filter", func(t *testing.T) {
		r := runGrantsListJSON(t, f.projectRoot, "--capability", "docker.build")
		assert.Equal(t, 3, r.Count)
	})
	t.Run("principal and status combined", func(t *testing.T) {
		r := runGrantsListJSON(t, f.projectRoot, "--principal", "ACC-OPS", "--status", "revoked")
		require.Equal(t, 1, r.Count)
		assert.Equal(t, toRevoke.ID, r.Grants[0].ID)
	})
	t.Run("no match yields empty list", func(t *testing.T) {
		r := runGrantsListJSON(t, f.projectRoot, "--capability", "nope.nothing")
		assert.Equal(t, 0, r.Count)
	})
	t.Run("json never leaks signature material", func(t *testing.T) {
		raw, runErr := runBrokerCmd(t, f.projectRoot, "grants", "list", "--json")
		require.NoError(t, runErr)
		assert.NotContains(t, raw, `"signature"`)
		assert.NotContains(t, raw, "PRIVATE KEY")
	})
	t.Run("human output lists ids statuses and targets", func(t *testing.T) {
		human, runErr := runBrokerCmd(t, f.projectRoot, "grants", "list", "--status", "active")
		require.NoError(t, runErr)
		assert.Contains(t, human, active.ID+"  [active]  capability=docker.build lifetime=standing account=ACC-DEV")
		assert.Contains(t, human, "role=release")
		assert.Contains(t, human, "2 grant(s)")
	})
	t.Run("expiring grant shows expires_at", func(t *testing.T) {
		human, runErr := runBrokerCmd(t, f.projectRoot, "grants", "list", "--status", "expired")
		require.NoError(t, runErr)
		assert.Contains(t, human, "expires_at=")
	})
}

func TestBrokerGrantsList_FailClosed(t *testing.T) {
	t.Run("invalid status carries CLIUsage hint", func(t *testing.T) {
		_, err := runBrokerCmd(t, t.TempDir(), "grants", "list", "--status", "bogus")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `invalid --status "bogus"`)
		assert.Contains(t, err.Error(), "broker grants list --status active")
	})

	t.Run("corrupt grant file fails closed with doctor hint", func(t *testing.T) {
		f := newGrantFixture(t)
		g := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-DEV", Lifetime: guard.LifetimeStanding})
		path := filepath.Join(guard.CapabilityGrantsDir(f.projectRoot), g.ID+".json")
		require.NoError(t, fileutil.WriteFile(path, []byte("{not-json"), 0o600))

		_, err := runBrokerCmd(t, f.projectRoot, "grants", "list")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "broker doctor")
	})

	t.Run("non-directory .zqk fails closed", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, ".zqk"), []byte("x"), 0o600))
		_, err := runBrokerCmd(t, root, "grants", "list")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "broker doctor")
	})

	t.Run("unknown flag", func(t *testing.T) {
		_, err := runBrokerCmd(t, t.TempDir(), "grants", "list", "--nope")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown flag")
	})
}

func TestBrokerGrantsRevoke_Success(t *testing.T) {
	f := newGrantFixture(t)
	g := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-DEV", Lifetime: guard.LifetimeStanding})

	out, err := runBrokerCmd(t, f.projectRoot, "grants", "revoke", g.ID, "--reason", "no longer needed", "--json")
	require.NoError(t, err)
	var rep GrantRevokeReport
	require.NoError(t, json.Unmarshal([]byte(out), &rep), out)
	assert.Equal(t, g.ID, rep.GrantID)
	assert.Equal(t, "docker.build", rep.Capability)
	assert.Equal(t, "active", rep.PreviousStatus)
	assert.Equal(t, "revoked", rep.Status)
	assert.Equal(t, "no longer needed", rep.Reason)
	assert.NotEmpty(t, rep.RevokedBy)
	assert.False(t, rep.RevokedAt.IsZero())

	// A fresh store (new process view) must see the revocation and the authorizer must deny.
	fresh, err := guard.NewCapabilityGrantStore(f.projectRoot, f.trusted)
	require.NoError(t, err)
	assert.True(t, fresh.IsRevoked(g.ID))
	_, authErr := fresh.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{Capability: "docker.build", Principal: "ACC-DEV"})
	require.Error(t, authErr, "revoked grant must no longer authorize requests")

	listed := runGrantsListJSON(t, f.projectRoot, "--status", "revoked")
	require.Equal(t, 1, listed.Count)
	assert.Equal(t, g.ID, listed.Grants[0].ID)

	entries, err := guard.ReadJournalEntries(f.projectRoot)
	require.NoError(t, err)
	found := false
	for _, e := range entries {
		if e["event_type"] == "capability_grant_revoke" && e["grant_id"] == g.ID {
			found = true
			assert.Equal(t, "no longer needed", e["reason"])
		}
	}
	assert.True(t, found, "revocation must be journaled")
}

func TestBrokerGrantsRevoke_HumanOutputAndExpiredGrantRevocable(t *testing.T) {
	f := newGrantFixture(t)
	expired := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "docker.build", Principal: "ACC-OLD", Lifetime: guard.LifetimeUntil,
		Now: time.Now().UTC().Add(-2 * time.Hour), ExpiresIn: time.Hour,
	})
	out, err := runBrokerCmd(t, f.projectRoot, "grants", "revoke", "  "+expired.ID+"  ", "--reason", "cleanup")
	require.NoError(t, err)
	assert.Contains(t, out, "Capability grant revoked: "+expired.ID)
	assert.Contains(t, out, "capability=docker.build")
}

func TestBrokerGrantsRevoke_FailClosedWithUsageHints(t *testing.T) {
	f := newGrantFixture(t)
	g := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-DEV", Lifetime: guard.LifetimeStanding})

	tests := []struct {
		name    string
		args    []string
		wantErr []string
	}{
		{"missing reason", []string{"grants", "revoke", g.ID}, []string{"--reason is required", "broker grants revoke " + g.ID + " --reason"}},
		{"blank reason", []string{"grants", "revoke", g.ID, "--reason", "   "}, []string{"--reason is required"}},
		{"blank id", []string{"grants", "revoke", "   ", "--reason", "x"}, []string{"grant id is required", "broker grants revoke <CGR-id>"}},
		{"write grant id routed to grant revoke", []string{"grants", "revoke", "GRT-123-abcd", "--reason", "x"}, []string{"protected-path write grant", " grant revoke GRT-123-abcd"}},
		{"malformed id", []string{"grants", "revoke", "bogus-1", "--reason", "x"}, []string{"invalid capability grant id", "broker grants list"}},
		{"unknown grant", []string{"grants", "revoke", "CGR-0-deadbeef", "--reason", "x"}, []string{"not found", "broker grants list"}},
		{"missing arg", []string{"grants", "revoke", "--reason", "x"}, []string{"accepts 1 arg"}},
		{"extra arg", []string{"grants", "revoke", g.ID, "CGR-2", "--reason", "x"}, []string{"accepts 1 arg"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runBrokerCmd(t, f.projectRoot, tc.args...)
			require.Error(t, err)
			for _, want := range tc.wantErr {
				assert.Contains(t, err.Error(), want)
			}
		})
	}

	t.Run("none of the failed attempts revoked the grant", func(t *testing.T) {
		fresh, err := guard.NewCapabilityGrantStore(f.projectRoot, nil)
		require.NoError(t, err)
		assert.False(t, fresh.IsRevoked(g.ID))
	})
}

func TestBrokerGrantsRevoke_AlreadyRevokedPreservesOriginalRecord(t *testing.T) {
	f := newGrantFixture(t)
	g := f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: "ACC-DEV", Lifetime: guard.LifetimeStanding})

	_, err := runBrokerCmd(t, f.projectRoot, "grants", "revoke", g.ID, "--reason", "first")
	require.NoError(t, err)

	_, err = runBrokerCmd(t, f.projectRoot, "grants", "revoke", g.ID, "--reason", "second")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already revoked")
	assert.Contains(t, err.Error(), "broker grants list --status revoked")

	raw, err := fileutil.ReadFile(filepath.Join(guard.CapabilityGrantsDir(f.projectRoot), "revocations.json"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "first")
	assert.False(t, strings.Contains(string(raw), "second"))
}

func TestBrokerGrantsRevoke_ConcurrentRevokeIsRaceClean(t *testing.T) {
	f := newGrantFixture(t)
	ids := make([]string, 0, 4)
	for _, p := range []string{"ACC-1", "ACC-2", "ACC-3", "ACC-4"} {
		ids = append(ids, f.issue(t, guard.IssueCapabilityGrantRequest{Capability: "docker.build", Principal: p, Lifetime: guard.LifetimeStanding}).ID)
	}

	// A shared store serializes ledger writes; the CLI reads the final ledger afterwards.
	var wg sync.WaitGroup
	errs := make(chan error, len(ids))
	for _, id := range ids {
		wg.Add(1)
		goroutinelabels.NewGoroutine("broker_grants_test_revoke", "concurrent_revoke").StartSimple(func() {
			defer wg.Done()
			_, err := f.store.RevokeCapabilityGrant(id, "ops", "bulk")
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	r := runGrantsListJSON(t, f.projectRoot, "--status", "revoked")
	assert.Equal(t, len(ids), r.Count)
}

func TestNormalizeGrantStatusFilter(t *testing.T) {
	for in, want := range map[string]guard.CapabilityGrantStatus{
		"":         "",
		" Active ": guard.CapabilityStatusActive,
		"spent":    guard.CapabilityStatusConsumed,
		"expired":  guard.CapabilityStatusExpired,
		"revoked":  guard.CapabilityStatusRevoked,
	} {
		got, err := normalizeGrantStatusFilter(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := normalizeGrantStatusFilter("pending")
	require.Error(t, err)
}
