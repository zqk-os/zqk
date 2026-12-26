package guard

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingCloser struct{}

func (failingCloser) Close() error { return errors.New("close failed") }

func writeBoundaryBlocker(t *testing.T, targetPath string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(targetPath, []byte("blocker"), paths.FilePerm600))
}

func setupBoundaryApprover(t *testing.T, root string) string {
	t.Helper()
	keyPath, pubHex := setupExternalApprover(t, root, "ACC-APPROVER-01", []string{"approver"})
	require.NotEmpty(t, pubHex)
	return keyPath
}

func newBoundaryCapabilityStore(t *testing.T) (string, *CapabilityGrantStore, *CapabilityGrantSigner) {
	t.Helper()
	root, store, signer, pub := newTestCapabilityStore(t)
	require.NotEmpty(t, pub)
	return root, store, signer
}

func recordBoundaryAttestation(t *testing.T, ctx context.Context, root, fileName, content, reason string) *Attestation {
	t.Helper()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, fileName), []byte(content), paths.FilePerm600))
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files:  []string{fileName},
		Reason: reason,
	})
	require.NoError(t, err)
	return att
}

func issueBoundaryWriteGrant(ctx context.Context, root, keyPath, reason string, now time.Time) (*WriteGrant, error) {
	return IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{"CLAUDE.md"},
		AccountID: "ACC-1",
		SessionID: "SES-1",
		ExpiresIn: time.Hour,
		Reason:    reason,
		KeyPath:   keyPath,
		Now:       now,
	})
}

func TestJournalBoundaryErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// Place a regular file at GuardJournalPath parent dir so Open(GuardJournalPath) fails with ENOTDIR (non-NotExist).
	writeBoundaryBlocker(t, filepath.Dir(GuardJournalPath(root)))

	_, err := readJournalHeadLocked(GuardJournalPath(root))
	require.Error(t, err)

	_, err = ReadJournalEntries(root)
	require.Error(t, err)

	// Exercise closeJournalFile error path cleanly.
	closeJournalFile(failingCloser{})
}

func TestSaveAndRecordAttestationBoundaryErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. FindRequiredTestsForPaths failure inside runAttestationProtectedTests & verifyProtectedTestEvidence.
	root1 := t.TempDir()
	writeBoundaryBlocker(t, GrantsDir(root1))
	_, _, err := runAttestationProtectedTests(ctx, nil, root1, []string{"CLAUDE.md"}, RecordAttestationRequest{})
	require.Error(t, err)
	err = verifyProtectedTestEvidence(root1, []string{"CLAUDE.md"}, []string{"CLAUDE.md"}, &Attestation{ID: "ATT-1"})
	require.Error(t, err)

	// 2. saveAttestation MkdirAll failure via RecordAttestation when attestationsDir is a file.
	root2 := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root2, "a.txt"), []byte("hello"), paths.FilePerm600))
	writeBoundaryBlocker(t, attestationsDir(root2))
	_, err = RecordAttestation(ctx, nil, root2, RecordAttestationRequest{
		Files:  []string{"a.txt"},
		Reason: "test save error",
	})
	require.Error(t, err)

	// 3. saveAttestation WriteFileAtomic failure (target path is a directory) & latest pointer failure.
	root3 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(attestationFilePath(root3, "ATT-DIR"), paths.DirPerm755))
	require.Error(t, saveAttestation(root3, &Attestation{ID: "ATT-DIR"}, false))

	require.NoError(t, fileutil.MkdirAll(filepath.Join(GuardDir(root3), latestAttestFile), paths.DirPerm755))
	require.Error(t, saveAttestation(root3, &Attestation{ID: "ATT-LATEST"}, true))

	// 4. RecordAttestation journal append failure (journal path is a directory).
	root4 := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root4, "b.txt"), []byte("hello"), paths.FilePerm600))
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root4), paths.DirPerm755))
	_, err = RecordAttestation(ctx, nil, root4, RecordAttestationRequest{
		Files:  []string{"b.txt"},
		Reason: "test journal error",
	})
	require.Error(t, err)
}

func newDisparityFixtureRoot(t *testing.T, ctx context.Context) (string, *Attestation) {
	t.Helper()
	root := t.TempDir()
	return root, recordBoundaryAttestation(t, ctx, root, "a.txt", "a", "initial")
}

func setupProtectedGrantFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	keyPath := setupBoundaryApprover(t, root)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("rules"), paths.FilePerm600))
	return root, keyPath
}

func TestDisparityAndOverrideBoundaryErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. CreateDisparityRequest journal head failure.
	root1, att := newDisparityFixtureRoot(t, ctx)
	require.NoError(t, fileutil.WriteFile(GuardJournalPath(root1), []byte("{corrupt\n"), paths.FilePerm600))
	_, err := CreateDisparityRequest(ctx, root1, CreateDisparityInput{
		AttestationID: att.ID,
		ActualFiles:   []string{"a.txt", "b.txt"},
	})
	require.Error(t, err)

	// 2. CreateDisparityRequest hash differing file failure (directory) and disparitiesDir MkdirAll failure.
	root2, att2 := newDisparityFixtureRoot(t, ctx)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root2, "dir-diff"), paths.DirPerm755))
	_, err = CreateDisparityRequest(ctx, root2, CreateDisparityInput{
		AttestationID: att2.ID,
		ActualFiles:   []string{"a.txt", "dir-diff"},
	})
	require.Error(t, err)

	require.NoError(t, fileutil.WriteFile(filepath.Join(root2, "c.txt"), []byte("c"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(disparitiesDir(root2), []byte("blocker"), paths.FilePerm600))
	_, err = CreateDisparityRequest(ctx, root2, CreateDisparityInput{
		AttestationID: att2.ID,
		ActualFiles:   []string{"a.txt", "c.txt"},
	})
	require.Error(t, err)
}

func TestApproveOverrideAndPreCommitBoundaryErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	root := t.TempDir()
	keyPath := setupBoundaryApprover(t, root)
	att := recordBoundaryAttestation(t, ctx, root, "a.txt", "a", "initial")
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.txt"), []byte("b"), paths.FilePerm600))
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{
		AttestationID: att.ID,
		ActualFiles:   []string{"a.txt", "b.txt"},
	})
	require.NoError(t, err)

	// 1. ApproveDisparity fails when overridesDir is a file.
	require.NoError(t, fileutil.WriteFile(overridesDir(root), []byte("blocker"), paths.FilePerm600))
	_, err = ApproveDisparity(ctx, nil, root, disp.ID, keyPath)
	require.Error(t, err)

	// 2. ApproveDisparity fails when target override file path is a directory.
	require.NoError(t, fileutil.Remove(overridesDir(root)))
	require.NoError(t, fileutil.MkdirAll(OverrideFilePath(root, disp.ID), paths.DirPerm755))
	_, err = ApproveDisparity(ctx, nil, root, disp.ID, keyPath)
	require.Error(t, err)

	// 3. loadOverrideToken skips unreadable (broken symlink) .json entries in overridesDir.
	require.NoError(t, fileutil.Symlink(filepath.Join(root, "no-such.json"), filepath.Join(overridesDir(root), "broken.json")))
	tok, err := loadOverrideToken(root, "", att.ID)
	require.NoError(t, err)
	require.Nil(t, tok)

	// 4. finalizeAttestationVerification + WritePreCommitAttestationResult write error when pre-commit dir is a file.
	preCommitPath := filepath.Join(root, paths.ProjectDataDir, "pre-commit")
	require.NoError(t, fileutil.WriteFile(preCommitPath, []byte("blocker"), paths.FilePerm600))
	res, err := finalizeAttestationVerification(root, true, &VerifyAttestationResult{Valid: true}, nil)
	require.NoError(t, err)
	require.True(t, res.Valid)
}

func TestOverrideBindingsAndAmendmentBoundaryErrors(t *testing.T) {
	t.Parallel()

	// 1. verifyOverrideBindings: corrupt journal head & AfterHashes directory hash error.
	root1 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(GuardJournalPath(root1)), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(GuardJournalPath(root1), []byte("{bad\n"), paths.FilePerm600))
	att := &Attestation{ID: "ATT-1", Files: []string{"a.txt"}}
	disp := DisparityRequest{AttestationID: "ATT-1"}
	require.Error(t, verifyOverrideBindings(root1, att, disp, []string{"a.txt"}, []string{"a.txt"}))

	root2 := t.TempDir()
	head, err := CurrentJournalHead(root2)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root2, "as-dir"), paths.DirPerm755))
	disp2 := DisparityRequest{
		AttestationID: "ATT-2",
		JournalHead:   head,
		DeclaredFiles: []string{"a.txt"},
		ActualFiles:   []string{"a.txt"},
		AfterHashes:   map[string]string{"as-dir": "deadbeef"},
	}
	require.Error(t, verifyOverrideBindings(root2, &Attestation{ID: "ATT-2", Files: []string{"a.txt"}}, disp2, []string{"a.txt"}, []string{"a.txt"}))

	// 2. applyOverrideAmendment: markNonceSpent failure (GuardDir is a file).
	root3 := t.TempDir()
	writeBoundaryBlocker(t, GuardDir(root3))
	tok := &SignedOverrideToken{DisparityID: "DSP-1", Disparity: DisparityRequest{Nonce: "n1"}}
	require.Error(t, applyOverrideAmendment(root3, &Attestation{ID: "ATT-3"}, tok, []string{"a.txt"}, []string{"a.txt"}))

	// 3. applyOverrideAmendment: saveAttestation failure (attestationsDir is a file).
	root4 := t.TempDir()
	writeBoundaryBlocker(t, attestationsDir(root4))
	require.Error(t, applyOverrideAmendment(root4, &Attestation{ID: "ATT-4"}, tok, []string{"a.txt"}, []string{"a.txt"}))

	// 4. applyOverrideAmendment: journal append failure (journal path is a directory).
	root5 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root5), paths.DirPerm755))
	require.Error(t, applyOverrideAmendment(root5, &Attestation{ID: "ATT-5"}, tok, []string{"a.txt"}, []string{"a.txt"}))
}

