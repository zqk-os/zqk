package gitplumbing

import (
	"context"
	"strings"
	"testing"
)

func TestPlumbingEngine_RejectsGitFlagInjection(t *testing.T) {
	ctx := context.Background()
	eng, err := NewPlumbingEngine(PlumbingOptions{
		RepoRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewPlumbingEngine: %v", err)
	}

	if _, err := eng.Snapshot(ctx, "--exec=id", "msg"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Snapshot flag-injection rejection, got %v", err)
	}
	if err := eng.Restore(ctx, "--exec=id", t.TempDir()); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Restore flag-injection rejection, got %v", err)
	}
	if err := eng.Push(ctx, "--receive-pack=id", "refs/zqk/*:refs/zqk/*"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Push remote flag-injection rejection, got %v", err)
	}
	if err := eng.Push(ctx, "origin", "--force"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Push refSpec flag-injection rejection, got %v", err)
	}
	if err := eng.Fetch(ctx, "--upload-pack=id", "refs/zqk/*:refs/zqk/*"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Fetch remote flag-injection rejection, got %v", err)
	}
	if err := eng.Fetch(ctx, "origin", "--all"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected Fetch refSpec flag-injection rejection, got %v", err)
	}
}

func TestBranchHygieneEngine_RejectsGitFlagInjection(t *testing.T) {
	ctx := context.Background()
	eng, err := NewBranchHygieneEngine(t.TempDir(), "origin", "main")
	if err != nil {
		t.Fatalf("NewBranchHygieneEngine: %v", err)
	}

	if _, err := eng.EvaluateConvergence(ctx, "--all"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected EvaluateConvergence flag-injection rejection, got %v", err)
	}
	if _, err := eng.EvaluateConvergence(ctx, "   "); err == nil {
		t.Fatal("expected EvaluateConvergence blank branch rejection, got nil")
	}
}
