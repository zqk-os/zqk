// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingTempCloser struct{ err error }

func (f failingTempCloser) Close() error { return f.err }

func mustChmodWithRestore(t *testing.T, path string, mode, restore fileutil.FileMode) {
	t.Helper()
	if err := fileutil.Chmod(path, mode); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(path, restore); err != nil && !fileutil.IsNotExist(err) {
			t.Errorf("restore perm %s: %v", path, err)
		}
	})
}

func TestTier1Boundary_ASTAuditorAndChangeScopeDefensivePaths(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()

	// auditGenDecl non-ValueSpec inside CONST and non-standard token branch.
	if vs, descend := auditor.auditGenDecl(&ast.GenDecl{
		Tok:   token.CONST,
		Specs: []ast.Spec{&ast.TypeSpec{Name: ast.NewIdent("T")}},
	}); len(vs) != 0 || descend {
		t.Fatalf("expected (nil, false) for non-ValueSpec CONST, got (%v, %v)", vs, descend)
	}
	if vs, descend := auditor.auditGenDecl(&ast.GenDecl{Tok: token.ILLEGAL}); len(vs) != 0 || !descend {
		t.Fatalf("expected (nil, true) for unknown GenDecl token, got (%v, %v)", vs, descend)
	}

	// Nil Params, nil file, empty Results list, and empty AssignStmt defensive guards.
	if vs := auditor.auditInterfaceUsage(&ast.FuncDecl{Type: &ast.FuncType{}}); len(vs) != 0 {
		t.Fatalf("expected nil violations for nil Params, got %v", vs)
	}
	if m := collectNonErrorFuncs(nil); len(m) != 0 {
		t.Fatalf("expected empty map for nil file, got %v", m)
	}
	emptyResFile := &ast.File{Decls: []ast.Decl{
		&ast.FuncDecl{Name: ast.NewIdent("f"), Type: &ast.FuncType{Results: &ast.FieldList{}}},
	}}
	if m := collectNonErrorFuncs(emptyResFile); len(m) != 0 {
		t.Fatalf("expected empty map for empty Results, got %v", m)
	}
	if vs := auditor.auditSwallowedErrors(&ast.AssignStmt{}, nil); len(vs) != 0 {
		t.Fatalf("expected nil violations for empty AssignStmt, got %v", vs)
	}

	// Duplication helpers defensive branches.
	if vs := auditor.auditMapKeyReferenceDrift(nil); len(vs) != 0 {
		t.Fatalf("expected nil drift for nil file, got %v", vs)
	}
	nonValConst := &ast.File{Decls: []ast.Decl{
		&ast.GenDecl{Tok: token.CONST, Specs: []ast.Spec{&ast.TypeSpec{Name: ast.NewIdent("C")}}},
	}}
	if cs := collectFileConstStrings(nonValConst); len(cs) != 0 {
		t.Fatalf("expected empty const strings, got %v", cs)
	}
	mapFile := &ast.File{Decls: []ast.Decl{
		&ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{
			&ast.TypeSpec{Name: ast.NewIdent("V")},
			&ast.ValueSpec{
				Values: []ast.Expr{&ast.CompositeLit{Type: &ast.MapType{Key: ast.NewIdent("string")}}},
			},
		}},
	}}
	if dm := collectDeclaredStringMaps(mapFile, nil); len(dm) != 0 {
		t.Fatalf("expected no declared maps, got %v", dm)
	}
	keys := extractCompositeMapStringKeys(&ast.CompositeLit{Elts: []ast.Expr{ast.NewIdent("raw")}}, nil)
	if len(keys) != 0 {
		t.Fatalf("expected empty composite keys, got %v", keys)
	}

	// Map extraction condition without 'ok' does not trigger anti-pattern.
	noOKSrc := "package p\nfunc f(m map[string]any) {\n\tif val, ok := m[\"k\"].(string); len(val) > 0 {\n\t\t_ = ok\n\t}\n}\n"
	vs, err := auditor.AuditSource("no_ok.go", []byte(noOKSrc))
	if err != nil {
		t.Fatalf("AuditSource: %v", err)
	}
	for _, v := range vs {
		if strings.Contains(v.Message, "Verbose map extraction") {
			t.Fatalf("unexpected map extraction violation: %+v", v)
		}
	}

	// relativeToRoot succeeds for absolute path under root.
	rel, ok := relativeToRoot("/repo", "/repo/pkg/a.go")
	if !ok || filepath.ToSlash(rel) != "pkg/a.go" {
		t.Fatalf("relativeToRoot = (%q, %v), want (pkg/a.go, true)", rel, ok)
	}
}