func TestCapabilityGrantStorageAndRankingBoundaries(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// 1. rankCapabilityCandidates tie-breaker by IssuedAt descending.
	gOld := &CapabilityGrant{ID: "CAP-OLD", Capability: "c", Principal: "P1", IssuedAt: now.Add(-time.Hour)}
	gNew := &CapabilityGrant{ID: "CAP-NEW", Capability: "c", Principal: "P1", IssuedAt: now}
	ranked := rankCapabilityCandidates([]*CapabilityGrant{gOld, gNew}, "c", "P1", "", nil)
	require.Len(t, ranked, 2)
	require.Equal(t, "CAP-NEW", ranked[0].grant.ID)

	// 2. IssueCapabilityGrant saveCapabilityGrant error (CapabilityGrantsDir is a file).
	root1, store1, signer1 := newBoundaryCapabilityStore(t)
	writeBoundaryBlocker(t, CapabilityGrantsDir(root1))
	_, err := store1.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "cap.a",
		Principal:  "P1",
		Lifetime:   LifetimeOnce,
		Now:        now,
	}, signer1)
	require.Error(t, err)
	require.Error(t, saveCapabilityRevocations(root1, map[string]CapabilityRevocation{}))
	require.Error(t, saveCapabilityConsumptions(root1, map[string]CapabilityConsumption{}))

	// 3. IssueCapabilityGrant journal failure (journal path is a directory).
	root2, store2, signer2 := newBoundaryCapabilityStore(t)
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root2), paths.DirPerm755))
	_, err = store2.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "cap.b",
		Principal:  "P1",
		Lifetime:   LifetimeOnce,
		Now:        now,
	}, signer2)
	require.Error(t, err)

	// 4. loadAllCapabilityGrants broken symlink + load revocations/consumptions on directory.
	root3 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(CapabilityGrantsDir(root3), paths.DirPerm755))
	require.NoError(t, fileutil.Symlink(filepath.Join(root3, "missing.json"), filepath.Join(CapabilityGrantsDir(root3), "broken.json")))
	_, err = loadAllCapabilityGrants(root3)
	require.Error(t, err)

	require.NoError(t, fileutil.MkdirAll(capabilityRevocationsPath(root3), paths.DirPerm755))
	_, err = loadCapabilityRevocations(root3)
	require.Error(t, err)

	require.NoError(t, fileutil.MkdirAll(capabilityConsumptionsPath(root3), paths.DirPerm755))
	_, err = loadCapabilityConsumptions(root3)
	require.Error(t, err)
}

func TestCapabilityGrantConsumeAndRevokeRollbackBoundaries(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	root, store, signer := newBoundaryCapabilityStore(t)
	grant, err := store.IssueCapabilityGrant(IssueCapabilityGrantRequest{
		Capability: "cap.once",
		Principal:  "P1",
		Lifetime:   LifetimeOnce,
		Now:        now,
	}, signer)
	require.NoError(t, err)

	// 1. consumeAndJournalGrantLocked: saveCapabilityConsumptions error rolls back in-memory consumption.
	require.NoError(t, fileutil.MkdirAll(capabilityConsumptionsPath(root), paths.DirPerm755))
	cand := capabilityCandidate{grant: grant, matchedBy: "principal", priority: 1}
	_, err = store.consumeAndJournalGrantLocked(cand, "cap.once", "P1", "", nil, CapabilityAuthRequest{}, now)
	require.Error(t, err)
	require.NotContains(t, store.consumptions, grant.ID)

	// 2. consumeAndJournalGrantLocked: journal failure after consumption succeeds.
	require.NoError(t, fileutil.RemoveAll(capabilityConsumptionsPath(root)))
	require.NoError(t, fileutil.RemoveAll(GuardJournalPath(root)))
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root), paths.DirPerm755))
	_, err = store.consumeAndJournalGrantLocked(cand, "cap.once", "P1", "", nil, CapabilityAuthRequest{}, now)
	require.Error(t, err)

	// 3. RevokeCapabilityGrant: saveCapabilityRevocations error rolls back both absent and prior entries.
	require.NoError(t, fileutil.MkdirAll(capabilityRevocationsPath(root), paths.DirPerm755))
	_, err = store.RevokeCapabilityGrant(grant.ID, "ACC-APPROVER-01", "first")
	require.Error(t, err)
	require.NotContains(t, store.revocations, grant.ID)

	prev := CapabilityRevocation{GrantID: grant.ID, RevokedBy: "ACC-OLD", Reason: "prior"}
	store.revocations[grant.ID] = prev
	_, err = store.RevokeCapabilityGrant(grant.ID, "ACC-APPROVER-01", "second")
	require.Error(t, err)
	require.Equal(t, prev, store.revocations[grant.ID])

	// 4. RevokeCapabilityGrant: journal failure after revocation persists.
	require.NoError(t, fileutil.RemoveAll(capabilityRevocationsPath(root)))
	_, err = store.RevokeCapabilityGrant(grant.ID, "ACC-APPROVER-01", "journal-fail")
	require.Error(t, err)
}

func TestWriteGrantsAndKeysBoundaryErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// 1. IssueGrant saveGrant error (GrantsDir is a file) + ListGrants ReadDir error.
	root1, key1 := setupProtectedGrantFixture(t)
	writeBoundaryBlocker(t, GrantsDir(root1))
	_, err := issueBoundaryWriteGrant(ctx, root1, key1, "save fail", now)
	require.Error(t, err)
	_, err = ListGrants(root1)
	require.Error(t, err)

	// 2. ListGrants skips non-json/dir and fails on unreadable broken symlink .json.
	root2 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(GrantsDir(root2), "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(GrantsDir(root2), "note.txt"), []byte("x"), paths.FilePerm600))
	grants, err := ListGrants(root2)
	require.NoError(t, err)
	require.Empty(t, grants)

	require.NoError(t, fileutil.Symlink(filepath.Join(root2, "missing.json"), filepath.Join(GrantsDir(root2), "broken.json")))
	_, err = ListGrants(root2)
	require.Error(t, err)

	// 3. GenerateExternalKeyPair, SaveApproversConfig, AuthenticateApprover boundary errors.
	keyDirAsFile := filepath.Join(t.TempDir(), "key-is-dir")
	require.NoError(t, fileutil.MkdirAll(keyDirAsFile, paths.DirPerm755))
	_, _, err = GenerateExternalKeyPair(keyDirAsFile)
	require.Error(t, err)

	root3 := t.TempDir()
	writeBoundaryBlocker(t, filepath.Dir(ApproversConfigPath(root3)))
	require.Error(t, SaveApproversConfig(root3, nil))

	root4 := t.TempDir()
	extKey := filepath.Join(t.TempDir(), "ext.priv")
	_, _, err = GenerateExternalKeyPair(extKey)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(ApproversConfigPath(root4)), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(ApproversConfigPath(root4), []byte(":::[broken"), paths.FilePerm600))
	_, err = AuthenticateApprover(ctx, nil, root4, extKey)
	require.Error(t, err)
}

func TestWriteGrantJournalAndStatusBoundaries(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	// 1. IssueGrant journal failure when journal path is a directory.
	root1, key1 := setupProtectedGrantFixture(t)
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root1), paths.DirPerm755))
	_, err := issueBoundaryWriteGrant(context.Background(), root1, key1, "journal fail", now)
	require.Error(t, err)

	// 2. AuthorizeProtectedWrite unknown status ("pending") and journal append failure.
	root2, key2 := setupProtectedGrantFixture(t)
	g, err := issueBoundaryWriteGrant(context.Background(), root2, key2, "pending status test", now)
	require.NoError(t, err)

	// Mutate status to a non-active custom value (note: Status is not part of signableBytes).
	g.Status = "pending"
	require.NoError(t, saveGrant(root2, g))
	_, err = AuthorizeProtectedWrite(root2, "CLAUDE.md", "ACC-1", "SES-1", now)
	require.Error(t, err)

	// Restore active status, block journal with a directory, and exercise AuthorizeProtectedWrite + RevokeGrant journal failures.
	g.Status = GrantStatusActive
	require.NoError(t, saveGrant(root2, g))
	require.NoError(t, fileutil.RemoveAll(GuardJournalPath(root2)))
	require.NoError(t, fileutil.MkdirAll(GuardJournalPath(root2), paths.DirPerm755))
	_, err = AuthorizeProtectedWrite(root2, "CLAUDE.md", "ACC-1", "SES-1", now)
	require.Error(t, err)
	_, err = RevokeGrant(root2, g.ID, "ACC-APPROVER-01", "journal fail")
	require.Error(t, err)
}
