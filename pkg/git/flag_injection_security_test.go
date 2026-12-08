package git

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestClone_RejectsFlagInjectionAndBlankArgs(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		cloneURL string
		destDir  string
		opts     []CloneOptions
		wantSub  string
	}{
		{
			name:     "leading-dash cloneURL upload-pack",
			cloneURL: "--upload-pack=touch /tmp/pwn",
			destDir:  t.TempDir(),
			wantSub:  "must not start with '-'",
		},
		{
			name:     "leading-dash destDir",
			cloneURL: "https://example.com/repo.git",
			destDir:  "-evil-dir",
			wantSub:  "must not start with '-'",
		},
		{
			name:     "leading-dash branch",
			cloneURL: "https://example.com/repo.git",
			destDir:  t.TempDir(),
			opts:     []CloneOptions{{Branch: "--config=core.sshCommand=id"}},
			wantSub:  "must not start with '-'",
		},
		{
			name:     "blank cloneURL",
			cloneURL: "   ",
			destDir:  t.TempDir(),
			wantSub:  "cloneURL",
		},
		{
			name:     "blank destDir",
			cloneURL: "https://example.com/repo.git",
			destDir:  "",
			wantSub:  "destDir",
		},
		{
			name:     "NUL byte in cloneURL",
			cloneURL: "https://example.com/repo\x00.git",
			destDir:  t.TempDir(),
			wantSub:  "NUL",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Clone(ctx, tc.cloneURL, tc.destDir, tc.opts...)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
			}
		})
	}
}

func TestFacade_RejectsFlagInjectionOnRefsRemotesAndBranches(t *testing.T) {
	ctx := context.Background()
	f := NewFacade(t.TempDir())

	if _, err := f.CreateBranch("--orphan"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected CreateBranch flag-injection rejection, got %v", err)
	}
	if _, err := f.CheckoutBranch("--detach"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected CheckoutBranch flag-injection rejection, got %v", err)
	}
	if err := f.UpdateRef(ctx, "--stdin", "HEAD"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected UpdateRef ref flag-injection rejection, got %v", err)
	}
	if err := f.UpdateRef(ctx, "refs/heads/main", "--delete"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected UpdateRef commitHash flag-injection rejection, got %v", err)
	}
	if _, err := f.RevParseVerify(ctx, "--git-dir"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected RevParseVerify flag-injection rejection, got %v", err)
	}
	var buf bytes.Buffer
	if err := f.Archive(ctx, "--exec=id", "docs", &buf); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Archive --exec flag-injection rejection, got %v", err)
	}
	if err := f.PushRefSpec(ctx, "--receive-pack=id", "HEAD:refs/heads/main"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected PushRefSpec remote flag-injection rejection, got %v", err)
	}
	if err := f.PushRefSpec(ctx, "origin", "--force"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected PushRefSpec refSpec flag-injection rejection, got %v", err)
	}
	if err := f.FetchRefSpec(ctx, "--upload-pack=id", "refs/heads/main"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected FetchRefSpec remote flag-injection rejection, got %v", err)
	}
	if err := f.FetchRefSpec(ctx, "origin", "--all"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected FetchRefSpec refSpec flag-injection rejection, got %v", err)
	}
}
