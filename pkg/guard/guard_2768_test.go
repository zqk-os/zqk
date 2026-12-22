package guard

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/precommit"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644))
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "initial")
	return dir
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
	return string(out)
}

func setupExternalApprover(t *testing.T, projectRoot, accountID string, roles []string) (keyPath, pubHex string) {
	t.Helper()
	extDir := t.TempDir()
	keyPath = filepath.Join(extDir, "approver.priv")
	_, pubHex, err := GenerateExternalKeyPair(keyPath)
	require.NoError(t, err)
	require.NoError(t, SaveApproversConfig(projectRoot, []ApproverBinding{
		{
			AccountID: accountID,
			Roles:     roles,
			PublicKey: pubHex,
		},
	}))
	return keyPath, pubHex
}

func TestProtectedPaths_DefaultsAndFailClosed(t *testing.T) {
	root := t.TempDir()

	patterns, err := LoadProtectedPaths(root)
	require.NoError(t, err)
	require.NotEmpty(t, patterns)

	// Host steering files, cursor hooks/skills, zqk hooks/skills match (case-insensitively).
	for _, p := range []string{
		"CLAUDE.md",
		"claude.md",
		"AGENTS.md",
		".cursor/hooks.json",
		".cursor/hooks/pre-edit.sh",
		".cursor/skills/my-skill/SKILL.md",
		".zqk/hooks/pre-commit.sh",
		".zqk/skills/custom.md",
		".claude/settings.json",
	} {
		matched, _ := MatchProtectedPath(p, patterns)
		assert.True(t, matched, "expected %q to be protected", p)
	}

	// Normal source files are not protected.
	for _, p := range []string{"pkg/guard/grants.go", "README.md", "cmd/zqk/main.go"} {
		matched, _ := MatchProtectedPath(p, patterns)
		assert.False(t, matched, "expected %q not to be protected", p)
	}

	// Corrupt config file must fail closed.
	cfgPath := ProtectedPathsConfigPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(":::not-valid-yaml::: ["), 0o644))
	_, err = LoadProtectedPaths(root)
	require.Error(t, err, "corrupt protected_paths.yaml must fail closed")
}

func TestWriteGrants_LifecycleSessionExpiryAndBaseHash(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	approverKey, _ := setupExternalApprover(t, root, "ACC-APPROVER", []string{"approver"})

	hookFile := ".cursor/hooks.json"
	absHook := filepath.Join(root, filepath.FromSlash(hookFile))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(absHook), 0o755))
	require.NoError(t, fileutil.WriteFile(absHook, []byte(`{"v":1}`), 0o644))

	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 1. Denied with no grant; denial names path, account, session, and grant command.
	_, err := AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime)
	require.Error(t, err)
	assert.Contains(t, err.Error(), hookFile)
	assert.Contains(t, err.Error(), "ACC-DEV")
	assert.Contains(t, err.Error(), "ZQK-001")
	assert.Contains(t, err.Error(), "zqk grant issue")

	// 2. Issue one-time grant for ACC-DEV / ZQK-001.
	g, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{hookFile},
		AccountID: "ACC-DEV",
		SessionID: "ZQK-001",
		OneTime:   true,
		Reason:    "Update pre-edit hook",
		KeyPath:   approverKey,
		Now:       baseTime,
	})
	require.NoError(t, err)
	require.NotEmpty(t, g.Signature)

	// 3. Different session under same account is DENIED.
	_, err = AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-002", baseTime)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ZQK-002")

	// 4. First authorized write succeeds and spends the one-time grant.
	used, err := AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime)
	require.NoError(t, err)
	assert.Equal(t, g.ID, used.ID)
	assert.Equal(t, GrantStatusSpent, used.Status)

	// 5. Second write with spent one-time grant is DENIED.
	_, err = AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already spent")

	// 6. Time-boxed grant succeeds before expiry and fails after expiry.
	tbGrant, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{hookFile},
		AccountID: "ACC-DEV",
		SessionID: "ZQK-001",
		ExpiresIn: 10 * time.Minute,
		Reason:    "Time-boxed edit",
		KeyPath:   approverKey,
		Now:       baseTime.Add(-time.Second),
	})
	require.NoError(t, err)

	_, err = AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime.Add(5*time.Minute))
	require.NoError(t, err)

	_, err = AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime.Add(15*time.Minute))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expired")

	// 7. Base hash mismatch denies write even when grant is live.
	require.NoError(t, fileutil.WriteFile(absHook, []byte(`{"v":2}`), 0o644))
	_, err = AuthorizeProtectedWrite(root, hookFile, "ACC-DEV", "ZQK-001", baseTime.Add(6*time.Minute))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "base hash mismatch")

	// 8. Revoke grant works and is journaled.
	revoked, err := RevokeGrant(root, tbGrant.ID, "ACC-APPROVER", "cleanup")
	require.NoError(t, err)
	assert.Equal(t, GrantStatusRevoked, revoked.Status)

	// 9. Hash-chained guard journal verifies cleanly via storage.VerifyStreamChains.
	chainRes, err := storage.VerifyStreamChains(root, GuardJournalStreamKind)
	require.NoError(t, err)
	assert.True(t, chainRes.Valid, "guard journal chain must verify cleanly: %+v", chainRes.Violations)
	assert.GreaterOrEqual(t, chainRes.EntriesVerified, 4)
}