func TestTier1Boundary_SigningDeliverablesAndGateErrorPaths(t *testing.T) {
	// Empty/whitespace HOME paths and isolated ResolveAuditorPrivKeyPath local fallback.
	t.Setenv("HOME", "   ")
	if _, err := DefaultExternalAuditorPrivKeyPath(); err == nil {
		t.Fatal("expected error for whitespace HOME")
	}

	isolatedHome := t.TempDir()
	t.Setenv("HOME", isolatedHome)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")
	projRoot := t.TempDir()
	wantLocal := DefaultAuditorPrivKeyPath(projRoot)
	if got := ResolveAuditorPrivKeyPath(projRoot); got != wantLocal {
		t.Fatalf("ResolveAuditorPrivKeyPath = %q, want %q", got, wantLocal)
	}

	// Uninitialized ECDSA key hits coordinate encoding failure in PublicKey and helper.
	badSigner := &AuditorSigner{privateKey: &ecdsa.PrivateKey{}}
	if got := badSigner.PublicKey(); got != "" {
		t.Fatalf("expected empty PublicKey for uninitialized ECDSA key, got %q", got)
	}
	if _, ok := ecdsaPublicKeyCoordinatesHex(&ecdsa.PublicKey{}); ok {
		t.Fatal("expected false from ecdsaPublicKeyCoordinatesHex on zero key")
	}

	// ValidateArtifactFiles fails on unreadable regular file (Stat ok, Open fails).
	unreadable := filepath.Join(projRoot, "unreadable.go")
	if err := fileutil.WriteFile(unreadable, []byte("package p\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write unreadable: %v", err)
	}
	mustChmodWithRestore(t, unreadable, 0o000, paths.FilePerm600)
	if err := ValidateArtifactFiles([]string{unreadable}, ""); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("expected unreadable artifact error, got %v", err)
	}

	// AuditorGate.VerifyQASuccess propagates trustedPubHex error.
	gate := NewAuditorGate(newMockQASuccessStore())
	if err := gate.VerifyQASuccess(context.Background(), "BLI-NO-KEY"); err == nil {
		t.Fatal("expected VerifyQASuccess error when trusted key missing")
	}
}

func newMigrationKeyFixture(t *testing.T) (projRoot, extDir, srcPath string) {
	t.Helper()
	projRoot = t.TempDir()
	extDir = t.TempDir()
	srcPath = DefaultAuditorPrivKeyPath(projRoot)
	if _, err := NewAuditorSigner(srcPath); err != nil {
		t.Fatalf("NewAuditorSigner(%s): %v", srcPath, err)
	}
	return projRoot, extDir, srcPath
}

