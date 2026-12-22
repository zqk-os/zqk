package guard

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeOverrideToken(t *testing.T, path string, token SignedOverrideToken) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageExtraLoadOverrideToken(t *testing.T) {
	root := t.TempDir()

	explicit := filepath.Join(root, "explicit.json")
	writeOverrideToken(t, explicit, SignedOverrideToken{DisparityID: "DSP-explicit", ApprovedAt: "2026-12-20T00:00:00Z"})
	token, err := loadOverrideToken(root, " "+explicit+" ", "ATT-1")
	if err != nil || token == nil || token.DisparityID != "DSP-explicit" {
		t.Fatalf("explicit token = %+v, err %v", token, err)
	}

	writeOverrideToken(t, OverrideFilePath(root, "DSP-by-id"), SignedOverrideToken{DisparityID: "DSP-by-id"})
	token, err = loadOverrideToken(root, "DSP-by-id", "ATT-1")
	if err != nil || token == nil || token.DisparityID != "DSP-by-id" {
		t.Fatalf("token by disparity id = %+v, err %v", token, err)
	}

	if _, err := loadOverrideToken(root, filepath.Join(root, "missing.json"), "ATT-1"); err == nil {
		t.Fatal("missing override file succeeded")
	}
	invalid := filepath.Join(root, "invalid.json")
	if err := fileutil.WriteFile(invalid, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOverrideToken(root, invalid, "ATT-1"); err == nil {
		t.Fatal("invalid override JSON succeeded")
	}

	if _, err := loadOverrideToken(t.TempDir(), "", "ATT-1"); err == nil {
		t.Fatal("missing overrides directory succeeded")
	}

	dir := overridesDir(root)
	writeOverrideToken(t, filepath.Join(dir, "older.json"), SignedOverrideToken{
		DisparityID: "DSP-older",
		ApprovedAt:  "2026-12-01T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-match"},
	})
	writeOverrideToken(t, filepath.Join(dir, "newer.json"), SignedOverrideToken{
		DisparityID: "DSP-newer",
		ApprovedAt:  "2026-12-10T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-match"},
	})
	writeOverrideToken(t, filepath.Join(dir, "other.json"), SignedOverrideToken{
		DisparityID: "DSP-other",
		ApprovedAt:  "2026-12-19T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-other"},
	})
	if err := fileutil.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, "nested.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	token, err = loadOverrideToken(root, "", "ATT-match")
	if err != nil || token == nil || token.DisparityID != "DSP-newer" {
		t.Fatalf("discovered token = %+v, err %v", token, err)
	}
	token, err = loadOverrideToken(root, "  ", "ATT-none")
	if err != nil || token != nil {
		t.Fatalf("unmatched attestation token = %+v, err %v", token, err)
	}
}

func TestReleaseCoverageExtraProtectedTestEvidence(t *testing.T) {
	att := &Attestation{ID: "ATT-1"}
	if err := verifyProtectedTestEvidence(t.TempDir(), []string{"README.md"}, []string{"pkg/guard/**"}, att); err != nil {
		t.Fatalf("unprotected files error = %v", err)
	}
	matched, pattern := MatchProtectedPath("pkg/guard/attest.go", []string{"pkg/guard/**"})
	if !matched || pattern != "pkg/guard/**" {
		t.Fatalf("protected path match = %v, pattern %q", matched, pattern)
	}
	if err := verifyProtectedTestEvidence(t.TempDir(), []string{"pkg/guard/attest.go"}, []string{"pkg/guard/**"}, att); err != nil {
		t.Fatalf("protected path without required grant tests: %v", err)
	}
}

