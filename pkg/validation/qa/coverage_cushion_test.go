package qa

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runGitForQATest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, timedOut, err := execwrap.RunWithTimeout(context.Background(), 10*time.Second, "git", append([]string{"-C", dir}, args...)...)
	require.False(t, timedOut, "git %v timed out", args)
	require.NoError(t, err, "git %v failed: %s", args, stderr)
	return strings.TrimSpace(stdout)
}

func TestGitChangeBaselineReader_FileAtParentAndOldestCommit(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	runGitForQATest(t, repoDir, "init")
	runGitForQATest(t, repoDir, "config", "user.name", "ZQK Test")
	runGitForQATest(t, repoDir, "config", "user.email", "test@zqk.dev")

	existingPath := filepath.Join(repoDir, "existing.go")
	require.NoError(t, fileutil.WriteFile(existingPath, []byte("package sample\n"), paths.FilePerm644))
	runGitForQATest(t, repoDir, "add", "existing.go")
	runGitForQATest(t, repoDir, "commit", "-m", "initial commit")
	c1 := runGitForQATest(t, repoDir, "rev-parse", "HEAD")

	// Second commit modifies existing.go and adds brand_new.go.
	require.NoError(t, fileutil.WriteFile(existingPath, []byte("package sample\n// v2\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "brand_new.go"), []byte("package sample\n"), paths.FilePerm644))
	runGitForQATest(t, repoDir, "add", "existing.go", "brand_new.go")
	runGitForQATest(t, repoDir, "commit", "-m", "second commit")
	c2 := runGitForQATest(t, repoDir, "rev-parse", "HEAD")

	reader := gitChangeBaselineReader{root: repoDir}
	ctx := context.Background()

	oldest, ok := reader.OldestCommit(ctx, []string{c2, c1})
	require.True(t, ok)
	assert.Equal(t, c1, oldest)

	// Invalid hash fails closed.
	_, ok = reader.OldestCommit(ctx, []string{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"})
	assert.False(t, ok)

	// Root commit has no parent.
	_, _, parentOK := reader.FileAtParent(ctx, c1, "existing.go")
	assert.False(t, parentOK)

	// Existing file at c2^ returns v1 content.
	data, existed, parentOK := reader.FileAtParent(ctx, c2, "existing.go")
	require.True(t, parentOK)
	require.True(t, existed)
	assert.Equal(t, "package sample\n", string(data))

	// Newly added file at c2^ reports parentOK=true, existed=false.
	_, existed, parentOK = reader.FileAtParent(ctx, c2, "brand_new.go")
	require.True(t, parentOK)
	assert.False(t, existed)

	// relativeToRoot edge cases: relative path, empty root with abs path, outside root.
	rel, ok := relativeToRoot(repoDir, "pkg/foo.go")
	assert.True(t, ok)
	assert.Equal(t, filepath.Clean("pkg/foo.go"), rel)

	_, ok = relativeToRoot("", existingPath)
	assert.False(t, ok)

	outside := filepath.Join(t.TempDir(), "elsewhere.go")
	_, ok = relativeToRoot(repoDir, outside)
	assert.False(t, ok)
}

func TestQAGateAndHITL_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	// Nil storage gate fails closed.
	nilGate := &AuditorGate{}
	err := nilGate.VerifyQASuccess(context.Background(), "BLI-TEST-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage not initialized")

	// ExtractQAReport on nil map returns zero report.
	assert.Equal(t, QAReport{}, ExtractQAReport(nil))

	// InterruptEmitter nil receiver and populated ProjectRoot / LastDisparity.
	var nilEmitter *InterruptEmitter
	assert.Equal(t, "", nilEmitter.ProjectRoot())
	nilEmitter.recordDisparity("BLI-1", "reason")
	_, ok := nilEmitter.LastDisparity("BLI-1")
	assert.False(t, ok)
	nilEmitter.AckDisparityOnPass("BLI-1")

	root := t.TempDir()
	emitter := NewInterruptEmitter(root)
	assert.Equal(t, root, emitter.ProjectRoot())
	emitter.recordDisparity("BLI-1", "ast violation")
	reason, ok := emitter.LastDisparity("BLI-1")
	require.True(t, ok)
	assert.Equal(t, "ast violation", reason)

	// Helpers negative / coercion boundaries.
	assert.False(t, IsTestCaseProven(nil))
	assert.False(t, IsTestCaseProven(map[string]any{}))
	_, ok = coerceNonNegInt(-5)
	assert.False(t, ok)
	_, ok = coerceNonNegInt("invalid")
	assert.False(t, ok)
	n64, ok := coerceNonNegInt(int64(7))
	assert.True(t, ok)
	assert.Equal(t, 7, n64)
	nf64, ok := coerceNonNegInt(float64(3))
	assert.True(t, ok)
	assert.Equal(t, 3, nf64)
}

func TestMigrateAuditorPrivKey_SecurityAndPathBoundaries(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()

	// Destination inside project root must be rejected fail-closed.
	insideDest := filepath.Join(projectRoot, "nested", "auditor.priv")
	err := ensureOutsideProjectRoot(projectRoot, insideDest)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be outside project root")

	// Destination equal to project root must be rejected.
	err = ensureOutsideProjectRoot(projectRoot, projectRoot)
	require.Error(t, err)

	// External destination outside project root succeeds.
	externalDir := t.TempDir()
	externalDest := filepath.Join(externalDir, "keys", "auditor.priv")
	require.NoError(t, ensureOutsideProjectRoot(projectRoot, externalDest))

	// resolveMigrationDestPath handles relative and tilde paths.
	relResolved, err := resolveMigrationDestPath("relative/auditor.priv")
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(relResolved))

	tildeResolved, err := resolveMigrationDestPath("~/.zqk/test-auditor.priv")
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(tildeResolved))

	// resolveSymlinksBestEffort handles non-existent deep nested children.
	deepNonExistent := filepath.Join(externalDir, "nonexistent", "a", "b", "key")
	resolvedDeep := resolveSymlinksBestEffort(deepNonExistent)
	assert.True(t, filepath.IsAbs(resolvedDeep))

	// enforceSecureKeyPerm and verifySecureKeyPerm fail closed on missing files and bad perms.
	missingKey := filepath.Join(externalDir, "missing.priv")
	require.Error(t, enforceSecureKeyPerm(missingKey))
	require.Error(t, verifySecureKeyPerm(missingKey))

	// atomicWriteSecureKey writes 0600 file cleanly and fails closed when dest is a directory.
	require.NoError(t, atomicWriteSecureKey(externalDest, []byte("secret-key-bytes")))
	require.NoError(t, verifySecureKeyPerm(externalDest))

	badPermPath := filepath.Join(externalDir, "world.priv")
	require.NoError(t, fileutil.WriteFile(badPermPath, []byte("k"), paths.FilePerm644))
	err = verifySecureKeyPerm(badPermPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected 0600 permissions")

	// atomicWriteSecureKey fails closed if parent path is a regular file.
	fileParent := filepath.Join(externalDir, "file-blocker")
	require.NoError(t, fileutil.WriteFile(fileParent, []byte("x"), paths.FilePerm600))
	require.Error(t, atomicWriteSecureKey(filepath.Join(fileParent, "auditor.priv"), []byte("k")))
}

func TestResolveAuditorPrivKeyPath_PrecedenceAndEnv(t *testing.T) {
	projectRoot := t.TempDir()

	// 1. ZQK_TRAY_SIGNING_KEY relative path resolves under projectRoot.
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "custom/keys/auditor.priv")
	gotRel := ResolveAuditorPrivKeyPath(projectRoot)
	assert.Equal(t, filepath.Join(projectRoot, "custom", "keys", "auditor.priv"), gotRel)

	// 2. ZQK_TRAY_SIGNING_KEY ~/ path expands home directory.
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "~/custom-zqk-qa/auditor.priv")
	gotTilde := ResolveAuditorPrivKeyPath(projectRoot)
	assert.True(t, filepath.IsAbs(gotTilde))
	assert.True(t, strings.HasSuffix(gotTilde, filepath.Join("custom-zqk-qa", "auditor.priv")))

	// 3. When env is unset and project-local key exists, project-local takes precedence.
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")
	localKey := DefaultAuditorPrivKeyPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(localKey), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(localKey, []byte("local-key"), paths.FilePerm600))
	assert.Equal(t, localKey, ResolveAuditorPrivKeyPath(projectRoot))

	// 4. When local key is absent, falls back to external key (if present) or local default.
	emptyRoot := t.TempDir()
	gotFallback := ResolveAuditorPrivKeyPath(emptyRoot)
	assert.NotEmpty(t, gotFallback)
}

