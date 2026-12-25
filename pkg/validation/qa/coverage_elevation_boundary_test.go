// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type testStorageCtx = pkgctx.StorageContext

type faultyQAStorage struct {
	*mockQASuccessStore
	readErr   error
	listErr   error
	createErr error
}

func newFaultyQAStorage() *faultyQAStorage {
	return &faultyQAStorage{mockQASuccessStore: newMockQASuccessStore()}
}

func (f *faultyQAStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.mockQASuccessStore.Read(ctx, secCtx, id)
}

func (f *faultyQAStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, sc *testStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.mockQASuccessStore.List(ctx, secCtx, sc, filter)
}

func (f *faultyQAStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.mockQASuccessStore.Create(ctx, secCtx, obj)
}

func mustNewCoverageSigner(t *testing.T) *AuditorSigner {
	t.Helper()
	signer, err := NewAuditorSigner("")
	if err != nil {
		t.Fatalf("NewAuditorSigner: %v", err)
	}
	return signer
}

func putCoverageObj(store *faultyQAStorage, id, kind, status string) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   kind,
		objects.FieldKeyStatus: status,
	}
	store.objs[id] = obj
	return obj
}

type failingQASigner struct {
	pub string
	err error
}

func (s failingQASigner) Sign([]byte) (string, error) { return "", s.err }
func (s failingQASigner) PublicKey() string           { return s.pub }

func TestCoverageElevation_AuditorGateVerifyQASuccessBoundaries(t *testing.T) {
	ctx := context.Background()

	if err := NewAuditorGate(nil).VerifyQASuccess(ctx, "BLI-NIL"); err == nil {
		t.Fatal("expected error for nil storage")
	}

	store := newFaultyQAStorage()
	signer := mustNewCoverageSigner(t)
	store.objs[AuditorKeyID] = map[string]any{
		objects.FieldKeyID:          AuditorKeyID,
		objects.FieldKeyDescription: signer.PublicKey(),
	}
	store.listErr = errors.New("list backend failure")
	if err := NewAuditorGate(store).VerifyQASuccess(ctx, "BLI-LIST-ERR"); err == nil || !strings.Contains(err.Error(), "failed to query QA success") {
		t.Fatalf("expected query error, got %v", err)
	}

	store.listErr = nil
	qaObj, err := buildQASuccessObject("BLI-UNTRUSTED", "deadbeef", strings.Repeat("a", 128))
	if err != nil {
		t.Fatalf("buildQASuccessObject: %v", err)
	}
	store.objs[objects.GetString(qaObj, objects.FieldKeyID)] = qaObj
	if err := NewAuditorGate(store).VerifyQASuccess(ctx, "BLI-UNTRUSTED"); err == nil || !strings.Contains(err.Error(), "UNTRUSTED key") {
		t.Fatalf("expected untrusted key error, got %v", err)
	}
}

func TestCoverageElevation_TrustedPubHexFallbackPaths(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	store := newFaultyQAStorage()
	store.objs[AuditorKeyID] = map[string]any{
		objects.FieldKeyID:          AuditorKeyID,
		objects.FieldKeyDescription: "Master public key for the QA Auditor",
	}

	strictGate := NewAuditorGateForProject(store, t.TempDir()).WithStrictFallback(true)
	if _, err := strictGate.trustedPubHex(ctx, secCtx); err == nil || !strings.Contains(err.Error(), ErrMsgDiskFallbackDisallowed) {
		t.Fatalf("expected strict fallback error on placeholder key, got %v", err)
	}

	if _, err := NewAuditorGate(store).trustedPubHex(ctx, secCtx); err == nil || !strings.Contains(err.Error(), "not initialized") {
		t.Fatalf("expected uninitialized key error without projectRoot, got %v", err)
	}

	store.readErr = errors.New("io error")
	if _, err := NewAuditorGate(store).WithStrictFallback(true).trustedPubHex(ctx, secCtx); err == nil || !strings.Contains(err.Error(), ErrMsgDiskFallbackDisallowed) {
		t.Fatalf("expected strict fallback read error, got %v", err)
	}
	if _, err := NewAuditorGate(store).trustedPubHex(ctx, secCtx); err == nil || !strings.Contains(err.Error(), "failed to load trusted auditor key") {
		t.Fatalf("expected read error without projectRoot, got %v", err)
	}

	projRoot := t.TempDir()
	privPath := AuditorPrivateKeyPath(projRoot)
	if err := fileutil.MkdirAll(filepath.Dir(privPath), paths.DirPerm700); err != nil {
		t.Fatalf("mkdir keystore: %v", err)
	}
	if err := fileutil.WriteFile(privPath, []byte("invalid"), paths.FilePerm600); err != nil {
		t.Fatalf("write priv key: %v", err)
	}
	if pub, err := NewAuditorGateForProject(store, projRoot).WithStrictFallback(false).trustedPubHex(ctx, secCtx); err != nil || len(pub) != p256RawPubKeyHexLen {
		t.Fatalf("expected fallback pubkey hex, got (%q, %v)", pub, err)
	}
}

