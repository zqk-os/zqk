package git

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCloneOptionsAndShallowAndError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	src := setupTestRepo(t)
	createTestCommit(t, src, "initial commit for clone variants")
	branch, err := NewFacade(src).CurrentBranch()
	if err != nil {
		t.Fatalf("CurrentBranch: %v", err)
	}

	destShallow := filepath.Join(t.TempDir(), "shallow")
	if err := CloneShallow(ctx, src, destShallow); err != nil {
		t.Fatalf("CloneShallow: %v", err)
	}

	destBranch := filepath.Join(t.TempDir(), "branch-quiet")
	if err := Clone(ctx, src, destBranch, CloneOptions{
		Depth:        1,
		Branch:       branch,
		SingleBranch: true,
		Quiet:        true,
	}); err != nil {
		t.Fatalf("Clone with Branch+Quiet: %v", err)
	}

	if _, err := CloneToFacade(ctx, "/nonexistent/zqk-git-clone-src", filepath.Join(t.TempDir(), "fail")); err == nil {
		t.Fatal("expected CloneToFacade error for nonexistent source")
	}
}

func TestFacadeHelpersAndGrepAndBehindProbes(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	if err := fileutil.WriteFile(filepath.Join(repo, "hello.txt"), []byte("zqk-marker-line\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	f := NewFacade(repo)
	if f.RepoPath() != repo {
		t.Fatalf("RepoPath = %q, want %q", f.RepoPath(), repo)
	}
	if _, err := f.AddAll(); err != nil {
		t.Fatalf("AddAll: %v", err)
	}
	if _, err := f.Commit("BLI-901 add hello marker"); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if out, err := f.LSFiles(); err != nil || !strings.Contains(string(out), "hello.txt") {
		t.Fatalf("LSFiles = %q, err=%v", string(out), err)
	}
	if _, err := f.StatusPorcelain(); err != nil {
		t.Fatalf("StatusPorcelain: %v", err)
	}
	if _, err := f.StatusIgnoredPorcelain(); err != nil {
		t.Fatalf("StatusIgnoredPorcelain: %v", err)
	}
	if _, err := f.Diff(); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if out, err := f.Show("--stat", "HEAD"); err != nil || !strings.Contains(string(out), "hello.txt") {
		t.Fatalf("Show = %q, err=%v", string(out), err)
	}
	if out, err := f.Grep("zqk-marker-line"); err != nil || !strings.Contains(string(out), "hello.txt") {
		t.Fatalf("Grep = %q, err=%v", string(out), err)
	}

	// No upstream/origin configured -> behind probes safely return 0.
	if n := f.CountBehindOriginMain(); n != 0 {
		t.Fatalf("CountBehindOriginMain = %d, want 0", n)
	}
	if n := f.CountBehindUpstream(); n != 0 {
		t.Fatalf("CountBehindUpstream = %d, want 0", n)
	}

	ctx := context.Background()
	// Empty patterns -> nil, nil.
	if hashes, err := f.FindCommitHashesByGrep(ctx, 0); err != nil || len(hashes) != 0 {
		t.Fatalf("FindCommitHashesByGrep(empty) = %v, %v", hashes, err)
	}
	// Default maxCount (<=0 -> 10) + matching pattern.
	hashes, err := f.FindCommitHashesByGrep(ctx, 0, "BLI-901", "   ")
	if err != nil || len(hashes) != 1 {
		t.Fatalf("FindCommitHashesByGrep(BLI-901) = %v, %v", hashes, err)
	}
	// Invalid repo -> error.
	if _, err := NewFacade(t.TempDir()).FindCommitHashesByGrep(ctx, 5, "BLI-901"); err == nil {
		t.Fatal("expected error from FindCommitHashesByGrep on non-git dir")
	}
	// CurrentBranch on non-git dir -> error.
	if _, err := NewFacade(t.TempDir()).CurrentBranch(); err == nil {
		t.Fatal("expected error from CurrentBranch on non-git dir")
	}

	lines := splitNonEmptyLines("  a \n\n  b\n  ")
	if len(lines) != 2 || lines[0] != "a" || lines[1] != "b" {
		t.Fatalf("splitNonEmptyLines = %v", lines)
	}
}

type failingGitStore struct {
	storage.NoopObjectStorage
	createErr error
	readErr   error
	updateErr error
}

func (s failingGitStore) Exists(context.Context, *pkgctx.SecurityContext, string) (bool, error) {
	return true, nil
}

func (s failingGitStore) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return s.createErr
}

func (s failingGitStore) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return map[string]any{objects.FieldKeyCommitHashes: []any{}}, nil
}

