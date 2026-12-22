package guard

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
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

func TestCapabilityGrantErrorTypesAndSignatureBoundaries(t *testing.T) {
	var nilDenied *CapabilityDeniedError
	if nilDenied.Error() != "capability denied" {
		t.Fatalf("nil denied = %q", nilDenied.Error())
	}
	emptyDenied := &CapabilityDeniedError{}
	if !strings.Contains(emptyDenied.Error(), "<unknown-capability>") || !strings.Contains(emptyDenied.Error(), "<unknown-principal>") {
		t.Fatalf("empty denied = %q", emptyDenied.Error())
	}
	var nilConstraint *CapabilityConstraintError
	if nilConstraint.Error() != "capability constraint violated" || nilConstraint.Unwrap() != nil {
		t.Fatalf("nil constraint error = %q, unwrap=%v", nilConstraint.Error(), nilConstraint.Unwrap())
	}
	cause := errors.New("limit exceeded")
	ce := &CapabilityConstraintError{GrantID: "CGR-1", Capability: "cap.x", Principal: "agent-1", Cause: cause}
	if !strings.Contains(ce.Error(), "limit exceeded") || !errors.Is(ce, cause) {
		t.Fatalf("constraint error = %q, unwrap=%v", ce.Error(), ce.Unwrap())
	}
	if Ed25519KeyID(nil) != "" {
		t.Fatal("nil key id should be empty")
	}
	var nilGrant *CapabilityGrant
	if _, err := nilGrant.signableBytes(); err == nil {
		t.Fatal("nil grant signableBytes must fail")
	}
	if cloneCapabilityGrant(nil) != nil {
		t.Fatal("cloneCapabilityGrant(nil) must return nil")
	}

	pub, priv, err := GenerateEd25519KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewCapabilityGrantSigner("k1", "op", priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := SignCapabilityGrant(nil, signer); err == nil {
		t.Fatal("SignCapabilityGrant(nil) must fail")
	}
	g := &CapabilityGrant{ID: "CGR-1", Capability: "cap.a", Principal: "agent", Lifetime: LifetimeStanding, IssuedAt: time.Now().UTC()}
	if err := SignCapabilityGrant(g, nil); err == nil {
		t.Fatal("SignCapabilityGrant with nil signer must fail")
	}
	if err := SignCapabilityGrant(g, &CapabilityGrantSigner{KeyID: "k1", PrivateKey: ed25519.PrivateKey("bad")}); err == nil {
		t.Fatal("SignCapabilityGrant with short key must fail")
	}
	if err := SignCapabilityGrant(g, &CapabilityGrantSigner{KeyID: " ", PrivateKey: priv}); err == nil {
		t.Fatal("SignCapabilityGrant with blank key id must fail")
	}
	trusted := map[string]ed25519.PublicKey{"k1": pub}
	if err := VerifyCapabilityGrantSignature(g, trusted); err == nil {
		t.Fatal("unsigned grant must fail verification")
	}
	g.Signature = "deadbeef"
	if err := VerifyCapabilityGrantSignature(g, trusted); err == nil {
		t.Fatal("grant without key_id must fail verification")
	}
	g.KeyID = "k1"
	if err := VerifyCapabilityGrantSignature(g, trusted); err == nil {
		t.Fatal("wrong length signature must fail verification")
	}
	g.Signature = "not-hex!!"
	if err := VerifyCapabilityGrantSignature(g, trusted); err == nil {
		t.Fatal("non-hex signature must fail verification")
	}
}

func TestCapabilityGrantStoreFailClosedAndTieBreakers(t *testing.T) {
	root := t.TempDir()
	pub, priv, err := GenerateEd25519KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewCapabilityGrantSigner("k1", "op", priv)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{"k1": pub})
	if err != nil {
		t.Fatal(err)
	}
	// Invalid signer checks on IssueCapabilityGrant.
	validReq := IssueCapabilityGrantRequest{Capability: "cap.run", Principal: "agent-1", Lifetime: LifetimeStanding}
	if _, err := store.IssueCapabilityGrant(validReq, &CapabilityGrantSigner{KeyID: "k1", IssuedBy: "op", PrivateKey: ed25519.PrivateKey("short")}); err == nil {
		t.Fatal("short signer key must fail")
	}
	if _, err := store.IssueCapabilityGrant(validReq, &CapabilityGrantSigner{KeyID: " ", IssuedBy: "op", PrivateKey: priv}); err == nil {
		t.Fatal("blank signer key_id must fail")
	}
	if _, err := store.IssueCapabilityGrant(validReq, &CapabilityGrantSigner{KeyID: "k1", IssuedBy: " ", PrivateKey: priv}); err == nil {
		t.Fatal("blank signer issued_by must fail")
	}

	// Empty grant store denies with journal entry.
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.run", Principal: "agent-1"}); err == nil {
		t.Fatal("empty store must deny")
	}

	// Write two grants with same IssuedAt plus invalid-lifetime and missing-expires_at signed grants.
	now := time.Now().UTC().Truncate(time.Second)
	for _, g := range []*CapabilityGrant{
		{ID: "CGR-A", Version: 1, Capability: "cap.badlife", Principal: "agent-1", Lifetime: "bogus", IssuedBy: "op", IssuedAt: now},
		{ID: "CGR-B", Version: 1, Capability: "cap.noexp", Principal: "agent-1", Lifetime: LifetimeUntil, IssuedBy: "op", IssuedAt: now},
		{ID: "CGR-C1", Version: 1, Capability: "cap.tie", Principal: "agent-1", Lifetime: LifetimeStanding, IssuedBy: "op", IssuedAt: now},
		{ID: "CGR-C2", Version: 1, Capability: "cap.tie", Principal: "agent-1", Lifetime: LifetimeStanding, IssuedBy: "op", IssuedAt: now},
	} {
		if err := SignCapabilityGrant(g, signer); err != nil {
			t.Fatal(err)
		}
		if err := saveCapabilityGrant(root, g); err != nil {
			t.Fatal(err)
		}
	}
	if err := fileutil.MkdirAll(filepath.Join(CapabilityGrantsDir(root), "ignored-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(CapabilityGrantsDir(root), "readme.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.badlife", Principal: "agent-1", Now: now}); err == nil || !strings.Contains(err.Error(), "invalid lifetime") {
		t.Fatalf("bad lifetime error = %v", err)
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.noexp", Principal: "agent-1", Now: now}); err == nil || !strings.Contains(err.Error(), "missing required expires_at") {
		t.Fatalf("missing expires_at error = %v", err)
	}
	dec, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.tie", Principal: "agent-1", Roles: []string{" ", "dev"}, Now: now})
	if err != nil || dec.Grant.ID != "CGR-C1" {
		t.Fatalf("tie-breaker decision = %+v, err=%v", dec, err)
	}
	listed, err := store.ListCapabilityGrants(CapabilityGrantFilter{Capability: "cap.tie", Now: now})
	if err != nil || len(listed) != 2 || listed[0].ID != "CGR-C1" {
		t.Fatalf("tie-breaker list = %+v, err=%v", listed, err)
	}
}