func TestCoverageElevation_HITLResolveAndAckBoundaries(t *testing.T) {
	if err := ResolveDisparityInterrupt("", "BLI-1", "reason"); err != nil {
		t.Fatalf("expected nil for empty root, got %v", err)
	}
	if err := ResolveDisparityInterrupt(t.TempDir(), "", "reason"); err != nil {
		t.Fatalf("expected nil for empty id, got %v", err)
	}

	root := t.TempDir()
	if err := ResolveDisparityInterrupt(root, "BLI-NONE", ""); err != nil {
		t.Fatalf("expected nil when no pending interrupt, got %v", err)
	}

	emitter := NewInterruptEmitter(root)
	if err := emitter.EmitDisparityInterrupt(context.Background(), "BLI-ACK", "disparity"); err != nil {
		t.Fatalf("EmitDisparityInterrupt: %v", err)
	}
	if err := ResolveDisparityInterrupt(root, "BLI-ACK", ""); err != nil {
		t.Fatalf("ResolveDisparityInterrupt default reason: %v", err)
	}

	var nilEmitter *InterruptEmitter
	nilEmitter.AckDisparityOnPass("BLI-1")
	NewInterruptEmitter("").AckDisparityOnPass("BLI-1")
	emitter.AckDisparityOnPass("")

	badRootFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(badRootFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write badRootFile: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(t.TempDir(), paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	badStateRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badStateRoot, paths.ProjectDataDir), []byte("file-not-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write file at .zqk: %v", err)
	}
	if err := ResolveDisparityInterrupt(badStateRoot, "BLI-ERR", "r"); err == nil {
		t.Fatal("expected error when .zqk is a regular file")
	}
	NewInterruptEmitter(badStateRoot).AckDisparityOnPass("BLI-ERR")
}