func (s failingGitStore) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	return s.updateErr
}

func TestCommitIntegration_ErrorAndTimeoutPaths(t *testing.T) {
	t.Parallel()

	sec := pkgctx.NewSecurityContext("acct", nil, nil)
	commit := &Commit{
		Hash:            "abcdef1234567890",
		ShortHash:       "abcdef1",
		Subject:         "BLI-1 fix",
		Date:            time.Now().UTC(),
		BacklogItemRefs: []string{"BLI-1"},
		FilesChanged:    []FileChange{{Path: "a.go", Status: "modified", LinesAdded: 1}},
	}

	cisErr := NewCommitIntegrationService(t.TempDir(), failingGitStore{createErr: errors.New("create boom"), readErr: errors.New("read boom"), updateErr: errors.New("update boom")}, sec)
	_ = cisErr.LinkCommitToWorkItems(context.Background(), commit)

	cisTimeout := NewCommitIntegrationService(t.TempDir(), failingGitStore{}, sec)
	cisTimeout.linkTimeout = time.Nanosecond
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cisTimeout.LinkCommitToWorkItems(ctx, commit); err == nil {
		t.Fatal("expected timeout/cancel error when context is already canceled")
	}
}

type countingNoopGitStore struct {
	storage.NoopObjectStorage
	calls atomic.Int64
}

func (s *countingNoopGitStore) Exists(context.Context, *pkgctx.SecurityContext, string) (bool, error) {
	s.calls.Add(1)
	return true, nil
}

func (s *countingNoopGitStore) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	s.calls.Add(1)
	return nil
}

func (s *countingNoopGitStore) Read(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
	s.calls.Add(1)
	return map[string]any{objects.FieldKeyCommitHashes: []any{}}, nil
}

func (s *countingNoopGitStore) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	s.calls.Add(1)
	return nil
}

// TestCommitIntegration_AlreadyCanceledContextDeterministic verifies that
// LinkCommitToWorkItems fails closed on every iteration when the context is
// already canceled (or the timeout is non-positive) without racing a fast noop
// store or spawning background linker goroutines.
// Not parallel so goroutine count assertions stay isolated from sibling tests.
func TestCommitIntegration_AlreadyCanceledContextDeterministic(t *testing.T) {
	sec := pkgctx.NewSecurityContext("acct", nil, nil)
	store := &countingNoopGitStore{}
	cis := NewCommitIntegrationService(t.TempDir(), store, sec)
	commit := &Commit{
		Hash:            "abcdef1234567890",
		ShortHash:       "abcdef1",
		Subject:         "BLI-1 fix",
		Date:            time.Now().UTC(),
		BacklogItemRefs: []string{"BLI-1"},
		FilesChanged:    []FileChange{{Path: "a.go", Status: "modified", LinesAdded: 1}},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	baseGoroutines := runtime.NumGoroutine()

	const iterations = 200
	for i := range iterations {
		if err := cis.LinkCommitToWorkItems(ctx, commit); err == nil {
			t.Fatalf("iteration %d: expected fail-closed error for already-canceled context, got nil", i)
		} else if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("iteration %d: expected timeout error message, got %v", i, err)
		}
	}

	// Non-positive timeout must also fail closed before spawning any goroutine.
	cisZero := NewCommitIntegrationService(t.TempDir(), store, sec)
	cisZero.linkTimeout = 0
	if err := cisZero.LinkCommitToWorkItems(context.Background(), commit); err == nil {
		t.Fatal("expected fail-closed error for zero linkTimeout, got nil")
	}

	// Synchronous helper must also respect an already-canceled context.
	if err := cis.linkCommitToWorkItemsSync(ctx, commit); !errors.Is(err, context.Canceled) {
		t.Fatalf("linkCommitToWorkItemsSync(canceled) = %v, want %v", err, context.Canceled)
	}

	if gotCalls := store.calls.Load(); gotCalls != 0 {
		t.Fatalf("expected 0 storage calls on fail-closed canceled paths, got %d", gotCalls)
	}

	stackBuf := make([]byte, 1<<20)
	stacks := string(stackBuf[:runtime.Stack(stackBuf, true)])
	if strings.Contains(stacks, "linkCommitToWorkItemsSync") {
		t.Fatalf("unexpected leaked linker goroutine still running:\n%s", stacks)
	}
	if delta := runtime.NumGoroutine() - baseGoroutines; delta > 4 {
		t.Fatalf("expected zero leaked goroutines across %d iterations, goroutine count grew by %d (base=%d)", iterations, delta, baseGoroutines)
	}
}