func TestMigrateAuditorPrivKey_EndToEndAndIdempotent(t *testing.T) {
	t.Parallel()

	// Empty project root fails closed.
	_, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{})
	require.Error(t, err)

	// Neither source nor destination exists -> not_found.
	projectRoot := t.TempDir()
	extDir := t.TempDir()
	destPath := filepath.Join(extDir, "auditor.priv")
	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusNotFound, res.Status)

	// Empty source key fails closed.
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(srcPath), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(srcPath, nil, paths.FilePerm600))
	_, err = MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is empty")

	// Generate a real ECDSA P-256 auditor key at srcPath.
	require.NoError(t, fileutil.Remove(srcPath))
	signer, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)
	require.NotNil(t, signer)

	// Dry-run before copy leaves source intact.
	dryRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
		DryRun:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusDryRun, dryRes.Status)
	assert.True(t, fileutil.IsRegularFile(srcPath))

	// Real migration copies atomically (0600), verifies bytes, creates auditor.pub, and removes source.
	migRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusMigrated, migRes.Status)
	assert.True(t, migRes.Verified)
	assert.True(t, migRes.SourceRemoved)
	assert.True(t, migRes.PublicKeyEnsured)
	assert.False(t, fileutil.IsRegularFile(srcPath))
	assert.True(t, fileutil.IsRegularFile(destPath))

	// Re-running after migration is idempotent -> already_migrated.
	againRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusAlreadyMigrated, againRes.Status)
	assert.True(t, againRes.Verified)

	// If source reappears with identical bytes, dry-run reports dry_run and real run cleans source.
	migratedBytes, err := fileutil.ReadFile(destPath)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(srcPath, migratedBytes, paths.FilePerm600))
	sameDryRes, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
		DryRun:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusDryRun, sameDryRes.Status)
	assert.True(t, sameDryRes.Verified)

	// Mismatched destination key refuses to overwrite.
	require.NoError(t, fileutil.WriteFile(srcPath, []byte("different-private-key"), paths.FilePerm600))
	_, err = MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to overwrite")
}