func TestAuthenticateApprover_RejectsInRepoKeyAndNonApproverRole(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// 1. Key inside project root must be rejected (agent-readable project path).
	inRepoKey := filepath.Join(root, ".zqk", "keystore", "evil.priv")
	_, inRepoPub, err := GenerateExternalKeyPair(inRepoKey)
	require.NoError(t, err)
	require.NoError(t, SaveApproversConfig(root, []ApproverBinding{
		{AccountID: "ACC-EVIL", Roles: []string{"approver"}, PublicKey: inRepoPub},
	}))
	_, err = AuthenticateApprover(ctx, nil, root, inRepoKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside outside project root")

	// 2. External key bound to non-approver role must be rejected.
	extKey, extPub := setupExternalApprover(t, root, "ACC-DEV", []string{"developer"})
	_, err = AuthenticateApprover(ctx, nil, root, extKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not hold an approver role")

	// 3. External key bound to approver role succeeds.
	require.NoError(t, SaveApproversConfig(root, []ApproverBinding{
		{AccountID: "ACC-SEC", Roles: []string{"approver"}, PublicKey: extPub},
	}))
	ident, err := AuthenticateApprover(ctx, nil, root, extKey)
	require.NoError(t, err)
	assert.Equal(t, "ACC-SEC", ident.AccountID)
}

func TestAttestationVerify_DisparitySignedOverrideAndReplayRejection(t *testing.T) {
	ctx := context.Background()
	root := initTestGitRepo(t)
	approverKey, _ := setupExternalApprover(t, root, "ACC-APPROVER", []string{"approver"})

	// Stage two files, attest only one.
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644))
	runGit(t, root, "add", "a.go", "b.go")

	ident := IdentityRecord{AccountID: "ACC-DEV", SessionID: "ZQK-100"}
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files:    []string{"a.go"},
		Reason:   "Initial change",
		Identity: ident,
	})
	require.NoError(t, err)

	// Verify fails closed listing unattested b.go, and writes blocking pre-commit category.
	res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:         true,
		WritePreCommit: true,
	})
	require.Error(t, err)
	assert.False(t, res.Valid)
	assert.Equal(t, []string{"b.go"}, res.UnattestedFiles)
	assert.NotEmpty(t, res.Remediation)

	agg, aggErr := precommit.ReadAggregated(root)
	require.NoError(t, aggErr)
	assert.True(t, agg.Block, "pre-commit must block when attestation fails")
	assert.False(t, agg.Categories[PreCommitCategoryAttestation].OK)

	// Create disparity request.
	now := time.Now().UTC()
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{
		AttestationID: att.ID,
		Staged:        true,
		Reason:        "Formatter added b.go",
		ExpiresIn:     15 * time.Minute,
		Now:           now,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"b.go"}, disp.AddedFiles)
	assert.NotEmpty(t, disp.Nonce)
	assert.NotEmpty(t, disp.JournalHead)

	// Rejection test 1: wrong/untrusted key.
	wrongKeyDir := t.TempDir()
	wrongPriv, wrongPub, err := GenerateExternalKeyPair(filepath.Join(wrongKeyDir, "wrong.priv"))
	require.NoError(t, err)
	wrongTok := &SignedOverrideToken{
		DisparityID:       disp.ID,
		Disparity:         *disp,
		ApproverAccountID: "ACC-FAKE",
		ApproverPublicKey: wrongPub,
		ApprovedAt:        now.Format(time.RFC3339),
	}
	wrongSignable, err := wrongTok.signableBytes()
	require.NoError(t, err)
	wrongTok.Signature, err = SignPayload(wrongPriv, wrongSignable)
	require.NoError(t, err)
	wrongPath := filepath.Join(t.TempDir(), "wrong_override.json")
	wrongBytes, _ := json.Marshal(wrongTok)
	require.NoError(t, fileutil.WriteFile(wrongPath, wrongBytes, 0o600))

	_, err = VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:       true,
		OverridePath: wrongPath,
		Now:          now,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "signature verification failed")

	// Sign validly with external approver key.
	tok, err := ApproveDisparity(ctx, nil, root, disp.ID, approverKey)
	require.NoError(t, err)

	// Rejection test 2: expired token.
	_, err = VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:       true,
		OverridePath: OverrideFilePath(root, tok.DisparityID),
		Now:          now.Add(30 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expired")

	// Rejection test 3: altered bound field (tampered file content -> after_hash mismatch).
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b // tampered\n"), 0o644))
	_, err = VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:       true,
		OverridePath: OverrideFilePath(root, tok.DisparityID),
		Now:          now.Add(1 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "after_hash mismatch")
	// Restore b.go to match disparity after_hash.
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644))

	// Valid override succeeds, amends attestation, journals override, and spends nonce!
	passRes, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:         true,
		OverridePath:   OverrideFilePath(root, tok.DisparityID),
		WritePreCommit: true,
		Now:            now.Add(2 * time.Minute),
	})
	require.NoError(t, err)
	assert.True(t, passRes.Valid)
	assert.True(t, passRes.AmendedByOverride)

	// Verify attestation was amended in place and preserves original + added files.
	amended, err := LoadAttestation(root, att.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go", "b.go"}, amended.Files)
	require.Len(t, amended.Amendments, 1)
	assert.Equal(t, []string{"a.go"}, amended.Amendments[0].OriginalFiles)
	assert.Equal(t, []string{"b.go"}, amended.Amendments[0].AddedFiles)

	// Verify pre-commit now unblocked.
	agg, err = precommit.ReadAggregated(root)
	require.NoError(t, err)
	assert.False(t, agg.Block)

	// Verify journal recorded attest_override preserving original_files and added_files.
	entries, err := ReadJournalEntries(root)
	require.NoError(t, err)
	foundOverride := false
	for _, e := range entries {
		if e["event_type"] == "attest_override" {
			foundOverride = true
			assert.NotNil(t, e["original_files"])
			assert.NotNil(t, e["added_files"])
		}
	}
	assert.True(t, foundOverride, "expected attest_override entry in guard journal")

	// Rejection test 4: nonce reuse (replay) is rejected even if a new disparity tries to reuse the token.
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "c.go"), []byte("package c\n"), 0o644))
	runGit(t, root, "add", "c.go")
	_, err = VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Staged:       true,
		OverridePath: OverrideFilePath(root, tok.DisparityID),
		Now:          now.Add(3 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already been spent")
}