func TestAttestRecordLoadAndGitBoundaries(t *testing.T) {
	ctx := context.Background()
	if _, err := defaultTestCaseRunner(ctx, nil, t.TempDir(), "TC-1"); err == nil {
		t.Fatal("defaultTestCaseRunner with nil storage must fail")
	}
	if _, err := defaultTestCaseRunner(ctx, &stubAccountStorage{readErr: errors.New("read failed")}, t.TempDir(), "TC-1"); err == nil {
		t.Fatal("defaultTestCaseRunner with failing storage must fail")
	}

	root := t.TempDir()
	if _, err := RecordAttestation(ctx, nil, " ", RecordAttestationRequest{Files: []string{"a.go"}, Reason: "r"}); err == nil {
		t.Fatal("empty root must fail")
	}
	if _, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{Reason: "r"}); err == nil {
		t.Fatal("empty files must fail")
	}
	if _, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{Files: []string{"a.go"}}); err == nil {
		t.Fatal("empty reason must fail")
	}
	if _, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{Files: []string{"."}, Reason: "r"}); err == nil {
		t.Fatal("dot-only files must fail")
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "dir-file"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{Files: []string{"dir-file"}, Reason: "r"}); err == nil {
		t.Fatal("directory in files must fail hashing")
	}

	// Corrupt protected_paths.yaml fails closed during RecordAttestation.
	corruptRoot := t.TempDir()
	cfgPath := ProtectedPathsConfigPath(corruptRoot)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte(":::bad:["), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordAttestation(ctx, nil, corruptRoot, RecordAttestationRequest{Files: []string{"a.go"}, Reason: "r"}); err == nil {
		t.Fatal("corrupt protected_paths.yaml must fail RecordAttestation")
	}

	// Protected path with required tests: nil runner (uses defaultTestCaseRunner) and failing runner.
	grantRoot := t.TempDir()
	appKey, _ := setupExternalApprover(t, grantRoot, "ACC-APP", []string{"approver"})
	if err := fileutil.WriteFile(filepath.Join(grantRoot, "AGENTS.md"), []byte("rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IssueGrant(ctx, nil, grantRoot, IssueGrantRequest{
		Paths: []string{"AGENTS.md"}, AccountID: "ACC-DEV", SessionID: "S-1", OneTime: true, Reason: "r", Requires: []string{"TC-REQ-1"}, KeyPath: appKey,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordAttestation(ctx, nil, grantRoot, RecordAttestationRequest{
		Files: []string{"AGENTS.md"}, Reason: "r", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"},
	}); err == nil {
		t.Fatal("nil TestRunner with nil storage must fail closed")
	}
	if _, err := RecordAttestation(ctx, nil, grantRoot, RecordAttestationRequest{
		Files: []string{"AGENTS.md"}, Reason: "r", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"},
		TestRunner: func(context.Context, storage.ObjectStorageProvider, string, string) (TestEvidence, error) {
			return TestEvidence{}, errors.New("runner boom")
		},
	}); err == nil || !strings.Contains(err.Error(), "runner boom") {
		t.Fatalf("failing runner error = %v", err)
	}
}

func TestAttestLoadGitAndHelpers(t *testing.T) {
	ctx := context.Background()
	// LoadAttestation error boundaries.
	loadRoot := t.TempDir()
	if _, err := LoadAttestation(loadRoot, ""); err == nil {
		t.Fatal("missing latest_attestation must fail")
	}
	latestPath := filepath.Join(GuardDir(loadRoot), latestAttestFile)
	if err := fileutil.MkdirAll(filepath.Dir(latestPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(latestPath, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAttestation(loadRoot, ""); err == nil {
		t.Fatal("empty latest_attestation must fail")
	}
	if _, err := LoadAttestation(loadRoot, "ATT-MISSING"); err == nil {
		t.Fatal("missing explicit attestation must fail")
	}
	if err := fileutil.MkdirAll(attestationsDir(loadRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(attestationFilePath(loadRoot, "ATT-BAD"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAttestation(loadRoot, "ATT-BAD"); err == nil {
		t.Fatal("corrupt attestation JSON must fail")
	}

	if _, err := ResolveGitChangedFiles(ctx, loadRoot, false, ""); err == nil {
		t.Fatal("ResolveGitChangedFiles without staged or range must fail")
	}
	if _, err := ResolveGitChangedFiles(ctx, loadRoot, true, ""); err == nil {
		t.Fatal("ResolveGitChangedFiles outside git repo must fail")
	}
	if err := WritePreCommitAttestationResult(loadRoot, nil); err == nil {
		t.Fatal("WritePreCommitAttestationResult(nil) must fail")
	}
	if got := normalizeAndSortPaths([]string{"b.go, , ./a.go, ."}); len(got) != 2 || got[0] != "a.go" {
		t.Fatalf("normalizeAndSortPaths = %v", got)
	}
	if equalStringSlices([]string{"a"}, []string{"a", "b"}) || equalStringSlices([]string{"a"}, []string{"b"}) {
		t.Fatal("equalStringSlices should detect mismatches")
	}
}

func TestAttestDisparityAndVerifyProtectedEvidence(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	appKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	if err := fileutil.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IssueGrant(ctx, nil, root, IssueGrantRequest{
		Paths: []string{"AGENTS.md"}, AccountID: "ACC-DEV", SessionID: "S-1", OneTime: true, Reason: "r", Requires: []string{"TC-1"}, KeyPath: appKey,
	}); err != nil {
		t.Fatal(err)
	}

	// VerifyAttestation missing attestation & invalid root / git range.
	if _, err := VerifyAttestation(ctx, " ", VerifyAttestationRequest{}); err == nil {
		t.Fatal("empty root VerifyAttestation must fail")
	}
	if _, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{}); err == nil {
		t.Fatal("VerifyAttestation without files/staged/range must fail")
	}
	if res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{ActualFiles: []string{"a.go"}, WritePreCommit: true}); err == nil || res.Valid {
		t.Fatalf("missing attestation verify = %+v, err=%v", res, err)
	}

	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files: []string{"AGENTS.md", "a.go"}, Reason: "update", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"},
		TestRunner: func(_ context.Context, _ storage.ObjectStorageProvider, _, tcID string) (TestEvidence, error) {
			return TestEvidence{TestCaseID: tcID, Status: "passed", EvidenceHash: "abc"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Exact match with passing protected test evidence and WritePreCommit=true.
	res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "a.go"}, WritePreCommit: true,
	})
	if err != nil || !res.Valid {
		t.Fatalf("valid verify failed: %+v, err=%v", res, err)
	}
	// Tamper attestation on disk to remove passing test evidence -> verifyProtectedTestEvidence fails.
	attNoTests := *att
	attNoTests.TestResults = nil
	if err := saveAttestation(root, &attNoTests, false); err != nil {
		t.Fatal(err)
	}
	if res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "a.go"}, WritePreCommit: true,
	}); err == nil || res.Valid || !strings.Contains(err.Error(), "missing passing evidence") {
		t.Fatalf("expected missing passing evidence, got %+v err=%v", res, err)
	}
	// Invalid ProtectedPathsRef fails closed with WritePreCommit.
	if res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "a.go"}, ProtectedPathsRef: "bad-ref", WritePreCommit: true,
	}); err == nil || res.Valid {
		t.Fatalf("bad ProtectedPathsRef should fail: %+v err=%v", res, err)
	}
	// Disparity with missing declared file ("a.go" missing, "b.go" added).
	if res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "b.go"}, WritePreCommit: true,
	}); err == nil || len(res.MissingFiles) != 1 || len(res.UnattestedFiles) != 1 {
		t.Fatalf("expected missing+unattested disparity, got %+v err=%v", res, err)
	}
}

