package git

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runGitChecked(t *testing.T, repoDir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestCommitAnalyzer_DefaultsNilContextAndStatParsing(t *testing.T) {
	t.Parallel()

	var nilAnalyzer *CommitAnalyzer
	if got := nilAnalyzer.effectiveTimeout(); got != defaultCommitTimeout {
		t.Fatalf("nil effectiveTimeout = %v, want %v", got, defaultCommitTimeout)
	}
	if got := nilAnalyzer.effectiveMaxWorkers(); got != defaultCommitMaxWorkers {
		t.Fatalf("nil effectiveMaxWorkers = %d, want %d", got, defaultCommitMaxWorkers)
	}

	zeroAnalyzer := &CommitAnalyzer{}
	if got := zeroAnalyzer.effectiveTimeout(); got != defaultCommitTimeout {
		t.Fatalf("zero effectiveTimeout = %v, want %v", got, defaultCommitTimeout)
	}
	if got := zeroAnalyzer.effectiveMaxWorkers(); got != defaultCommitMaxWorkers {
		t.Fatalf("zero effectiveMaxWorkers = %d, want %d", got, defaultCommitMaxWorkers)
	}

	var nilCtx context.Context
	if got := normalizeAnalyzerContext(nilCtx); got == nil {
		t.Fatal("normalizeAnalyzerContext(nil) returned nil")
	}

	statCases := []struct {
		input       string
		wantAdded   int
		wantRemoved int
	}{
		{input: "not-a-number", wantAdded: 0, wantRemoved: 0},
		{input: "0", wantAdded: 0, wantRemoved: 0},
		{input: "10 +6 -4", wantAdded: 6, wantRemoved: 4},
		{input: "10 + -", wantAdded: 0, wantRemoved: 0},
		{input: "5 +5", wantAdded: 5, wantRemoved: 0},
		{input: "5 +", wantAdded: 0, wantRemoved: 0},
		{input: "3 -3", wantAdded: 0, wantRemoved: 3},
		{input: "3 -", wantAdded: 0, wantRemoved: 0},
	}
	for _, tc := range statCases {
		gotA, gotR := parseGitStatCounts(tc.input)
		if gotA != tc.wantAdded || gotR != tc.wantRemoved {
			t.Errorf("parseGitStatCounts(%q) = (%d, %d), want (%d, %d)", tc.input, gotA, gotR, tc.wantAdded, tc.wantRemoved)
		}
	}

	retryCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "deadline", err: context.DeadlineExceeded, want: true},
		{name: "canceled", err: context.Canceled, want: true},
		{name: "timeout_msg", err: errors.New("operation timeout reached"), want: true},
		{name: "network_msg", err: errors.New("temporary network glitch"), want: true},
		{name: "connection_msg", err: errors.New("connection reset by peer"), want: true},
		{name: "lock_msg", err: errors.New("index.lock already exists"), want: true},
		{name: "permission_msg", err: errors.New("permission denied opening pack"), want: true},
		{name: "fatal_non_retryable", err: errors.New("fatal: ambiguous argument"), want: false},
	}
	for _, tc := range retryCases {
		if got := isRetryableGitError(tc.err); got != tc.want {
			t.Errorf("isRetryableGitError(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCommitAnalyzer_BodyBinaryFileStatusesAndFallback(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()

	// Commit 1: add text file + binary file, with subject and body.
	if err := fileutil.WriteFile(filepath.Join(repo, "alpha.txt"), []byte("line1\nline2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write alpha.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repo, "keep.txt"), []byte("keep-a\nkeep-b\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write keep.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repo, "blob.bin"), []byte{0x00, 0x01, 0x02, 0x03, 0x00, 0xff}, paths.FilePerm644); err != nil {
		t.Fatalf("write blob.bin: %v", err)
	}
	runGitChecked(t, repo, "add", "alpha.txt", "keep.txt", "blob.bin")
	runGitChecked(t, repo, "commit", "-m", "Add initial files for BLI-101", "-m", "Detailed commit body referencing REQ-202 and MIL-303.")
	firstHash := runGitChecked(t, repo, "rev-parse", "HEAD")

	analyzer := NewCommitAnalyzer(repo)
	firstCommit, err := analyzer.AnalyzeCommit(ctx, firstHash)
	if err != nil {
		t.Fatalf("AnalyzeCommit(first): %v", err)
	}
	if firstCommit.Body == "" || !strings.Contains(firstCommit.Message, "Detailed commit body") {
		t.Fatalf("expected commit body to be parsed, got body=%q message=%q", firstCommit.Body, firstCommit.Message)
	}
	if len(firstCommit.FilesChanged) == 0 {
		t.Fatal("expected text files in FilesChanged while binary file is skipped")
	}
	for _, fc := range firstCommit.FilesChanged {
		if fc.Path == "blob.bin" {
			t.Fatalf("expected binary file blob.bin to be skipped from text diff stats")
		}
	}

	// Commit 2: modify alpha.txt, delete keep.txt, rename blob.bin -> moved.bin.
	if err := fileutil.WriteFile(filepath.Join(repo, "alpha.txt"), []byte("line1\nline2-edited\nline3\n"), paths.FilePerm644); err != nil {
		t.Fatalf("modify alpha.txt: %v", err)
	}
	if err := fileutil.RemoveFile(filepath.Join(repo, "keep.txt")); err != nil {
		t.Fatalf("remove keep.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repo, "rename_src.txt"), []byte("rename payload line 1\nrename payload line 2\nrename payload line 3\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write rename_src.txt: %v", err)
	}
	runGitChecked(t, repo, "add", "-A")
	runGitChecked(t, repo, "commit", "-m", "Modify alpha and delete keep")
	secondHash := runGitChecked(t, repo, "rev-parse", "HEAD")

	secondCommit, err := analyzer.AnalyzeCommit(ctx, secondHash)
	if err != nil {
		t.Fatalf("AnalyzeCommit(second): %v", err)
	}
	if secondCommit.FilesModified < 1 || secondCommit.FilesRemoved < 1 {
		t.Fatalf("expected modified>=1 and removed>=1, got modified=%d removed=%d", secondCommit.FilesModified, secondCommit.FilesRemoved)
	}

	// Commit 3: rename rename_src.txt -> rename_dst.txt to exercise diff-tree R100 default branch.
	runGitChecked(t, repo, "mv", "rename_src.txt", "rename_dst.txt")
	runGitChecked(t, repo, "commit", "-m", "Rename file")
	renameHash := runGitChecked(t, repo, "rev-parse", "HEAD")
	renameCommit := &Commit{}
	renameStatus := analyzer.resolveCommitFileStatus(ctx, renameHash, "rename_src.txt", 0, 0, renameCommit)
	if renameStatus == "" {
		t.Fatal("expected non-empty fallback status for renamed file")
	}

	// Fallback status guessing when git diff-tree fails (non-git directory).
	nonGitAnalyzer := NewCommitAnalyzer(t.TempDir())
	fallbackCommit := &Commit{}
	if st := nonGitAnalyzer.resolveCommitFileStatus(ctx, "HEAD", "a.go", 5, 0, fallbackCommit); st != "added" || fallbackCommit.FilesAdded != 1 {
		t.Fatalf("fallback added = (%q, %d), want (added, 1)", st, fallbackCommit.FilesAdded)
	}
	if st := nonGitAnalyzer.resolveCommitFileStatus(ctx, "HEAD", "d.go", 0, 4, fallbackCommit); st != "deleted" || fallbackCommit.FilesRemoved != 1 {
		t.Fatalf("fallback deleted = (%q, %d), want (deleted, 1)", st, fallbackCommit.FilesRemoved)
	}
	if st := nonGitAnalyzer.resolveCommitFileStatus(ctx, "HEAD", "m.go", 2, 2, fallbackCommit); st != "modified" || fallbackCommit.FilesModified != 1 {
		t.Fatalf("fallback modified = (%q, %d), want (modified, 1)", st, fallbackCommit.FilesModified)
	}

	// Empty range and invalid range boundaries.
	emptyCommits, err := analyzer.AnalyzeRange(ctx, "HEAD..HEAD")
	if err != nil || len(emptyCommits) != 0 {
		t.Fatalf("AnalyzeRange(HEAD..HEAD) = (%d commits, %v), want (0, nil)", len(emptyCommits), err)
	}
	if _, err := analyzer.AnalyzeRange(ctx, "does-not-exist..HEAD"); err == nil {
		t.Fatal("expected error for invalid range spec")
	}

	// Direct getFileChanges error path.
	if err := analyzer.getFileChanges(ctx, "0000000000000000000000000000000000000000", &Commit{}); err == nil {
		t.Fatal("expected error from getFileChanges on unknown commit hash")
	}
}

func TestCommitAnalyzer_RetryBackoffCancellationAndWorkerErrors(t *testing.T) {
	t.Parallel()

	// Nonexistent directory whose name contains "lock" triggers a retryable error
	// from exec.CommandContext chdir on both Linux and Darwin without sleeping.
	retryableDir := filepath.Join(t.TempDir(), "missing-lock-repo")
	retryAnalyzer := NewCommitAnalyzer(retryableDir)

	cfg := &RetryConfig{
		MaxAttempts:   3,
		InitialDelay:  1 * time.Millisecond,
		MaxDelay:      2 * time.Millisecond,
		BackoffFactor: 3.0,
	}
	_, err := retryAnalyzer.analyzeCommitWithRetry(context.Background(), "HEAD", cfg)
	if err == nil || !strings.Contains(err.Error(), "failed to analyze commit after 3 attempts") {
		t.Fatalf("analyzeCommitWithRetry exhausted = %v, want 3-attempt failure", err)
	}

	// Context cancellation during retry timer wait.
	waitCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	longWaitCfg := &RetryConfig{
		MaxAttempts:   3,
		InitialDelay:  2 * time.Second,
		MaxDelay:      5 * time.Second,
		BackoffFactor: 2.0,
	}
	_, err = retryAnalyzer.analyzeCommitWithRetry(waitCtx, "HEAD", longWaitCfg)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("analyzeCommitWithRetry canceled during timer = %v, want DeadlineExceeded", err)
	}

	// Direct analyzeCommitOnce invalid ref & canceled context branches.
	if _, err := retryAnalyzer.analyzeCommitOnce(context.Background(), "-invalid-flag"); err == nil {
		t.Fatal("expected error from analyzeCommitOnce on leading-dash ref")
	}
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := retryAnalyzer.analyzeCommitOnce(canceledCtx, "HEAD"); err == nil {
		t.Fatal("expected error from analyzeCommitOnce on canceled context")
	}

	// AnalyzeCommits error aggregation for unknown commit hash.
	repo := setupTestRepo(t)
	createTestCommit(t, repo, "valid base commit")
	validAnalyzer := NewCommitAnalyzer(repo)
	if _, err := validAnalyzer.AnalyzeCommits(context.Background(), []string{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"}); err == nil {
		t.Fatal("expected AnalyzeCommits to return error for unknown commit hash")
	}
}

func TestFacade_OriginURLAndErrorBoundariesAndPlumbingErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir, f := initTempGitRepo(t)

	const wantOrigin = "https://example.invalid/zqk/repo.git"
	runGitChecked(t, repoDir, "remote", "add", "origin", wantOrigin)
	gotOrigin, err := f.OriginURL()
	if err != nil || gotOrigin != wantOrigin {
		t.Fatalf("OriginURL() = (%q, %v), want (%q, nil)", gotOrigin, err, wantOrigin)
	}

	// Plumbing / Facade error branches on nonexistent refs, remotes, and non-git dir.
	nonGit := NewFacade(t.TempDir())
	if err := nonGit.AddToIndex(ctx, "", "missing.txt"); err == nil {
		t.Fatal("expected AddToIndex error on non-git dir")
	}
	if _, err := nonGit.WriteTree(ctx, ""); err == nil {
		t.Fatal("expected WriteTree error on non-git dir")
	}
	if err := f.UpdateRef(ctx, "refs/zqk/bad", "1111111111111111111111111111111111111111"); err == nil {
		t.Fatal("expected UpdateRef error for nonexistent commit hash")
	}
	if err := f.PushRefSpec(ctx, "nonexistent-remote", "HEAD:refs/heads/nope"); err == nil {
		t.Fatal("expected PushRefSpec error for nonexistent remote")
	}
	if _, err := nonGit.ForEachRef(ctx, "%(refname)", "refs/"); err == nil {
		t.Fatal("expected ForEachRef error on non-git dir")
	}

	// NewPlumbingEngine error path when RepoRoot is empty.
	if _, err := NewPlumbingEngine(PlumbingOptions{RepoRoot: ""}); err == nil {
		t.Fatal("expected NewPlumbingEngine error for empty RepoRoot")
	}
}

type scriptedGitStore struct {
	storage.NoopObjectStorage
	existsVal   bool
	existsErr   error
	createErr   error
	readObj     map[string]any
	readErr     error
	updateErrAt int
	updateCalls int
	blockCh     <-chan struct{}
}

func (s *scriptedGitStore) Exists(ctx context.Context, _ *pkgctx.SecurityContext, _ string) (bool, error) {
	if s.blockCh != nil {
		select {
		case <-s.blockCh:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return s.existsVal, s.existsErr
}

func (s *scriptedGitStore) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return s.createErr
}

func (s *scriptedGitStore) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if s.readObj != nil {
		return s.readObj, nil
	}
	return map[string]any{}, nil
}

func (s *scriptedGitStore) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	s.updateCalls++
	if s.updateErrAt > 0 && s.updateCalls == s.updateErrAt {
		return errors.New("scripted update failure")
	}
	return nil
}

func TestCommitIntegration_StorageErrorMergeDedupeAndInflightTimeout(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sec := pkgctx.NewSecurityContext("acct", nil, nil)
	commit := &Commit{
		Hash:            "1234567890abcdef1234567890abcdef12345678",
		ShortHash:       "1234567",
		Author:          "Test Author",
		AuthorEmail:     "test@zqk.dev",
		Subject:         "BLI-42 update",
		Date:            time.Now().UTC(),
		BacklogItemRefs: []string{"BLI-42"},
		FilesChanged:    []FileChange{{Path: "pkg/git/file.go", Status: "modified", LinesAdded: 3, LinesRemoved: 1}},
	}

	// 1. Exists error.
	cisExistsErr := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{existsErr: errors.New("exists boom")}, sec)
	cisExistsErr.SetLogger(logging.NewEventLogger(pkgctx.NewSystemContext()))
	if err := cisExistsErr.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("Exists error path = %v, want exists error", err)
	}

	// 2. Exists=false, Create error.
	cisCreateErr := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{existsVal: false, createErr: errors.New("create boom")}, sec)
	if err := cisCreateErr.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "create code reference") {
		t.Fatalf("Create error path = %v, want create error", err)
	}

	// 3. Exists=false, Create succeeds, promote Update fails.
	cisPromoteErr := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{existsVal: false, updateErrAt: 1}, sec)
	if err := cisPromoteErr.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "promote code reference") {
		t.Fatalf("Promote error path = %v, want promote error", err)
	}

	// 4. Exists=true, existing lacks ref keys (exercises else-if in mergeCodeReferenceUpdates), Update fails.
	cisUpdateRefErr := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{
		existsVal:   true,
		readObj:     map[string]any{},
		updateErrAt: 1,
	}, sec)
	if err := cisUpdateRefErr.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "failed to update code reference") {
		t.Fatalf("Existing ref Update error path = %v, want update code reference error", err)
	}

	// 5. Code reference succeeds (Update #1), work item Update fails (Update #2) with deduped existing commit hash.
	cisWorkItemUpdateErr := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{
		existsVal: true,
		readObj: map[string]any{
			objects.FieldKeyCommitHashes: []any{commit.Hash},
		},
		updateErrAt: 2,
	}, sec)
	if err := cisWorkItemUpdateErr.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "failed to update work items") {
		t.Fatalf("WorkItem Update error path = %v, want update work items error", err)
	}

	// 6. Mid-flight timeout while storage.Exists blocks -> exercises timeoutCtx.Done() select branch.
	blockCh := make(chan struct{})
	defer close(blockCh)
	cisBlock := NewCommitIntegrationService(t.TempDir(), &scriptedGitStore{blockCh: blockCh}, sec)
	cisBlock.linkTimeout = 15 * time.Millisecond
	if err := cisBlock.LinkCommitToWorkItems(ctx, commit); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Mid-flight timeout path = %v, want timeout error", err)
	}
}