func TestAttestation_ValidationHookInRequiredTests(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	approverKey, _ := setupExternalApprover(t, root, "ACC-APPROVER", []string{"approver"})

	protFile := "CLAUDE.md"
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, protFile), []byte("# directives\n"), 0o644))

	_, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths:     []string{protFile},
		AccountID: "ACC-DEV",
		SessionID: "ZQK-200",
		OneTime:   true,
		Reason:    "Update directives",
		Requires:  []string{"TST-GUARD-001"},
		KeyPath:   approverKey,
	})
	require.NoError(t, err)

	ident := IdentityRecord{AccountID: "ACC-DEV", SessionID: "ZQK-200"}

	// Failing required test case rejects attestation.
	_, err = RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files:    []string{protFile},
		Reason:   "Directive update",
		Identity: ident,
		TestRunner: func(_ context.Context, _ storage.ObjectStorageProvider, _, tcID string) (TestEvidence, error) {
			return TestEvidence{TestCaseID: tcID, Status: "failed", EvidenceHash: "deadbeef"}, nil
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TST-GUARD-001")

	// Passing required test case succeeds and stores results + evidence hash.
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files:    []string{protFile},
		Reason:   "Directive update",
		Identity: ident,
		TestRunner: func(_ context.Context, _ storage.ObjectStorageProvider, _, tcID string) (TestEvidence, error) {
			return TestEvidence{TestCaseID: tcID, Status: "passed", EvidenceHash: "cafebabe"}, nil
		},
	})
	require.NoError(t, err)
	require.Len(t, att.TestResults, 1)
	assert.Equal(t, "TST-GUARD-001", att.TestResults[0].TestCaseID)
	assert.Equal(t, "passed", att.TestResults[0].Status)
	assert.NotEmpty(t, att.EvidenceHash)
}