func TestAuditorSigner_NilAndEdgePaths(t *testing.T) {
	t.Parallel()

	var nilSigner *AuditorSigner
	_, err := nilSigner.Sign([]byte("payload"))
	require.Error(t, err)
	assert.Empty(t, nilSigner.PublicKey())
	assert.Nil(t, nilSigner.PrivateKey())

	emptySigner := &AuditorSigner{}
	_, err = emptySigner.Sign([]byte("payload"))
	require.Error(t, err)
	assert.Empty(t, emptySigner.PublicKey())

	// Trailing data after valid PEM block logs warning but still loads signer.
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "auditor.priv")
	signer, err := NewAuditorSigner(keyPath)
	require.NoError(t, err)
	raw, err := fileutil.ReadFile(keyPath)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(keyPath, append(raw, []byte("\nextra-trailing-bytes\n")...), paths.FilePerm600))
	reloaded, err := NewAuditorSigner(keyPath)
	require.NoError(t, err)
	assert.Equal(t, signer.PublicKey(), reloaded.PublicKey())

	// GetAuditorPublicKeyHex rejects empty path, missing file, and invalid PEM.
	_, err = GetAuditorPublicKeyHex("")
	require.Error(t, err)
	_, err = GetAuditorPublicKeyHex(filepath.Join(dir, "missing.priv"))
	require.Error(t, err)
	badPEM := filepath.Join(dir, "bad.pem")
	require.NoError(t, fileutil.WriteFile(badPEM, []byte("not-a-pem"), paths.FilePerm600))
	_, err = GetAuditorPublicKeyHex(badPEM)
	require.Error(t, err)

	// ecdsaPublicKeyCoordinatesHex rejects nil key.
	_, ok := ecdsaPublicKeyCoordinatesHex(nil)
	assert.False(t, ok)
}