func TestAttestDisparityCreationAndApprovalErrors(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	appKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	if err := fileutil.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files: []string{"AGENTS.md", "a.go"}, Reason: "update", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// CreateDisparityRequest boundaries.
	if _, err := CreateDisparityRequest(ctx, " ", CreateDisparityInput{}); err == nil {
		t.Fatal("empty root CreateDisparityRequest must fail")
	}
	if _, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{AttestationID: "ATT-NOPE"}); err == nil {
		t.Fatal("missing attestation CreateDisparityRequest must fail")
	}
	if _, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{AttestationID: att.ID}); err == nil {
		t.Fatal("CreateDisparityRequest without ActualFiles or git mode must fail")
	}
	if _, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "a.go"}}); err == nil {
		t.Fatal("no disparity must fail")
	}
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{AttestationID: att.ID, ActualFiles: []string{"AGENTS.md", "b.go"}, Reason: "swap"})
	if err != nil || len(disp.MissingFiles) != 1 || disp.BeforeHashes["a.go"] == AbsentFileHash {
		t.Fatalf("disparity = %+v, err=%v", disp, err)
	}
	if _, err := LoadDisparityRequest(root, "DSP-NOPE"); err == nil {
		t.Fatal("missing disparity must fail")
	}
	if err := fileutil.WriteFile(DisparityFilePath(root, "DSP-BAD"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDisparityRequest(root, "DSP-BAD"); err == nil {
		t.Fatal("corrupt disparity JSON must fail")
	}
	if _, err := ApproveDisparity(ctx, nil, root, disp.ID, filepath.Join(t.TempDir(), "missing.priv")); err == nil {
		t.Fatal("ApproveDisparity with bad key must fail")
	}
	if _, err := ApproveDisparity(ctx, nil, root, "DSP-NOPE", appKey); err == nil {
		t.Fatal("ApproveDisparity for missing disparity must fail")
	}
}

func resignOverrideToken(t *testing.T, keyPath string, tok *SignedOverrideToken) {
	t.Helper()
	priv, _, err := LoadPrivateKeyStrict(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := tok.signableBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := SignPayload(priv, raw)
	if err != nil {
		t.Fatal(err)
	}
	tok.Signature = sig
}

func TestVerifyAndApplyOverrideMismatchBoundaries(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	appKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	if err := fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files: []string{"a.go"}, Reason: "init", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{
		AttestationID: att.ID, ActualFiles: []string{"a.go", "b.go"}, Reason: "add b", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseTok, err := ApproveDisparity(ctx, nil, root, disp.ID, appKey)
	if err != nil {
		t.Fatal(err)
	}

	mutators := []struct {
		name   string
		mutate func(*SignedOverrideToken)
		want   string
	}{
		{"invalid_expiry", func(tok *SignedOverrideToken) { tok.Disparity.ExpiresAt = "not-a-time" }, "invalid expiry"},
		{"missing_nonce", func(tok *SignedOverrideToken) { tok.Disparity.Nonce = " " }, "missing nonce"},
		{"attestation_id", func(tok *SignedOverrideToken) { tok.Disparity.AttestationID = "ATT-OTHER" }, "attestation_id mismatch"},
		{"journal_head", func(tok *SignedOverrideToken) { tok.Disparity.JournalHead = "deadbeef" }, "journal_head mismatch"},
		{"requester", func(tok *SignedOverrideToken) { tok.Disparity.Requester.AccountID = "ACC-OTHER" }, "requester identity mismatch"},
		{"declared_files", func(tok *SignedOverrideToken) { tok.Disparity.DeclaredFiles = []string{"other.go"} }, "declared_files mismatch"},
		{"actual_files", func(tok *SignedOverrideToken) { tok.Disparity.ActualFiles = []string{"a.go"} }, "actual_files mismatch"},
		{"before_hash", func(tok *SignedOverrideToken) { tok.Disparity.BeforeHashes = map[string]string{"a.go": "wrong"} }, "before_hash mismatch"},
	}
	for _, tc := range mutators {
		tok := *baseTok
		tok.Disparity = baseTok.Disparity
		tc.mutate(&tok)
		resignOverrideToken(t, appKey, &tok)
		err := verifyAndApplyOverride(ctx, root, att, &tok, []string{"a.go", "b.go"}, "", now)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want substring %q", tc.name, err, tc.want)
		}
	}

	// VerifyAttestation rejected override with WritePreCommit=true.
	badTok := *baseTok
	badTok.Disparity.JournalHead = "stale"
	resignOverrideToken(t, appKey, &badTok)
	badTokPath := filepath.Join(root, "bad-override.json")
	writeOverrideToken(t, badTokPath, badTok)
	if res, err := VerifyAttestation(ctx, root, VerifyAttestationRequest{
		AttestationID: att.ID, ActualFiles: []string{"a.go", "b.go"}, OverridePath: badTokPath, WritePreCommit: true, Now: now,
	}); err == nil || res.Valid {
		t.Fatalf("rejected override should fail: %+v err=%v", res, err)
	}
}

func TestVerifyOverrideNoncesAndFailClosed(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	appKey, _ := setupExternalApprover(t, root, "ACC-APP", []string{"approver"})
	if err := fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	att, err := RecordAttestation(ctx, nil, root, RecordAttestationRequest{
		Files: []string{"a.go"}, Reason: "init", Identity: IdentityRecord{AccountID: "ACC-DEV", SessionID: "S-1"}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	disp, err := CreateDisparityRequest(ctx, root, CreateDisparityInput{
		AttestationID: att.ID, ActualFiles: []string{"a.go", "b.go"}, Reason: "add b", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseTok, err := ApproveDisparity(ctx, nil, root, disp.ID, appKey)
	if err != nil {
		t.Fatal(err)
	}

	// Nonce persistence edge cases: second nonce append, corrupt file, and directory path.
	if err := markNonceSpent(root, "nonce-1", "DSP-1"); err != nil {
		t.Fatal(err)
	}
	if err := markNonceSpent(root, "nonce-2", "DSP-2"); err != nil {
		t.Fatal(err)
	}
	if spent, err := isNonceSpent(root, "nonce-2"); err != nil || !spent {
		t.Fatalf("nonce-2 spent = %v, err=%v", spent, err)
	}
	if err := fileutil.WriteFile(spentNoncesPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := isNonceSpent(root, "nonce-1"); err == nil {
		t.Fatal("corrupt spent_nonces.json must fail isNonceSpent")
	}
	if err := markNonceSpent(root, "nonce-3", "DSP-3"); err == nil {
		t.Fatal("corrupt spent_nonces.json must fail markNonceSpent")
	}
	if err := verifyAndApplyOverride(ctx, root, att, baseTok, []string{"a.go", "b.go"}, "", now); err == nil {
		t.Fatal("corrupt spent_nonces.json must fail override")
	}
	dirNonceRoot := t.TempDir()
	if err := fileutil.MkdirAll(spentNoncesPath(dirNonceRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := isNonceSpent(dirNonceRoot, "n"); err == nil {
		t.Fatal("dir at spent_nonces.json must fail isNonceSpent")
	}
	if err := markNonceSpent(dirNonceRoot, "n", "DSP-1"); err == nil {
		t.Fatal("dir at spent_nonces.json must fail markNonceSpent")
	}

	// Missing trusted keys fails override; nil FileHashes on attestation initialized during apply.
	if err := verifyAndApplyOverride(ctx, t.TempDir(), att, baseTok, []string{"a.go", "b.go"}, "", now); err == nil {
		t.Fatal("missing trusted keys must fail override")
	}
	if err := fileutil.Remove(spentNoncesPath(root)); err != nil {
		t.Fatal(err)
	}
	attNilHashes := *att
	attNilHashes.FileHashes = nil
	if err := verifyAndApplyOverride(ctx, root, &attNilHashes, baseTok, []string{"a.go", "b.go"}, "", now); err != nil {
		t.Fatalf("apply valid override with nil FileHashes failed: %v", err)
	}
}