func TestVerifyAttestation_WithoutLocalTrust_GitRef(t *testing.T) {
	ctx := context.Background()
	root := initTestGitRepo(t)

	// Commit trusted approvers.yaml and protected_paths.yaml on main.
	trustedKey, _ := setupExternalApprover(t, root, "ACC-TRUSTED", []string{"approver"})
	require.NoError(t, SaveProtectedPaths(root, []string{"CLAUDE.md", ".cursor/hooks*"}))
	runGit(t, root, "add", ".zqk/config/approvers.yaml", ".zqk/config/protected_paths.yaml")
	runGit(t, root, "commit", "-m", "commit trusted policy and approver key")

	// Create a feature commit adding a.go and b.go, attest only a.go.
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644))
	runGit(t, root, "add", "a.go", "b.go")
	runGit(t, root, "commit", "-m", "feature commit")

	ident := IdentityRecord{AccountID: "ACC-DEV", SessionID: "ZQK-300"}
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files:    []string{"a.go"},
		Reason:   "Feature work",
		Identity: ident,
	})
	require.NoError(t, err)

	// Attacker replaces local working-tree approvers.yaml with their own key!
	attackerKey, _ := setupExternalApprover(t, root, "ACC-ATTACKER", []string{"approver"})

	now := time.Now().UTC()
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{
		AttestationID: att.ID,
		Range:         "HEAD~1..HEAD",
		Now:           now,
	})
	require.NoError(t, err)

	// Attacker signs override using their key (which is in local approvers.yaml, NOT in HEAD~1).
	attackerTok, err := ApproveDisparity(ctx, nil, root, disp.ID, attackerKey)
	require.NoError(t, err)

	// Verification with --pub-key-ref HEAD~1 MUST reject attacker's override!
	_, err = VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Range:             "HEAD~1..HEAD",
		PubKeyRef:         "HEAD~1",
		ProtectedPathsRef: "HEAD~1",
		OverridePath:      OverrideFilePath(root, attackerTok.DisparityID),
		Now:               now.Add(1 * time.Minute),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "signature verification failed")

	// Restore trusted approver locally only so ApproveDisparity can sign with trustedKey,
	// then verify using --pub-key-ref HEAD~1 and --protected-paths-ref HEAD~1.
	_, trustedPub, err := LoadPrivateKeyStrict(trustedKey)
	require.NoError(t, err)
	require.NoError(t, SaveApproversConfig(root, []ApproverBinding{
		{AccountID: "ACC-TRUSTED", Roles: []string{"approver"}, PublicKey: trustedPub},
	}))
	validTok, err := ApproveDisparity(ctx, nil, root, disp.ID, trustedKey)
	require.NoError(t, err)

	res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		Range:             "HEAD~1..HEAD",
		PubKeyRef:         "HEAD~1",
		ProtectedPathsRef: "HEAD~1",
		OverridePath:      OverrideFilePath(root, validTok.DisparityID),
		Now:               now.Add(2 * time.Minute),
	})
	require.NoError(t, err)
	assert.True(t, res.Valid)
	assert.True(t, res.AmendedByOverride)
}

func TestLoadLocalTrustedPublicKeys_ResolvesAccountRolesFromDisk_GH2814(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "approver.priv")
	priv, pubHex, err := GenerateExternalKeyPair(keyPath)
	require.NoError(t, err)
	require.NotNil(t, priv)

	// Write CAS account with roles: [approver] on disk.
	accountsDir := filepath.Join(root, ".zqk", "process", "accounts")
	require.NoError(t, fileutil.MkdirAll(accountsDir, 0o755))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(accountsDir, "ACC-APPROVER-1.yaml"),
		[]byte("id: ACC-APPROVER-1\nkind: account\nroles:\n  - approver\n"),
	))

	// Write approvers.yaml WITHOUT duplicating roles (matching #2814 repro).
	require.NoError(t, SaveApproversConfig(root, []ApproverBinding{
		{AccountID: "ACC-APPROVER-1", PublicKey: pubHex},
	}))

	// Create target protected file and issue a one-time grant.
	targetPath := filepath.Join(root, ".claude", "settings.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(targetPath), 0o755))
	require.NoError(t, fileutil.WriteStandardFile(targetPath, []byte(`{"hooks":{}}`)))

	// Trusted key resolution must find pubHex from approvers.yaml + CAS account roles (no auditor.pub needed).
	keys, err := loadLocalTrustedPublicKeys(root)
	require.NoError(t, err)
	assert.Contains(t, keys, pubHex)
}