func TestTier1Boundary_MigrateDestResolveAndSameBytesNonDryRun(t *testing.T) {
	// Empty HOME fails resolveMigrationDestPath for empty and ~/ paths.
	t.Setenv("HOME", "")
	if _, err := resolveMigrationDestPath("~/auditor.priv"); err == nil {
		t.Fatal("expected tilde expansion error with empty HOME")
	}
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: t.TempDir()}); err == nil {
		t.Fatal("expected MigrateAuditorPrivKey error when default dest cannot resolve HOME")
	}

	// Matching dest bytes with DryRun=false enforces 0600, verifies, and removes source.
	projRoot, extDir, srcPath := newMigrationKeyFixture(t)
	destPath := filepath.Join(extDir, "auditor.priv")
	srcBytes, err := fileutil.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read src: %v", err)
	}
	if err := fileutil.WriteFile(destPath, srcBytes, paths.FilePerm644); err != nil {
		t.Fatalf("write matching dest: %v", err)
	}
	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projRoot,
		DestPath:    destPath,
	})
	if err != nil || res.Status != AuditorMigrateStatusMigrated || !res.SourceRemoved {
		t.Fatalf("expected migrated status on matching dest, got (%+v, %v)", res, err)
	}

	// Migration fails cleanly when atomicWriteSecureKey cannot create dest parent.
	projRoot2 := t.TempDir()
	srcPath2 := DefaultAuditorPrivKeyPath(projRoot2)
	if _, err := NewAuditorSigner(srcPath2); err != nil {
		t.Fatalf("NewAuditorSigner 2: %v", err)
	}
	blocker := filepath.Join(extDir, "file-blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projRoot2,
		DestPath:    filepath.Join(blocker, "auditor.priv"),
	}); err == nil {
		t.Fatal("expected error when dest parent is regular file")
	}
}

func TestTier1Boundary_MigrateLowLevelFailureHelpers(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// readSourceAuditorKey and verifyMigratedKey error branches.
	missingPath := filepath.Join(tmp, "missing.priv")
	if _, err := readSourceAuditorKey(missingPath); err == nil {
		t.Fatal("expected readSourceAuditorKey error on missing file")
	}
	if err := verifyMigratedKey(missingPath, []byte("abc")); err == nil {
		t.Fatal("expected verifyMigratedKey error on missing file")
	}
	sampleFile := filepath.Join(tmp, "sample.priv")
	if err := fileutil.WriteFile(sampleFile, []byte("actual"), paths.FilePerm600); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	if err := verifyMigratedKey(sampleFile, []byte("different")); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected byte mismatch error, got %v", err)
	}

	// stageDestinationKey fails when existing destination cannot be read.
	unreadableDest := filepath.Join(tmp, "unreadable.priv")
	if err := fileutil.WriteFile(unreadableDest, []byte("k"), paths.FilePerm600); err != nil {
		t.Fatalf("write unreadableDest: %v", err)
	}
	mustChmodWithRestore(t, unreadableDest, 0o000, paths.FilePerm600)
	if _, _, err := stageDestinationKey(MigrateAuditorKeyOptions{}, MigrateAuditorKeyResult{DestPath: unreadableDest}, []byte("k"), true); err == nil {
		t.Fatal("expected stageDestinationKey read error on unreadable dest")
	}

	// atomicWriteSecureKey CreateTemp error in read-only dir and Rename error onto non-empty dir.
	roDir := filepath.Join(tmp, "ro-dir")
	if err := fileutil.MkdirAll(roDir, paths.DirPerm700); err != nil {
		t.Fatalf("mkdir roDir: %v", err)
	}
	mustChmodWithRestore(t, roDir, 0o500, paths.DirPerm700)
	if err := atomicWriteSecureKey(filepath.Join(roDir, "auditor.priv"), []byte("k")); err == nil {
		t.Fatal("expected CreateTemp error in read-only dir")
	}

	nonEmptyDir := filepath.Join(tmp, "non-empty-dest")
	if err := fileutil.MkdirAll(nonEmptyDir, paths.DirPerm700); err != nil {
		t.Fatalf("mkdir nonEmptyDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("c"), paths.FilePerm600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	if err := atomicWriteSecureKey(nonEmptyDir, []byte("k")); err == nil {
		t.Fatal("expected Rename error onto non-empty directory")
	}

	// Best-effort cleanup error logging helpers.
	removeTempKeyBestEffort(filepath.Join(tmp, "nonexistent-tmp"))
	closeTempKeyBestEffort(failingTempCloser{err: errors.New("close-boom")})
}

