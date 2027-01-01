package guard

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupDelegationTestKernel(t *testing.T) (string, *CapabilityGrantSigner, ed25519.PublicKey) {
	t.Helper()
	root := t.TempDir()
	pub, priv, err := GenerateEd25519KeyPair()
	require.NoError(t, err)

	signer, err := NewCapabilityGrantSigner("", "operator-alice", priv)
	require.NoError(t, err)

	anchor, err := RegisterTrustAnchor(root, "", hex.EncodeToString(pub), "primary-operator", "operator-alice")
	require.NoError(t, err)
	assert.Equal(t, signer.KeyID, anchor.KeyID)
	return root, signer, pub
}

func TestTrustAnchor_RegisterListRemove_PEMAndHex(t *testing.T) {
	root := t.TempDir()
	pub, _, err := GenerateEd25519KeyPair()
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	anchor, err := RegisterTrustAnchor(root, "", pemStr, "pem-anchor", "operator")
	require.NoError(t, err)
	assert.Equal(t, Ed25519KeyID(pub), anchor.KeyID)
	assert.Equal(t, "pem-anchor", anchor.Label)

	list, err := ListTrustAnchors(root)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, anchor.KeyID, list[0].KeyID)

	require.NoError(t, RemoveTrustAnchor(root, anchor.KeyID, "operator"))
	list, err = ListTrustAnchors(root)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestDelegationGrant_IssueVerifyRevokeExpiryAndExclusions(t *testing.T) {
	root, signer, _ := setupDelegationTestKernel(t)
	store, err := NewDelegationGrantStore(root)
	require.NoError(t, err)

	now := time.Now().UTC()
	grant, err := store.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-coord-1",
		DelegatePersona:           "PER-TPM",
		AllowedInstructionClasses: []string{"steer", "handoff", "task_claim"},
		Exclusions:                []string{"deploy", "force_push"},
		Reason:                    "Authorize coordinator for sprint execution",
		ExpiresIn:                 2 * time.Hour,
		Now:                       now,
	}, signer)
	require.NoError(t, err)
	assert.Contains(t, grant.ID, "DGR-")
	assert.Equal(t, "operator-alice", grant.Delegator)
	assert.Equal(t, "peer-coord-1", grant.DelegateSeat)
	assert.Equal(t, "PER-TPM", grant.DelegatePersona)

	// Valid verification for matching seat/persona and allowed instruction class.
	res, err := store.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID:          grant.ID,
		Seat:             "peer-coord-1",
		Persona:          "PER-TPM",
		InstructionClass: "steer",
		Now:              now.Add(10 * time.Minute),
	})
	require.NoError(t, err)
	assert.True(t, res.Valid)
	assert.Equal(t, DelegationExitValid, res.ExitCode)
	assert.Equal(t, DelegationStatusActive, res.Status)

	// Explicit exclusion fails with DelegationExitScopeMismatch.
	res, err = store.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID:          grant.ID,
		Seat:             "peer-coord-1",
		Persona:          "PER-TPM",
		InstructionClass: "deploy",
		Now:              now.Add(10 * time.Minute),
	})
	require.Error(t, err)
	assert.False(t, res.Valid)
	assert.Equal(t, DelegationExitScopeMismatch, res.ExitCode)

	// Seat mismatch fails with DelegationExitScopeMismatch.
	res, err = store.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID: grant.ID,
		Seat:    "other-seat",
		Now:     now.Add(10 * time.Minute),
	})
	require.Error(t, err)
	assert.Equal(t, DelegationExitScopeMismatch, res.ExitCode)

	// Expiry fails with DelegationExitExpired.
	res, err = store.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID: grant.ID,
		Now:     now.Add(3 * time.Hour),
	})
	require.Error(t, err)
	assert.Equal(t, DelegationExitExpired, res.ExitCode)
	assert.Equal(t, DelegationStatusExpired, res.Status)

	// Revocation fails with DelegationExitRevoked.
	_, err = store.RevokeDelegationGrant(grant.ID, "operator-alice", "mission complete")
	require.NoError(t, err)
	res, err = store.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID: grant.ID,
		Now:     now.Add(10 * time.Minute),
	})
	require.Error(t, err)
	assert.Equal(t, DelegationExitRevoked, res.ExitCode)
	assert.Equal(t, DelegationStatusRevoked, res.Status)
}

func TestDelegationGrant_WildcardAndExclusionPrecedence(t *testing.T) {
	root, signer, _ := setupDelegationTestKernel(t)
	store, err := NewDelegationGrantStore(root)
	require.NoError(t, err)

	grant, err := store.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-1",
		AllowedInstructionClasses: []string{"*"},
		Exclusions:                []string{"secret_export"},
	}, signer)
	require.NoError(t, err)

	ok, _ := grant.AllowsInstructionClass("steer")
	assert.True(t, ok)

	ok, reason := grant.AllowsInstructionClass("secret_export")
	assert.False(t, ok)
	assert.Contains(t, reason, "explicitly excluded")
}

