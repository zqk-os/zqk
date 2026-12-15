package guard

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestCapabilityStore(t *testing.T) (string, *CapabilityGrantStore, *CapabilityGrantSigner, ed25519.PublicKey) {
	t.Helper()
	root := t.TempDir()
	pub, priv, err := GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := Ed25519KeyID(pub)
	require.NotEmpty(t, keyID)

	signer, err := NewCapabilityGrantSigner(keyID, "ACC-APPROVER-01", priv)
	require.NoError(t, err)

	store, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		keyID: pub,
	})
	require.NoError(t, err)
	return root, store, signer, pub
}

func TestCapabilityGrant_IssueValidation(t *testing.T) {
	t.Parallel()
	_, store, signer, _ := newTestCapabilityStore(t)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	past := now.Add(-5 * time.Minute)
	future := now.Add(30 * time.Minute)

	cases := []struct {
		name    string
		req     IssueCapabilityGrantRequest
		signer  *CapabilityGrantSigner
		wantErr string
	}{
		{
			name: "blank capability rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "   ",
				Principal:  "SEAT-01",
				Lifetime:   LifetimeOnce,
				Now:        now,
			},
			signer:  signer,
			wantErr: "capability name",
		},
		{
			name: "whitespace in capability rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container build",
				Principal:  "SEAT-01",
				Lifetime:   LifetimeOnce,
				Now:        now,
			},
			signer:  signer,
			wantErr: "capability name",
		},
		{
			name: "missing principal persona and role rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container.build",
				Lifetime:   LifetimeOnce,
				Now:        now,
			},
			signer:  signer,
			wantErr: "at least one of principal, persona_ref, or role",
		},
		{
			name: "invalid lifetime rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container.build",
				Principal:  "SEAT-01",
				Lifetime:   CapabilityGrantLifetime("forever"),
				Now:        now,
			},
			signer:  signer,
			wantErr: "invalid capability grant lifetime",
		},
		{
			name: "until without expires_at rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container.run",
				Principal:  "SEAT-01",
				Lifetime:   LifetimeUntil,
				Now:        now,
			},
			signer:  signer,
			wantErr: "requires a future expires_at",
		},
		{
			name: "until with past expires_at rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container.run",
				Principal:  "SEAT-01",
				Lifetime:   LifetimeUntil,
				ExpiresAt:  &past,
				Now:        now,
			},
			signer:  signer,
			wantErr: "in the future",
		},
		{
			name: "nan constraint rejected",
			req: IssueCapabilityGrantRequest{
				Capability:  "container.run",
				Principal:   "SEAT-01",
				Lifetime:    LifetimeUntil,
				ExpiresAt:   &future,
				Constraints: map[string]any{"cpu_limit": math.NaN()},
				Now:         now,
			},
			signer:  signer,
			wantErr: "non-finite float",
		},
		{
			name: "empty constraint key rejected",
			req: IssueCapabilityGrantRequest{
				Capability:  "container.run",
				Principal:   "SEAT-01",
				Lifetime:    LifetimeStanding,
				Constraints: map[string]any{"   ": "bad"},
				Now:         now,
			},
			signer:  signer,
			wantErr: "must not be empty",
		},
		{
			name: "nil signer rejected",
			req: IssueCapabilityGrantRequest{
				Capability: "container.build",
				Principal:  "SEAT-01",
				Lifetime:   LifetimeOnce,
				Now:        now,
			},
			signer:  nil,
			wantErr: "signer is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := store.IssueCapabilityGrant(tc.req, tc.signer)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestCapabilityGrant_OnceLifetime_SingleUseAndPersistence(t *testing.T) {
	t.Parallel()
	root, store, signer, pub := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "SEAT-BUILDER-01",
		Lifetime:   LifetimeOnce,
		Constraints: map[string]any{
			"allowed_registries": []string{"ghcr.io/zqk-os"},
			"max_memory_mb":      2048,
		},
		Reason: "Build release image",
		Now:    now,
	}, signer)
	require.NoError(t, err)
	assert.Contains(t, grant.ID, "CGR-")
	assert.Equal(t, CapabilityGrantVersion, grant.Version)
	assert.NotEmpty(t, grant.Signature)
	assert.False(t, store.IsConsumed(grant.ID))

	// First use succeeds and consumes the grant.
	dec, err := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-BUILDER-01",
		RequestID:  "REQ-BUILD-1",
		Now:        now.Add(1 * time.Minute),
	})
	require.NoError(t, err)
	require.NotNil(t, dec)
	assert.Equal(t, grant.ID, dec.Grant.ID)
	assert.Equal(t, CapabilityMatchPrincipal, dec.MatchedBy)
	assert.True(t, dec.Consumed)
	assert.True(t, store.IsConsumed(grant.ID))

	// Second use of the same one-time grant MUST be refused.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-BUILDER-01",
		RequestID:  "REQ-BUILD-2",
		Now:        now.Add(2 * time.Minute),
	})
	require.Error(t, err)
	var denied *CapabilityDeniedError
	require.True(t, errors.As(err, &denied))
	assert.Equal(t, "container.build", denied.Capability)
	assert.Contains(t, denied.Reason, "already been consumed")
	assert.Equal(t, "zqk grant request --capability container.build", denied.RequestCommand)

	// Reloading a fresh store from disk must preserve consumption state.
	reloaded, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		signer.KeyID: pub,
	})
	require.NoError(t, err)
	assert.True(t, reloaded.IsConsumed(grant.ID))
	_, err = reloaded.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-BUILDER-01",
		RequestID:  "REQ-BUILD-3",
		Now:        now.Add(3 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already been consumed")
}