func TestCoverageElevation_DeliverablesAndHelpersBoundaries(t *testing.T) {
	root := t.TempDir()
	if paths, err := ValidateDeliverableArtifacts(nil, root); err != nil || paths != nil {
		t.Fatalf("ValidateDeliverableArtifacts(nil) = (%v, %v), want (nil, nil)", paths, err)
	}
	noID := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}
	if _, err := ValidateDeliverableArtifacts(noID, root); !errors.Is(err, ErrMissingDeliverables) {
		t.Fatalf("expected ErrMissingDeliverables, got %v", err)
	}
	if err := ValidateArtifactFiles([]string{"../outside.go"}, root); err == nil || !strings.Contains(err.Error(), "escapes project root") {
		t.Fatalf("expected path escape error, got %v", err)
	}
	dirPath := filepath.Join(root, "subdir")
	if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := ValidateArtifactFiles([]string{dirPath}, root); err == nil || !strings.Contains(err.Error(), "does not exist or cannot be read") {
		t.Fatalf("expected dir error, got %v", err)
	}

	cases := []struct {
		v      any
		want   int
		wantOK bool
	}{
		{v: int(3), want: 3, wantOK: true},
		{v: int32(4), want: 4, wantOK: true},
		{v: int64(-1), want: -1, wantOK: false},
		{v: float64(5), want: 5, wantOK: true},
		{v: float64(5.5), want: 5, wantOK: false},
		{v: float32(2), want: 2, wantOK: true},
		{v: float32(-2), want: -2, wantOK: false},
		{v: "bad", want: 0, wantOK: false},
	}
	for _, tc := range cases {
		got, ok := coerceNonNegInt(tc.v)
		if got != tc.want || ok != tc.wantOK {
			t.Fatalf("coerceNonNegInt(%T(%v)) = (%d, %v), want (%d, %v)", tc.v, tc.v, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestCoverageElevation_GuidanceDuplicationAndFormattingHelpers(t *testing.T) {
	ge := NewGuidanceEngine()
	for _, kind := range []string{"duplication_violation", "structural_duplication"} {
		g := ge.Recommend(kind, "dup ctx")
		if g.Summary == "" || len(g.Steps) == 0 {
			t.Fatalf("empty guidance for %s", kind)
		}
	}

	if got := formatASTViolationDisparityReason("/repo", nil); got == "" {
		t.Fatal("expected non-empty summary for empty violations")
	}
	if got := formatASTViolationLocation("/repo", "", 42); got != "L42" {
		t.Fatalf("location line only = %q, want L42", got)
	}
	if got := formatASTViolationLocation("/repo", "a/b.go", 0); got != "a/b.go" {
		t.Fatalf("location path only = %q, want a/b.go", got)
	}
	if got := formatASTViolationLocation("/repo", "", 0); got != "" {
		t.Fatalf("empty location = %q, want empty", got)
	}
	if got := formatASTViolationPath("/repo", "/outside/file.go"); got != "/outside/file.go" {
		t.Fatalf("outside path = %q", got)
	}
	if got := sanitizeASTDisparityMessage("  hello   world  ", 0); got != "hello world" {
		t.Fatalf("maxRunes=0 = %q", got)
	}
	if got := sanitizeASTDisparityMessage("abcdef", 2); got != "ab" {
		t.Fatalf("short maxRunes = %q, want ab", got)
	}
	if got := sanitizeASTDisparityMessage("hello world again", 9); got != "hello..." {
		t.Fatalf("truncated = %q, want hello...", got)
	}
	detailOnlyType := formatASTViolationDetail("/repo", Violation{Type: "dry_violation"})
	if detailOnlyType != "[dry_violation]" {
		t.Fatalf("detailOnlyType = %q", detailOnlyType)
	}
	detailOnlyMsg := formatASTViolationDetail("/repo", Violation{Message: "plain message"})
	if detailOnlyMsg != "plain message" {
		t.Fatalf("detailOnlyMsg = %q", detailOnlyMsg)
	}
}

func newAuditBoundaryEnv(t *testing.T, signer Signer, emitter *InterruptEmitter) (context.Context, string, *faultyQAStorage, *AuditorService) {
	t.Helper()
	root := t.TempDir()
	store := newFaultyQAStorage()
	svc := NewAuditorService(nil, store, signer, emitter, NewGuidanceEngine(), NewAuditorGate(store))
	return context.Background(), root, store, svc
}

func putBacklogAuditObj(store *faultyQAStorage, id string, artifacts ...string) {
	obj := putCoverageObj(store, id, objects.KindBacklogItem, objects.ObjectStatusInProgress)
	arts := make([]any, len(artifacts))
	for i, a := range artifacts {
		arts[i] = a
	}
	obj[objects.FieldKeyArtifacts] = arts
	obj[objects.FieldKeyCommitHashes] = []any{"abcdef1"}
}

func TestCoverageElevation_AuditorServiceAuditBoundaries(t *testing.T) {
	signer := mustNewCoverageSigner(t)
	ctx, root, store, svc := newAuditBoundaryEnv(t, signer, nil)
	svc.emitter = NewInterruptEmitter(root)

	// Non-not-found read error path.
	store.readErr = errors.New("backend read timeout")
	svc.performAudit(ctx, "BLI-READ-ERR", objects.KindBacklogItem)
	store.readErr = nil

	// Requirement criteria branches: missing refs, missing target, incomplete target, valid complete target.
	reqID := "REQ-COV-1"
	reqObj := putCoverageObj(store, reqID, objects.KindRequirement, objects.ObjectStatusDraft)
	svc.performAudit(ctx, reqID, objects.KindRequirement)
	svc.AuditNow(ctx, reqID, objects.KindRequirement)

	reqObj[objects.FieldKeyCriteriaRefs] = []any{"CRIT-MISSING"}
	svc.AuditNow(ctx, reqID, objects.KindRequirement)

	critInc := putCoverageObj(store, "CRIT-INC", objects.KindCriteria, objects.ObjectStatusDraft)
	reqObj[objects.FieldKeyCriteriaRefs] = []any{"CRIT-INC"}
	svc.AuditNow(ctx, reqID, objects.KindRequirement)

	critInc[objects.FieldKeyStatus] = objects.ObjectStatusComplete
	reqObj[objects.FieldKeyStatus] = objects.ObjectStatusComplete
	svc.AuditNow(ctx, reqID, objects.KindRequirement)

	// Criteria test proof via List fallback and test_case_refs.
	critID := "CRIT-PROOF-1"
	putCoverageObj(store, critID, objects.KindCriteria, objects.ObjectStatusComplete)
	tstUnproven := putCoverageObj(store, "TST-UNPROVEN", objects.KindTestCase, objects.ObjectStatusDraft)
	tstUnproven[objects.FieldKeyCriteriaRefs] = []any{critID}
	svc.AuditNow(ctx, critID, objects.KindCriteria)

	tstProven := putCoverageObj(store, "TST-PROVEN", objects.KindTestCase, objects.ObjectStatusComplete)
	tstProven[objects.FieldKeyCriteriaRefs] = []any{critID}
	svc.AuditNow(ctx, critID, objects.KindCriteria)
}

func TestCoverageElevation_AuditorServiceASTAndSignErrorPaths(t *testing.T) {
	ctx, root, store, svc := newAuditBoundaryEnv(t, failingQASigner{pub: "abc", err: errors.New("sign boom")}, nil)

	// Nil emitter disparity path + non-go skipped + missing .go AuditFile error.
	badGo := filepath.Join(root, "missing.go")
	docFile := filepath.Join(root, "notes.md")
	if err := fileutil.WriteFile(docFile, []byte("# ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write md: %v", err)
	}
	putBacklogAuditObj(store, "BLI-MISS-GO", docFile, badGo)
	svc.performAudit(ctx, "BLI-MISS-GO", objects.KindBacklogItem)

	// Blocking AST violation with GuidanceEngine + nil emitter.
	violatingGo := filepath.Join(root, "bad_ast.go")
	code := "package bad\n\nconst ConstMagicValue = 1\n"
	if err := fileutil.WriteFile(violatingGo, []byte(code), paths.FilePerm644); err != nil {
		t.Fatalf("write bad_ast.go: %v", err)
	}
	putBacklogAuditObj(store, "BLI-AST-FAIL", violatingGo)
	svc.performAudit(ctx, "BLI-AST-FAIL", objects.KindBacklogItem)

	// Clean go file + in_progress non-terminal skip + Sign failure + Create failure.
	cleanGo := filepath.Join(root, "clean.go")
	if err := fileutil.WriteFile(cleanGo, []byte("package clean\n\nfunc Ok() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write clean.go: %v", err)
	}
	putBacklogAuditObj(store, "BLI-CLEAN", cleanGo)
	svc.performAudit(ctx, "BLI-CLEAN", objects.KindBacklogItem)
	svc.AuditNow(ctx, "BLI-CLEAN", objects.KindBacklogItem)

	signer := mustNewCoverageSigner(t)
	svc.signer = signer
	store.createErr = errors.New("create failed")
	svc.AuditNow(ctx, "BLI-CLEAN", objects.KindBacklogItem)

	// Emitter error logging when projectRoot has a file at .zqk.
	badRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write .zqk file: %v", err)
	}
	svcFailEmit := NewAuditorService(nil, store, signer, NewInterruptEmitter(badRoot), NewGuidanceEngine(), NewAuditorGate(store))
	svcFailEmit.emitDisparity(ctx, nil, LogFmtAuditorContentDisparity, "BLI-EMIT", "bad")
	if err := svcFailEmit.saveIDE(walutil.ReplayCursor{Offset: 1}); err == nil {
		t.Fatal("expected saveIDE error when .zqk is a file")
	}
}

func TestCoverageElevation_AuditorServiceRunWALEvent(t *testing.T) {
	dir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(filepath.Join(dir, "wal"))
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType: lifecycle.EventTypeStatusTransition,
		ID:        "BLI-WAL-1",
		Kind:      objects.KindBacklogItem,
		ToStatus:  objects.ObjectStatusInProgress,
	}); err != nil {
		t.Fatalf("wal.Append: %v", err)
	}
	store := newMockQASuccessStore()
	signer := mustNewCoverageSigner(t)
	svc := NewAuditorService(wal, store, signer, NewInterruptEmitter(dir), NewGuidanceEngine(), NewAuditorGate(store))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestCoverageElevation_SigningAndPathResolutionBoundaries(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", "")
	if _, err := DefaultExternalAuditorPrivKeyPath(); err == nil {
		t.Fatal("expected error when HOME is empty")
	}

	t.Setenv("HOME", tmpHome)
	extPath, err := DefaultExternalAuditorPrivKeyPath()
	if err != nil {
		t.Fatalf("DefaultExternalAuditorPrivKeyPath: %v", err)
	}
	projRoot := t.TempDir()

	t.Setenv(zqkenv.TraySigningKey().Name(), "~/custom/auditor.priv")
	if got := ResolveAuditorPrivKeyPath(projRoot); got != filepath.Join(tmpHome, "custom", "auditor.priv") {
		t.Fatalf("env ~/ expansion = %q", got)
	}
	t.Setenv(zqkenv.TraySigningKey().Name(), "rel/auditor.priv")
	if got := ResolveAuditorPrivKeyPath(projRoot); got != filepath.Join(projRoot, "rel", "auditor.priv") {
		t.Fatalf("env relative path = %q", got)
	}
	t.Setenv(zqkenv.TraySigningKey().Name(), "")

	if err := fileutil.MkdirAll(filepath.Dir(extPath), paths.DirPerm700); err != nil {
		t.Fatalf("mkdir ext: %v", err)
	}
	if err := fileutil.WriteFile(extPath, []byte("ext-key"), paths.FilePerm600); err != nil {
		t.Fatalf("write ext: %v", err)
	}
	if got := ResolveAuditorPrivKeyPath(projRoot); got != extPath {
		t.Fatalf("ResolveAuditorPrivKeyPath external = %q, want %q", got, extPath)
	}

	// Nil and uninitialized signer methods.
	var nilSigner *AuditorSigner
	if _, err := nilSigner.Sign([]byte("x")); err == nil {
		t.Fatal("expected error from nil Sign")
	}
	if got := nilSigner.PublicKey(); got != "" {
		t.Fatalf("expected empty PublicKey from nil signer, got %q", got)
	}
	if got := nilSigner.PrivateKey(); got != nil {
		t.Fatal("expected nil PrivateKey from nil signer")
	}
	if got, ok := ecdsaPublicKeyCoordinatesHex(nil); ok || got != "" {
		t.Fatalf("expected false for nil pubkey, got (%q, %v)", got, ok)
	}
}

func TestCoverageElevation_SigningNonP256AndTrailingPEM(t *testing.T) {
	dir := t.TempDir()
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P384: %v", err)
	}
	privDER, err := x509.MarshalECPrivateKey(p384Key)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	p384PrivPath := filepath.Join(dir, "p384_priv.pem")
	pemBytes := append(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privDER}), []byte("trailing\n")...)
	if err := fileutil.WriteFile(p384PrivPath, pemBytes, paths.FilePerm600); err != nil {
		t.Fatalf("write p384 priv: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(p384PrivPath); err == nil || !strings.Contains(err.Error(), "P-256") {
		t.Fatalf("expected P-256 curve error for priv, got %v", err)
	}
	// NewAuditorSigner falls back to generating a fresh P-256 key and logs trailing data.
	signer, err := NewAuditorSigner(p384PrivPath)
	if err != nil || len(signer.PublicKey()) != p256RawPubKeyHexLen {
		t.Fatalf("NewAuditorSigner fallback = (%v, %v)", signer, err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&p384Key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	p384PubPath := filepath.Join(dir, "p384_pub.pem")
	if err := fileutil.WriteFile(p384PubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), paths.FilePerm600); err != nil {
		t.Fatalf("write p384 pub: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(p384PubPath); err == nil || !strings.Contains(err.Error(), "P-256") {
		t.Fatalf("expected P-256 curve error for pub, got %v", err)
	}

	blockingFile := filepath.Join(dir, "blocking-file")
	if err := fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if s2, err := NewAuditorSigner(filepath.Join(blockingFile, "nested.priv")); err != nil || s2 == nil {
		t.Fatalf("expected in-memory signer when save dir fails, got (%v, %v)", s2, err)
	}
}

func TestCoverageElevation_MigrateAuditorKeyBoundaries(t *testing.T) {
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{}); err == nil {
		t.Fatal("expected error for empty ProjectRoot")
	}

	projRoot := t.TempDir()
	extDir := t.TempDir()
	destPath := filepath.Join(extDir, "auditor.priv")

	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projRoot,
		DestPath:    filepath.Join(projRoot, ".zqk", "ext.priv"),
	}); err == nil || !strings.Contains(err.Error(), "outside project root") {
		t.Fatalf("expected outside project root error, got %v", err)
	}

	notFoundRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath})
	if err != nil || notFoundRes.Status != AuditorMigrateStatusNotFound {
		t.Fatalf("expected not_found, got (%+v, %v)", notFoundRes, err)
	}

	// Empty source key rejected.
	srcPath := DefaultAuditorPrivKeyPath(projRoot)
	if err := fileutil.MkdirAll(filepath.Dir(srcPath), paths.DirPerm700); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := fileutil.WriteFile(srcPath, nil, paths.FilePerm600); err != nil {
		t.Fatalf("write empty src: %v", err)
	}
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath}); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("expected empty source error, got %v", err)
	}

	// Populate valid source key, test dry-run, overwrite refusal, and already_migrated.
	if err := fileutil.Remove(srcPath); err != nil {
		t.Fatalf("remove empty src: %v", err)
	}
	if _, err := NewAuditorSigner(srcPath); err != nil {
		t.Fatalf("NewAuditorSigner: %v", err)
	}
	dryRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath, DryRun: true})
	if err != nil || dryRes.Status != AuditorMigrateStatusDryRun {
		t.Fatalf("expected dry_run, got (%+v, %v)", dryRes, err)
	}

	if err := fileutil.WriteFile(destPath, []byte("different-key"), paths.FilePerm600); err != nil {
		t.Fatalf("write different dest: %v", err)
	}
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("expected overwrite refusal, got %v", err)
	}

	// Matching dest in dry-run, then remove src and verify already_migrated ensures 0600 & pub key.
	srcBytes, err := fileutil.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read src: %v", err)
	}
	if err := fileutil.WriteFile(destPath, srcBytes, paths.FilePerm644); err != nil {
		t.Fatalf("write matching dest: %v", err)
	}
	dryMatch, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath, DryRun: true})
	if err != nil || !dryMatch.Verified || dryMatch.Status != AuditorMigrateStatusDryRun {
		t.Fatalf("expected verified dry_run, got (%+v, %v)", dryMatch, err)
	}
	if err := fileutil.Remove(srcPath); err != nil {
		t.Fatalf("remove src: %v", err)
	}
	alreadyRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projRoot, DestPath: destPath})
	if err != nil || alreadyRes.Status != AuditorMigrateStatusAlreadyMigrated || !alreadyRes.PublicKeyEnsured {
		t.Fatalf("expected already_migrated with pubkey ensured, got (%+v, %v)", alreadyRes, err)
	}
	if err := verifySecureKeyPerm(destPath); err != nil {
		t.Fatalf("verifySecureKeyPerm after migration: %v", err)
	}
}