func TestTier1Boundary_MigratePubKeyAndSourceRemoveErrors(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// ensureProjectAuditorPubKey failure branches: invalid PEM, MkdirAll blocked, WriteFile read-only.
	badPriv := filepath.Join(tmp, "bad.priv")
	if err := fileutil.WriteFile(badPriv, []byte("not-a-key"), paths.FilePerm600); err != nil {
		t.Fatalf("write badPriv: %v", err)
	}
	if ensureProjectAuditorPubKey(badPriv, filepath.Join(tmp, "out.pub")) {
		t.Fatal("expected false for invalid private key PEM")
	}

	validPriv := filepath.Join(tmp, "valid.priv")
	if _, err := NewAuditorSigner(validPriv); err != nil {
		t.Fatalf("NewAuditorSigner: %v", err)
	}
	blocker := filepath.Join(tmp, "pub-blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if ensureProjectAuditorPubKey(validPriv, filepath.Join(blocker, "auditor.pub")) {
		t.Fatal("expected false when pub parent dir blocked by file")
	}

	roPubDir := filepath.Join(tmp, "ro-pub")
	if err := fileutil.MkdirAll(roPubDir, paths.DirPerm700); err != nil {
		t.Fatalf("mkdir roPubDir: %v", err)
	}
	mustChmodWithRestore(t, roPubDir, 0o500, paths.DirPerm700)
	if ensureProjectAuditorPubKey(validPriv, filepath.Join(roPubDir, "auditor.pub")) {
		t.Fatal("expected false when pub dir is read-only")
	}

	// MigrateAuditorPrivKey fails when source cannot be removed from read-only keystore dir.
	projRoot, extDir, srcPath := newMigrationKeyFixture(t)
	mustChmodWithRestore(t, filepath.Dir(srcPath), 0o500, paths.DirPerm700)
	if _, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projRoot,
		DestPath:    filepath.Join(extDir, "auditor.priv"),
	}); err == nil || !strings.Contains(err.Error(), "remove project-root source key") {
		t.Fatalf("expected source remove error, got %v", err)
	}
}

func TestTier1Boundary_AuditorServiceIncompleteSpecAndSaveIDEErrors(t *testing.T) {
	t.Parallel()

	// Non-terminal audit on active requirement with clean Go artifact skips QASuccess issuance.
	root := t.TempDir()
	cleanGo := filepath.Join(root, "spec_clean.go")
	if err := fileutil.WriteFile(cleanGo, []byte("package spec\n\nfunc Ok() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write cleanGo: %v", err)
	}
	store := newMockQASuccessStore()
	reqID := "REQ-ACTIVE-NONTERM"
	store.objs[reqID] = map[string]any{
		objects.FieldKeyID:          reqID,
		objects.FieldKeyKind:        objects.KindRequirement,
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyTitle:       "Active requirement",
		objects.FieldKeyDescription: "Verified requirement contract",
		objects.FieldKeyArtifacts:   []any{cleanGo},
	}
	signer := mustNewCoverageSigner(t)
	svc := NewAuditorService(nil, store, signer, NewInterruptEmitter(root), NewGuidanceEngine(), NewAuditorGate(store))
	svc.performAudit(context.Background(), reqID, objects.KindRequirement)
	for _, obj := range store.objs {
		if obj[objects.FieldKeyKind] == KindQASuccess && obj[objects.FieldKeyItemID] == reqID {
			t.Fatal("expected QASuccess to be skipped for non-complete requirement")
		}
	}

	// issueQASuccess and Run handle .zqk file blocker on ResolveDisparityInterrupt and saveIDE cleanly.
	badRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write .zqk blocker: %v", err)
	}
	wal, err := lifecycle.NewLifecycleEventWAL(filepath.Join(t.TempDir(), "wal"))
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	svcBad := NewAuditorService(wal, store, signer, NewInterruptEmitter(badRoot), NewGuidanceEngine(), NewAuditorGate(store))
	bliID := "BLI-ACK-ERR"
	store.objs[bliID] = map[string]any{
		objects.FieldKeyID:           bliID,
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeyTitle:        "Completed deliverable",
		objects.FieldKeyDescription:  "Clean deliverable",
		objects.FieldKeyCommitHashes: []any{"abcdef1"},
		objects.FieldKeyArtifacts:    []any{cleanGo},
	}
	svcBad.AuditNow(context.Background(), bliID, objects.KindBacklogItem)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svcBad.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Run, got %v", err)
	}
}