func TestCapabilityGrantStoreCorruptLedgers(t *testing.T) {
	root := t.TempDir()
	pub, _, err := GenerateEd25519KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{"k1": pub})
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(CapabilityGrantsDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	// Null and corrupt revocation/consumption ledgers.
	if err := fileutil.WriteFile(capabilityRevocationsPath(root), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(capabilityConsumptionsPath(root), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{"k1": pub}); err != nil {
		t.Fatalf("null ledgers should initialize empty maps: %v", err)
	}
	if err := fileutil.WriteFile(capabilityConsumptionsPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCapabilityGrantStore(root, nil); err == nil {
		t.Fatal("corrupt consumptions ledger must fail NewCapabilityGrantStore")
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.tie", Principal: "agent-1", Now: now}); err == nil {
		t.Fatal("corrupt consumptions ledger must fail VerifyAndAuthorize")
	}
	if err := fileutil.WriteFile(capabilityRevocationsPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyAndAuthorize(context.Background(), CapabilityAuthRequest{Capability: "cap.tie", Principal: "agent-1", Now: now}); err == nil {
		t.Fatal("corrupt revocations ledger must fail VerifyAndAuthorize")
	}
	fileDirRoot := t.TempDir()
	cDir := CapabilityGrantsDir(fileDirRoot)
	if err := fileutil.MkdirAll(filepath.Dir(cDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAllCapabilityGrants(fileDirRoot); err == nil {
		t.Fatal("file at capability grants dir must fail loadAll")
	}
}

func TestWriteGrantsFailClosedAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	if err := VerifyGrantSignature(nil, nil); err == nil {
		t.Fatal("nil grant must fail VerifyGrantSignature")
	}
	if err := VerifyGrantSignature(&WriteGrant{ID: "GRT-1"}, nil); err == nil {
		t.Fatal("unsigned grant must fail VerifyGrantSignature")
	}
	if err := VerifyGrantSignature(&WriteGrant{ID: "GRT-1", Signature: "deadbeef"}, []string{strings.Repeat("ab", 64)}); err == nil {
		t.Fatal("bad signature must fail VerifyGrantSignature")
	}
	if grantCoversPath(nil, "AGENTS.md") {
		t.Fatal("nil grant must not cover path")
	}
	if msg := FormatProtectedWriteDenial("AGENTS.md", " ", " ", "denied"); !strings.Contains(msg, "<unknown-account>") || !strings.Contains(msg, "<unknown-session>") {
		t.Fatalf("unexpected denial msg: %s", msg)
	}

	root := t.TempDir()
	approverKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	invalidReqs := []IssueGrantRequest{
		{Paths: nil, AccountID: "ACC-1", SessionID: "S1", OneTime: true, Reason: "r", KeyPath: approverKey},
		{Paths: []string{"AGENTS.md"}, AccountID: " ", SessionID: "S1", OneTime: true, Reason: "r", KeyPath: approverKey},
		{Paths: []string{"AGENTS.md"}, AccountID: "ACC-1", SessionID: " ", OneTime: true, Reason: "r", KeyPath: approverKey},
		{Paths: []string{"AGENTS.md"}, AccountID: "ACC-1", SessionID: "S1", OneTime: true, Reason: " ", KeyPath: approverKey},
		{Paths: []string{"AGENTS.md"}, AccountID: "ACC-1", SessionID: "S1", OneTime: false, ExpiresIn: 0, Reason: "r", KeyPath: approverKey},
		{Paths: []string{"."}, AccountID: "ACC-1", SessionID: "S1", OneTime: true, Reason: "r", KeyPath: approverKey},
		{Paths: []string{"AGENTS.md"}, AccountID: "ACC-1", SessionID: "S1", OneTime: true, Reason: "r", KeyPath: filepath.Join(t.TempDir(), "missing.priv")},
	}
	if _, err := IssueGrant(ctx, nil, " ", invalidReqs[0]); err == nil {
		t.Fatal("empty root IssueGrant must fail")
	}
	for i, req := range invalidReqs {
		if _, err := IssueGrant(ctx, nil, root, req); err == nil {
			t.Errorf("invalid IssueGrant case %d should fail", i)
		}
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "dir-as-target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths: []string{"dir-as-target"}, AccountID: "ACC-1", SessionID: "S1", OneTime: true, Reason: "r", KeyPath: approverKey,
	}); err == nil {
		t.Fatal("directory target in IssueGrant must fail hashing")
	}

	g, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{"AGENTS.md", "./AGENTS.md"},
		AccountID: "ACC-DEV",
		SessionID: "S-1",
		OneTime:   true,
		Reason:    "edit agents",
		Requires:  []string{" ", "TC-A", "TC-A"},
		KeyPath:   approverKey,
	})
	if err != nil || len(g.Paths) != 1 || len(g.Requires) != 1 {
		t.Fatalf("deduped grant = %+v, err=%v", g, err)
	}
}

func TestWriteGrantsAuthorizeRevokeAndCorruptStore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	approverKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	g, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{"AGENTS.md"},
		AccountID: "ACC-DEV",
		SessionID: "S-1",
		OneTime:   true,
		Reason:    "edit agents",
		Requires:  []string{"TC-A"},
		KeyPath:   approverKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedWrite(root, "CLAUDE.md", "ACC-DEV", "S-1", time.Time{}); err == nil {
		t.Fatal("uncovered path must be denied")
	}
	if _, err := AuthorizeProtectedWrite(root, "AGENTS.md", "ACC-WRONG", "S-1", time.Time{}); err == nil || !strings.Contains(err.Error(), "bound to account") {
		t.Fatalf("wrong account error = %v", err)
	}
	// Unknown status grant and tampered signature grant.
	badSig := *g
	badSig.ID = "GRT-BADSIG"
	badSig.Signature = "00"
	if err := saveGrant(root, &badSig); err != nil {
		t.Fatal(err)
	}
	paused := *g
	paused.ID = "GRT-PAUSED"
	paused.Status = "paused"
	if err := saveGrant(root, &paused); err != nil {
		t.Fatal(err)
	}
	if _, err := RevokeGrant("", g.ID, "ACC-APP", "r"); err == nil {
		t.Fatal("RevokeGrant empty root must fail")
	}
	if _, err := RevokeGrant(root, " ", "ACC-APP", "r"); err == nil {
		t.Fatal("RevokeGrant empty ID must fail")
	}
	if _, err := RevokeGrant(root, "GRT-MISSING", "ACC-APP", "r"); err == nil {
		t.Fatal("RevokeGrant missing grant must fail")
	}
	if _, err := RevokeGrant(root, g.ID, "ACC-APP", "done"); err != nil {
		t.Fatalf("RevokeGrant failed: %v", err)
	}
	if _, err := AuthorizeProtectedWrite(root, "AGENTS.md", "ACC-DEV", "S-1", time.Now().UTC()); err == nil {
		t.Fatal("revoked/paused/tampered grants must deny")
	}
	if tests, err := FindRequiredTestsForPaths(root, []string{"AGENTS.md", "CLAUDE.md"}, "ACC-OTHER", "S-OTHER"); err != nil || len(tests) != 0 {
		t.Fatalf("filtered FindRequiredTestsForPaths = %v, err=%v", tests, err)
	}
	if tests, err := FindRequiredTestsForPaths(root, []string{"AGENTS.md"}, "ACC-DEV", "S-OTHER"); err != nil || len(tests) != 0 {
		t.Fatalf("wrong session FindRequiredTestsForPaths = %v, err=%v", tests, err)
	}
	if err := fileutil.MkdirAll(filepath.Join(GrantsDir(root), "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(GrantsDir(root), "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(grantFilePath(root, "GRT-CORRUPT"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListGrants(" "); err == nil {
		t.Fatal("ListGrants empty root must fail")
	}
	if _, err := ListGrants(root); err == nil {
		t.Fatal("corrupt grant file must fail ListGrants")
	}
	if _, err := RevokeGrant(root, "GRT-CORRUPT", "ACC-APP", "r"); err == nil {
		t.Fatal("corrupt grant file must fail RevokeGrant")
	}
	if _, err := AuthorizeProtectedWrite(root, "AGENTS.md", "ACC-DEV", "S-1", time.Now().UTC()); err == nil {
		t.Fatal("corrupt grant store must fail closed")
	}
	if _, err := FindRequiredTestsForPaths(root, []string{"AGENTS.md"}, "", ""); err == nil {
		t.Fatal("corrupt grant store must fail FindRequiredTestsForPaths")
	}
}

func TestWriteGrantsMissingKeysAndDirTargetFailClosed(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	approverKey, _ := setupExternalApprover(t, srcRoot, "ACC-APP", []string{"approver"})
	g, err := IssueGrant(ctx, nil, srcRoot, IssueGrantRequest{
		Paths: []string{"AGENTS.md"}, AccountID: "ACC-DEV", SessionID: "S-1", OneTime: true, Reason: "edit", KeyPath: approverKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Missing trusted keys and directory target hash error in AuthorizeProtectedWrite.
	noKeyRoot := t.TempDir()
	rawG, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(GrantsDir(noKeyRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(grantFilePath(noKeyRoot, g.ID), rawG, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedWrite(noKeyRoot, "AGENTS.md", "ACC-DEV", "S-1", time.Now().UTC()); err == nil || !strings.Contains(err.Error(), "trusted approver keys unavailable") {
		t.Fatalf("missing trusted keys error = %v", err)
	}
	setupExternalApprover(t, noKeyRoot, "ACC-APP", []string{"approver"})
	if err := fileutil.MkdirAll(filepath.Join(noKeyRoot, "AGENTS.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedWrite(noKeyRoot, "AGENTS.md", "ACC-DEV", "S-1", time.Now().UTC()); err == nil || !strings.Contains(err.Error(), "unable to hash target file") {
		t.Fatalf("directory target error = %v", err)
	}
}