func TestCoverageElevation_ASTAuditAndChangeScopeBoundaries(t *testing.T) {
	auditor := NewASTAuditor()
	src := `package sample

type customCfg struct{ n int }
var dupMap = map[string]int{"alpha": 1, "beta": 2, "gamma": 3}

func nonErrSlice() []string { return nil }
func errReturn() (int, error) { return 0, nil }

func exercise(s *sampleStorage) string {
	_ = nonErrSlice()
	_, _ = errReturn()
	switch s == nil {
	case true:
		return "alpha"
	default:
		if len("x") > 0 {
			return "beta"
		}
		return "gamma"
	}
}
`
	violations, err := auditor.AuditSource("sample.go", []byte(src))
	if err != nil {
		t.Fatalf("AuditSource: %v", err)
	}
	if len(violations) == 0 {
		t.Fatal("expected violations from sample AST audit")
	}

	if rel, ok := relativeToRoot("", "/abs/path.go"); ok || rel != "" {
		t.Fatalf("relativeToRoot empty root = (%q, %v), want (\"\", false)", rel, ok)
	}
	if rel, ok := relativeToRoot("/repo", "/other/path.go"); ok || rel != "" {
		t.Fatalf("relativeToRoot outside root = (%q, %v), want (\"\", false)", rel, ok)
	}
	reader := gitChangeBaselineReader{root: t.TempDir()}
	if _, ok := reader.OldestCommit(context.Background(), []string{"deadbeef"}); ok {
		t.Fatal("expected OldestCommit false for non-git dir")
	}
}