func TestAuditorService_RunReplaysWALAndCancelsCleanly(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	wal, err := lifecycle.GetOrCreateLifecycleWAL(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, lifecycle.CloseLifecycleWAL(root))
	})

	signer, err := NewAuditorSigner(filepath.Join(root, "auditor.priv"))
	require.NoError(t, err)
	store := newMockQASuccessStore()
	emitter := NewInterruptEmitter(root)
	svc := NewAuditorService(wal, store, signer, emitter, NewGuidanceEngine(), NewAuditorGateForProject(store, root))

	require.NoError(t, wal.Append(&lifecycle.LifecycleEvent{
		Ts:        time.Now().UTC(),
		EventType: lifecycle.EventTypeStatusTransition,
		ID:        "BLI-WAL-RUN-001",
		Kind:      objects.KindBacklogItem,
		ToStatus:  objects.ObjectStatusInProgress,
	}))
	require.NoError(t, wal.Sync())

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_auditor_service_run", "verify AuditorService.Run replay and clean cancel").
		StartSimple(func() {
			doneCh <- svc.Run(ctx)
		})

	require.Eventually(t, func() bool {
		return fileutil.IsRegularFile(svc.getIDEPath())
	}, 3*time.Second, 15*time.Millisecond, "expected AuditorService.Run to persist cursor checkpoint")

	cancel()
	select {
	case runErr := <-doneCh:
		assert.ErrorIs(t, runErr, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AuditorService.Run to exit after cancel")
	}
}

func TestASTAuditor_AndDeliverables_EdgeCoverage(t *testing.T) {
	t.Parallel()

	// ExtractArtifactList handles []any with map[any]any, top-level map[string]any, and map[any]any.
	got := ExtractArtifactList([]any{
		"a.go",
		map[string]any{"path": "b.go"},
		map[any]any{"file": "c.go"},
	})
	assert.Equal(t, []string{"a.go", "b.go", "c.go"}, got)
	assert.Equal(t, []string{"d.go"}, ExtractArtifactList(map[string]any{"artifact": "d.go"}))
	assert.Equal(t, []string{"e.go"}, ExtractArtifactList(map[any]any{"path": "e.go"}))

	// ASTAuditor detects ConstMagic pseudo-constants and Get*Generator anti-patterns in source.
	auditor := NewASTAuditor()
	src := strings.Join([]string{
		"package sample",
		"const ConstMagicFoo = 42",
		"type Svc struct{}",
		"func (s *Svc) GetHeavyGenerator() {}",
		"func Run(s *Svc) {",
		"\tfor i := 0; i < 3; i++ {",
		"\t\ts.GetHeavyGenerator()",
		"\t}",
		"}",
	}, "\n")
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "sample.go")
	require.NoError(t, fileutil.WriteFile(srcPath, []byte(src), paths.FilePerm644))
	violations, err := auditor.AuditFile(srcPath)
	require.NoError(t, err)
	require.NotEmpty(t, violations)
}