func TestCapabilityGrant_UntilLifetime_ActiveBeforeAndRefusedAfterExpiry(t *testing.T) {
	t.Parallel()
	_, store, signer, _ := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.pull",
		Principal:  "SEAT-PULL-01",
		Lifetime:   LifetimeUntil,
		ExpiresIn:  15 * time.Minute,
		Reason:     "Pull base images during sprint",
		Now:        now,
	}, signer)
	require.NoError(t, err)
	require.NotNil(t, grant.ExpiresAt)

	// Multiple uses before expiry succeed.
	for i := 1; i <= 3; i++ {
		dec, authErr := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
			Capability: "container.pull",
			Principal:  "SEAT-PULL-01",
			RequestID:  "REQ-PULL",
			Now:        now.Add(time.Duration(i) * time.Minute),
		})
		require.NoError(t, authErr)
		assert.False(t, dec.Consumed)
		assert.Equal(t, grant.ID, dec.Grant.ID)
	}

	// At exact expiry timestamp -> refused (fail-closed).
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.pull",
		Principal:  "SEAT-PULL-01",
		Now:        now.Add(15 * time.Minute),
	})
	require.Error(t, err)
	var denied *CapabilityDeniedError
	require.True(t, errors.As(err, &denied))
	assert.Contains(t, denied.Reason, "expired")

	// After expiry -> refused.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.pull",
		Principal:  "SEAT-PULL-01",
		Now:        now.Add(20 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestCapabilityGrant_StandingRoleAndPersonaInheritance(t *testing.T) {
	t.Parallel()
	_, store, signer, _ := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	roleGrant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.run",
		Role:       "container_steward",
		Lifetime:   LifetimeStanding,
		Reason:     "Standing container steward role grant",
		Now:        now,
	}, signer)
	require.NoError(t, err)

	personaGrant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		PersonaRef: "PER-INFRA-LEAD",
		Lifetime:   LifetimeStanding,
		Reason:     "Persona grant for infra lead",
		Now:        now,
	}, signer)
	require.NoError(t, err)

	// Seat inherits grant via role (case-insensitive match).
	decRole, err := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-WORKER-07",
		Roles:      []string{"developer", "CONTAINER_STEWARD"},
		Now:        now.Add(1 * time.Hour),
	})
	require.NoError(t, err)
	assert.Equal(t, roleGrant.ID, decRole.Grant.ID)
	assert.Equal(t, CapabilityMatchRole, decRole.MatchedBy)

	// Seat inherits grant via persona.
	decPersona, err := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-WORKER-08",
		PersonaRef: "PER-INFRA-LEAD",
		Now:        now.Add(1 * time.Hour),
	})
	require.NoError(t, err)
	assert.Equal(t, personaGrant.ID, decPersona.Grant.ID)
	assert.Equal(t, CapabilityMatchPersona, decPersona.MatchedBy)

	// Direct principal grant takes priority over persona/role grants.
	directGrant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.run",
		Principal:  "SEAT-WORKER-07",
		Lifetime:   LifetimeStanding,
		Reason:     "Direct seat override",
		Now:        now.Add(2 * time.Minute),
	}, signer)
	require.NoError(t, err)

	decDirect, err := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-WORKER-07",
		Roles:      []string{"container_steward"},
		Now:        now.Add(2 * time.Hour),
	})
	require.NoError(t, err)
	assert.Equal(t, directGrant.ID, decDirect.Grant.ID)
	assert.Equal(t, CapabilityMatchPrincipal, decDirect.MatchedBy)

	// Seat without matching principal, persona, or role is refused with structured error.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-UNTRUSTED",
		PersonaRef: "PER-OTHER",
		Roles:      []string{"viewer"},
		Now:        now.Add(2 * time.Hour),
	})
	require.Error(t, err)
	var denied *CapabilityDeniedError
	require.True(t, errors.As(err, &denied))
	assert.Equal(t, "container.run", denied.Capability)
	assert.Equal(t, "SEAT-UNTRUSTED", denied.Principal)
	assert.Equal(t, "zqk grant request --capability container.run", denied.RequestCommand)
	assert.Contains(t, err.Error(), "zqk grant request --capability container.run")
}