func TestDelegationGrant_ExportImportAcrossKernels(t *testing.T) {
	sourceRoot, signer, pub := setupDelegationTestKernel(t)
	sourceStore, err := NewDelegationGrantStore(sourceRoot)
	require.NoError(t, err)

	now := time.Now().UTC()
	grant, err := sourceStore.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-worker-1",
		AllowedInstructionClasses: []string{"steer", "review"},
		Exclusions:                []string{"merge"},
		ExpiresIn:                 time.Hour,
		Now:                       now,
	}, signer)
	require.NoError(t, err)

	bundle, err := sourceStore.ExportDelegationBundle(grant.ID, "kernel-source")
	require.NoError(t, err)
	assert.Equal(t, DelegationBundleSchema, bundle.Schema)

	// Target kernel WITHOUT trust anchor must reject import fail-closed.
	targetRootNoTrust := t.TempDir()
	untrustedStore, err := NewDelegationGrantStore(targetRootNoTrust)
	require.NoError(t, err)
	_, err = untrustedStore.ImportDelegationBundle(bundle, "seat-worker", now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "untrusted key")

	// Target kernel WITH operator trust anchor accepts import and verifies.
	targetRoot := t.TempDir()
	_, err = RegisterTrustAnchor(targetRoot, "", hex.EncodeToString(pub), "shared-operator", "operator-alice")
	require.NoError(t, err)
	targetStore, err := NewDelegationGrantStore(targetRoot)
	require.NoError(t, err)

	imported, err := targetStore.ImportDelegationBundle(bundle, "seat-worker", now)
	require.NoError(t, err)
	assert.Equal(t, grant.ID, imported.ID)

	res, err := targetStore.VerifyDelegationGrant(VerifyDelegationRequest{
		GrantID:          imported.ID,
		Seat:             "peer-worker-1",
		InstructionClass: "steer",
		Now:              now.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	assert.True(t, res.Valid)

	// Tampered bundle must fail signature verification.
	tampered := *bundle
	tamperedGrant := *bundle.Grant
	tamperedGrant.AllowedInstructionClasses = []string{"*"}
	tampered.Grant = &tamperedGrant
	_, err = targetStore.ImportDelegationBundle(&tampered, "attacker", now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed ed25519 signature verification")

	// ApplicableDelegationsForSeat returns the imported active delegation.
	applicable, err := targetStore.ApplicableDelegationsForSeat("peer-worker-1", nil, now.Add(5*time.Minute))
	require.NoError(t, err)
	require.Len(t, applicable, 1)
	assert.Equal(t, grant.ID, applicable[0].Grant.ID)
	assert.True(t, applicable[0].Valid)
}

func TestAuthorizeDelegationOverride_3809(t *testing.T) {
	root, signer, _ := setupDelegationTestKernel(t)
	store, err := NewDelegationGrantStore(root)
	require.NoError(t, err)

	now := time.Now().UTC()

	// Grant with object:override allows non-lifecycle override, not lifecycle-only unless override/object:override is allowed.
	// Wait: OverrideInstructionClasses(true) includes override, object:override, lifecycle:override.
	// A grant with steer only does NOT authorize override.
	_, err = store.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "seat-no-override",
		AllowedInstructionClasses: []string{"steer"},
		Reason:                    "Steer only",
		ExpiresIn:                 time.Hour,
		Now:                       now,
	}, signer)
	require.NoError(t, err)

	g, err := AuthorizeDelegationOverride(root, "seat-no-override", nil, true, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, g)

	// Grant with lifecycle:override authorizes lifecycle override, not non-lifecycle object override.
	lifeGrant, err := store.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "seat-life",
		AllowedInstructionClasses: []string{"lifecycle:override"},
		Reason:                    "Lifecycle override",
		ExpiresIn:                 time.Hour,
		Now:                       now,
	}, signer)
	require.NoError(t, err)

	g, err = AuthorizeDelegationOverride(root, "seat-life", nil, true, now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.Equal(t, lifeGrant.ID, g.ID)

	g, err = AuthorizeDelegationOverride(root, "seat-life", nil, false, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, g)

	// Wildcard with explicit exclusion of "override" is rejected.
	_, err = store.IssueDelegationGrant(IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "seat-excluded",
		AllowedInstructionClasses: []string{"*"},
		Exclusions:                []string{"override"},
		Reason:                    "All except override",
		ExpiresIn:                 time.Hour,
		Now:                       now,
	}, signer)
	require.NoError(t, err)

	g, err = AuthorizeDelegationOverride(root, "seat-excluded", nil, true, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, g)
}
