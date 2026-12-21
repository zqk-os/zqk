package guard

import (
	"context"
	"crypto/ed25519"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageExtraCapabilityGrantLifecycle(t *testing.T) {
	root := t.TempDir()
	pub, priv, err := GenerateEd25519KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewCapabilityGrantSigner("", "operator", priv)
	if err != nil {
		t.Fatal(err)
	}
	if signer.KeyID != Ed25519KeyID(pub) {
		t.Fatalf("derived key id = %q", signer.KeyID)
	}
	if _, err := NewCapabilityGrantSigner("key", "", priv); err == nil {
		t.Fatal("signer without issuer succeeded")
	}
	if _, err := NewCapabilityGrantSigner("key", "operator", ed25519.PrivateKey("short")); err == nil {
		t.Fatal("signer with short private key succeeded")
	}
	if _, err := NewCapabilityGrantStore("", nil); err == nil {
		t.Fatal("store without project root succeeded")
	}
	if _, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{" ": pub}); err == nil {
		t.Fatal("store with empty key id succeeded")
	}
	if _, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{"key": ed25519.PublicKey("short")}); err == nil {
		t.Fatal("store with short public key succeeded")
	}

	store, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{signer.KeyID: pub})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterTrustedKey("", pub); err == nil {
		t.Fatal("registering empty key id succeeded")
	}
	if err := store.RegisterTrustedKey("other", ed25519.PublicKey("short")); err == nil {
		t.Fatal("registering short public key succeeded")
	}
	if err := store.RegisterTrustedKey(signer.KeyID, pub); err != nil {
		t.Fatalf("register trusted key: %v", err)
	}

	now := time.Now().UTC()
	standing, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability:  "release.publish",
		Principal:   "agent-1",
		Lifetime:    LifetimeStanding,
		Reason:      "release coverage",
		Constraints: map[string]any{"branch": "release", "limit": 2, "tags": []any{"a", "b"}, "nested": map[string]any{"ok": true}},
		Now:         now,
	}, signer)
	if err != nil {
		t.Fatalf("issue standing grant: %v", err)
	}
	once, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "release.publish",
		PersonaRef: "PER-release",
		Lifetime:   LifetimeOnce,
		Now:        now.Add(-time.Minute),
	}, signer)
	if err != nil {
		t.Fatalf("issue one-time grant: %v", err)
	}
	role, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "release.review",
		Role:       "Reviewer",
		Lifetime:   LifetimeUntil,
		ExpiresIn:  time.Hour,
		Now:        now,
	}, signer)
	if err != nil {
		t.Fatalf("issue role grant: %v", err)
	}
	expiredAt := now.Add(-time.Hour)
	if _, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "release.expired",
		Principal:  "agent-1",
		Lifetime:   LifetimeStanding,
		ExpiresAt:  &expiredAt,
		Now:        now,
	}, signer); err == nil {
		t.Fatal("grant with past expiration succeeded")
	}

	invalid := []IssueCapabilityGrantRequest{
		{Capability: "", Principal: "agent-1", Lifetime: LifetimeStanding},
		{Capability: "bad name", Principal: "agent-1", Lifetime: LifetimeStanding},
		{Capability: "release.publish", Lifetime: LifetimeStanding},
		{Capability: "release.publish", Principal: "agent-1", Lifetime: "forever"},
		{Capability: "release.publish", Principal: "agent-1", Lifetime: LifetimeUntil},
		{Capability: "release.publish", Principal: "agent-1", Lifetime: LifetimeStanding, Constraints: map[string]any{"": "x"}},
		{Capability: "release.publish", Principal: "agent-1", Lifetime: LifetimeStanding, Constraints: map[string]any{"n": math.NaN()}},
		{Capability: "release.publish", Principal: "agent-1", Lifetime: LifetimeStanding, Constraints: map[string]any{"bad": struct{}{}}},
	}
	for i, req := range invalid {
		if _, err := store.IssueCapabilityGrant(req, signer); err == nil {
			t.Errorf("invalid issue request %d succeeded", i)
		}
	}
	if _, err := store.IssueCapabilityGrant(invalid[0], nil); err == nil {
		t.Fatal("issue without signer succeeded")
	}

	decision, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{
		Capability: "release.publish",
		Principal:  "agent-1",
		RequestID:  "req-1",
		Now:        now,
	})
	if err != nil || decision.Grant.ID != standing.ID || decision.MatchedBy != CapabilityMatchPrincipal || decision.Consumed {
		t.Fatalf("standing authorization = %+v, err %v", decision, err)
	}

	decision, err = store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{
		Capability: "release.publish",
		PersonaRef: "PER-release",
		Now:        now,
	})
	if err != nil || decision.Grant.ID != once.ID || decision.MatchedBy != CapabilityMatchPersona || !decision.Consumed {
		t.Fatalf("one-time authorization = %+v, err %v", decision, err)
	}
	if !store.IsConsumed(once.ID) {
		t.Fatal("one-time grant was not recorded as consumed")
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "release.publish", PersonaRef: "PER-release", Now: now}); err == nil {
		t.Fatal("consumed one-time grant authorized a second request")
	} else if !strings.Contains(err.Error(), "consumed") {
		t.Fatalf("second one-time request error = %v", err)
	}

	var nilCtx context.Context
	decision, err = store.VerifyAndAuthorize(nilCtx, CapabilityAuthRequest{
		Capability: "release.review",
		Roles:      []string{" reviewer ", "reviewer"},
		Now:        now,
	})
	if err != nil || decision.Grant.ID != role.ID || decision.MatchedBy != CapabilityMatchRole {
		t.Fatalf("role authorization = %+v, err %v", decision, err)
	}

	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "release.publish", Principal: "agent-1", ConstraintCheck: func(*CapabilityGrant) error {
		return errors.New("branch is not allowed")
	}}); err == nil {
		t.Fatal("constraint violation authorized the request")
	} else {
		var constraintErr *CapabilityConstraintError
		if !errors.As(err, &constraintErr) || constraintErr.GrantID != standing.ID {
			t.Fatalf("constraint error = %v", err)
		}
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.VerifyAndAuthorize(cancelled, CapabilityAuthRequest{Capability: "release.publish", Principal: "agent-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled authorization error = %v", err)
	}
	for _, req := range []CapabilityAuthRequest{
		{Principal: "agent-1"},
		{Capability: "release.publish"},
		{Capability: "release.unknown", Principal: "agent-1"},
	} {
		_, err := store.VerifyAndAuthorize(context.Background(), req)
		var denied *CapabilityDeniedError
		if !errors.As(err, &denied) {
			t.Fatalf("request %+v error = %v, want denial", req, err)
		}
	}

	listed, err := store.ListCapabilityGrants(CapabilityGrantFilter{Capability: "release.publish", Now: now})
	if err != nil || len(listed) != 1 || listed[0].ID != standing.ID {
		t.Fatalf("listed grants = %+v, err %v", listed, err)
	}
	listed, err = store.ListCapabilityGrants(CapabilityGrantFilter{IncludeConsumed: true, PersonaRef: "PER-release"})
	if err != nil || len(listed) != 1 || listed[0].ID != once.ID {
		t.Fatalf("consumed grants = %+v, err %v", listed, err)
	}
	listed, err = store.ListCapabilityGrants(CapabilityGrantFilter{Role: "reviewer"})
	if err != nil || len(listed) != 1 || listed[0].ID != role.ID {
		t.Fatalf("role grants = %+v, err %v", listed, err)
	}

	revocation, err := store.RevokeCapabilityGrant(standing.ID, "operator", "finished")
	if err != nil || revocation.GrantID != standing.ID || !store.IsRevoked(standing.ID) {
		t.Fatalf("revocation = %+v, err %v", revocation, err)
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "release.publish", Principal: "agent-1", Now: now}); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked grant authorization error = %v", err)
	}
	listed, err = store.ListCapabilityGrants(CapabilityGrantFilter{Principal: "agent-1", IncludeRevoked: true})
	if err != nil || len(listed) != 1 {
		t.Fatalf("revoked grants included = %+v, err %v", listed, err)
	}
	if _, err := store.RevokeCapabilityGrant("", "operator", ""); err == nil {
		t.Fatal("revocation without grant id succeeded")
	}
	if _, err := store.RevokeCapabilityGrant(standing.ID, "", ""); err == nil {
		t.Fatal("revocation without actor succeeded")
	}
	if _, err := store.RevokeCapabilityGrant("CGR-missing", "operator", ""); err == nil {
		t.Fatal("revocation of missing grant succeeded")
	}

	untrusted, err := NewCapabilityGrantStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := untrusted.IssueCapabilityGrant(IssueCapabilityGrantRequest{Capability: "release.publish", Principal: "agent-1", Lifetime: LifetimeStanding}, signer); err != nil {
		t.Fatalf("issue grant in untrusted store: %v", err)
	}
	if _, err := untrusted.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "release.publish", Principal: "agent-1"}); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("untrusted signature error = %v", err)
	}

	corruptRoot := t.TempDir()
	corruptStore, err := NewCapabilityGrantStore(corruptRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(CapabilityGrantsDir(corruptRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(capabilityGrantFilePath(corruptRoot, "CGR-corrupt"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := corruptStore.ListCapabilityGrants(CapabilityGrantFilter{}); err == nil {
		t.Fatal("corrupt grant file was listed")
	}
	if _, err := corruptStore.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "release.publish", Principal: "agent-1"}); err == nil {
		t.Fatal("corrupt grant store authorized a request")
	}
	if err := fileutil.WriteFile(capabilityRevocationsPath(corruptRoot), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCapabilityGrantStore(corruptRoot, nil); err == nil {
		t.Fatal("corrupt revocation ledger opened")
	}
	if matched, _ := matchCapabilityTarget(nil, "agent", "", nil); matched != "" {
		t.Fatalf("nil grant matched by %q", matched)
	}
	if err := VerifyCapabilityGrantSignature(nil, nil); err == nil {
		t.Fatal("nil grant signature verified")
	}
}