func TestCapabilityGrant_ImmediateRevocationAndJournalChain(t *testing.T) {
	t.Parallel()
	root, store, signer, pub := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.run",
		Principal:  "SEAT-DEV-01",
		Lifetime:   LifetimeStanding,
		Reason:     "Standing run grant",
		Now:        now,
	}, signer)
	require.NoError(t, err)

	// Authorized prior to revocation.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-DEV-01",
		Now:        now.Add(1 * time.Minute),
	})
	require.NoError(t, err)

	// Revoke immediately.
	rev, err := store.RevokeCapabilityGrant(grant.ID, "ACC-SEC-01", "seat compromised")
	require.NoError(t, err)
	assert.Equal(t, grant.ID, rev.GrantID)
	assert.Equal(t, "ACC-SEC-01", rev.RevokedBy)
	assert.True(t, store.IsRevoked(grant.ID))

	// Immediately refused after revocation.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-DEV-01",
		Now:        now.Add(2 * time.Minute),
	})
	require.Error(t, err)
	var denied *CapabilityDeniedError
	require.True(t, errors.As(err, &denied))
	assert.Contains(t, denied.Reason, "revoked")

	// Reloaded store from disk still enforces revocation.
	reloaded, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		signer.KeyID: pub,
	})
	require.NoError(t, err)
	assert.True(t, reloaded.IsRevoked(grant.ID))
	_, err = reloaded.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-DEV-01",
		Now:        now.Add(3 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")

	// Verify tamper-evident guard journal chain.
	chainRes, err := storage.VerifyStreamChains(root, GuardJournalStreamKind)
	require.NoError(t, err)
	assert.True(t, chainRes.Valid, "guard journal chain must verify cleanly: %+v", chainRes.Violations)
	assert.GreaterOrEqual(t, chainRes.EntriesVerified, 4)
}

func TestCapabilityGrant_TamperedSignatureAndUntrustedKeyRejected(t *testing.T) {
	t.Parallel()
	root, store, signer, _ := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability:  "container.run",
		Principal:   "SEAT-DEV-02",
		Lifetime:    LifetimeStanding,
		Constraints: map[string]any{"read_only": true},
		Now:         now,
	}, signer)
	require.NoError(t, err)

	// Tamper with the grant on disk (escalate constraints).
	grantPath := capabilityGrantFilePath(root, grant.ID)
	raw, err := fileutil.ReadFile(grantPath)
	require.NoError(t, err)
	var tampered CapabilityGrant
	require.NoError(t, json.Unmarshal(raw, &tampered))
	tampered.Constraints["read_only"] = false
	tamperedBytes, err := json.MarshalIndent(&tampered, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(grantPath, tamperedBytes, paths.FilePerm600))

	// Verification MUST fail closed on tampered signature.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-DEV-02",
		Now:        now.Add(1 * time.Minute),
	})
	require.Error(t, err)
	var denied *CapabilityDeniedError
	require.True(t, errors.As(err, &denied))
	assert.Contains(t, denied.Reason, "failed signature verification")

	// Untrusted signer key MUST be rejected even with a valid signature from that key.
	roguePub, roguePriv, err := GenerateEd25519KeyPair()
	require.NoError(t, err)
	rogueSigner, err := NewCapabilityGrantSigner(Ed25519KeyID(roguePub), "ACC-ROGUE", roguePriv)
	require.NoError(t, err)

	_, err = store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "SEAT-DEV-02",
		Lifetime:   LifetimeStanding,
		Now:        now,
	}, rogueSigner)
	require.NoError(t, err)

	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-DEV-02",
		Now:        now.Add(1 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "untrusted key")
}

func TestCapabilityGrant_ConcurrentOnceConsumption_OnlyOneWins(t *testing.T) {
	t.Parallel()
	_, store, signer, _ := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "SEAT-RACE-01",
		Lifetime:   LifetimeOnce,
		Reason:     "Single-use build",
		Now:        now,
	}, signer)
	require.NoError(t, err)

	const workers = 20
	var successes atomic.Int32
	var denials atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		idx := i
		goroutinelabels.NewGoroutine("capability_grant_race_worker", "concurrent once-grant authorization worker").StartSimple(func() {
			defer wg.Done()
			<-start
			dec, authErr := store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
				Capability: "container.build",
				Principal:  "SEAT-RACE-01",
				Now:        now.Add(time.Duration(idx) * time.Millisecond),
			})
			if authErr == nil {
				assert.Equal(t, grant.ID, dec.Grant.ID)
				assert.True(t, dec.Consumed)
				successes.Add(1)
				return
			}
			var denied *CapabilityDeniedError
			assert.True(t, errors.As(authErr, &denied))
			denials.Add(1)
		})
	}

	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), successes.Load(), "exactly one goroutine must win a LifetimeOnce grant")
	assert.Equal(t, int32(workers-1), denials.Load(), "all remaining goroutines must be refused")
	assert.True(t, store.IsConsumed(grant.ID))
}

func TestCapabilityGrant_ListAndFilter(t *testing.T) {
	t.Parallel()
	_, store, signer, _ := newTestCapabilityStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	g1, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "SEAT-A",
		Lifetime:   LifetimeOnce,
		Now:        base,
	}, signer)
	require.NoError(t, err)

	g2, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.run",
		Role:       "container_steward",
		Lifetime:   LifetimeUntil,
		ExpiresIn:  10 * time.Minute,
		Now:        base.Add(1 * time.Minute),
	}, signer)
	require.NoError(t, err)

	g3, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.pull",
		PersonaRef: "PER-INFRA",
		Lifetime:   LifetimeStanding,
		Now:        base.Add(2 * time.Minute),
	}, signer)
	require.NoError(t, err)

	// Consume g1 and revoke g3.
	_, err = store.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "SEAT-A",
		Now:        base.Add(3 * time.Minute),
	})
	require.NoError(t, err)
	_, err = store.RevokeCapabilityGrant(g3.ID, "ACC-APPROVER-01", "done")
	require.NoError(t, err)

	// Active only at base+5m -> only g2.
	active, err := store.ListCapabilityGrants(CapabilityGrantFilter{
		Now: base.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, active, 1)
	assert.Equal(t, g2.ID, active[0].ID)

	// Active at base+20m -> g2 expired, so empty.
	activeLater, err := store.ListCapabilityGrants(CapabilityGrantFilter{
		Now: base.Add(20 * time.Minute),
	})
	require.NoError(t, err)
	assert.Empty(t, activeLater)

	// Include all -> sorted newest IssuedAt first (g3, g2, g1).
	all, err := store.ListCapabilityGrants(CapabilityGrantFilter{
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
		Now:             base.Add(20 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{g3.ID, g2.ID, g1.ID}, []string{all[0].ID, all[1].ID, all[2].ID})

	// Filter by role.
	byRole, err := store.ListCapabilityGrants(CapabilityGrantFilter{
		Role:           "container_steward",
		IncludeExpired: true,
		Now:            base.Add(20 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, byRole, 1)
	assert.Equal(t, g2.ID, byRole[0].ID)
}

func TestCapabilityGrant_FailClosedOnCorruptLedger(t *testing.T) {
	t.Parallel()
	root, store, signer, pub := newTestCapabilityStore(t)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	_, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "SEAT-A",
		Lifetime:   LifetimeStanding,
		Now:        now,
	}, signer)
	require.NoError(t, err)

	// Corrupt revocations ledger -> NewCapabilityGrantStore must fail closed.
	revPath := capabilityRevocationsPath(root)
	require.NoError(t, fileutil.WriteFileAtomic(revPath, []byte("{corrupt-json"), paths.FilePerm600))
	_, err = NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{signer.KeyID: pub})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "corrupt ledger")
}

func TestCapabilityGrant_VerifySignatureGuardsKeyLengths(t *testing.T) {
	t.Parallel()
	grant := &CapabilityGrant{
		ID:         "CGR-TEST",
		Version:    CapabilityGrantVersion,
		Capability: "container.run",
		Principal:  "SEAT-1",
		Lifetime:   LifetimeStanding,
		IssuedBy:   "ACC-1",
		IssuedAt:   time.Now().UTC(),
		KeyID:      "bad-key",
		Signature:  "deadbeef",
	}
	// Must never panic on short/malformed Ed25519 public key or signature.
	err := VerifyCapabilityGrantSignature(grant, map[string]ed25519.PublicKey{
		"bad-key": []byte("too-short"),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "untrusted key")

	_, err = NewCapabilityGrantSigner("k1", "ACC-1", []byte("short-priv"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid ed25519 private key length")

	// Unused filepath import check avoided; verify dir path helper.
	assert.Equal(t, filepath.Join("/tmp/proj", paths.ProjectDataDir, GuardDirName, capabilityGrantsDirName), CapabilityGrantsDir("/tmp/proj"))
}

func TestCapabilityGrant_RevocationVisibleAcrossStoreInstances(t *testing.T) {
	t.Parallel()
	root, store, signer, pub := newTestCapabilityStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "container.run",
		Principal:  "SEAT-RUN",
		Lifetime:   LifetimeStanding,
		Now:        now,
	}, signer)
	require.NoError(t, err)

	other, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		signer.KeyID: pub,
	})
	require.NoError(t, err)

	_, err = other.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-RUN",
		Now:        now.Add(time.Minute),
	})
	require.NoError(t, err)

	_, err = store.RevokeCapabilityGrant(grant.ID, "ACC-APPROVER-01", "rotate")
	require.NoError(t, err)

	_, err = other.VerifyAndAuthorize(ctx, CapabilityAuthRequest{
		Capability: "container.run",
		Principal:  "SEAT-RUN",
		Now:        now.Add(2 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")
}
