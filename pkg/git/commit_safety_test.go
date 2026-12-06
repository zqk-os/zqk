package git

import (
	"context"
	"testing"
)

func TestCommitAnalyzerRejectsFlagInjectionAndInvalidArgs(t *testing.T) {
	ca := NewCommitAnalyzer(t.TempDir())

	badRefs := []string{
		"",
		"   ",
		"--output=/tmp/pwned",
		"-n1",
		"HEAD --all",
		"HEAD\n--stat",
	}
	for _, ref := range badRefs {
		if _, err := ca.AnalyzeCommit(context.Background(), ref); err == nil {
			t.Fatalf("AnalyzeCommit(%q) expected error, got nil", ref)
		}
		if _, err := ca.AnalyzeRange(context.Background(), ref); err == nil {
			t.Fatalf("AnalyzeRange(%q) expected error, got nil", ref)
		}
	}

	if _, err := ca.AnalyzeRecent(context.Background(), 0); err == nil {
		t.Fatalf("AnalyzeRecent(0) expected error, got nil")
	}
	if _, err := ca.AnalyzeRecent(context.Background(), -3); err == nil {
		t.Fatalf("AnalyzeRecent(-3) expected error, got nil")
	}
}

func TestCommitAnalyzerNilReceiverAndNilConfigDefaults(t *testing.T) {
	var nilAnalyzer *CommitAnalyzer
	if _, err := nilAnalyzer.AnalyzeCommit(context.Background(), "HEAD"); err == nil {
		t.Fatalf("expected error on nil AnalyzeCommit")
	}
	if _, err := nilAnalyzer.AnalyzeCommits(context.Background(), []string{"HEAD"}); err == nil {
		t.Fatalf("expected error on nil AnalyzeCommits")
	}
	if _, err := nilAnalyzer.AnalyzeRange(context.Background(), "HEAD~1..HEAD"); err == nil {
		t.Fatalf("expected error on nil AnalyzeRange")
	}
	if _, err := nilAnalyzer.AnalyzeRecent(context.Background(), 1); err == nil {
		t.Fatalf("expected error on nil AnalyzeRecent")
	}

	ca := NewCommitAnalyzerWithConfig(t.TempDir(), nil)
	if ca.defaultTimeout != defaultCommitTimeout {
		t.Fatalf("expected default timeout %v, got %v", defaultCommitTimeout, ca.defaultTimeout)
	}
	if ca.maxWorkers != defaultCommitMaxWorkers {
		t.Fatalf("expected default maxWorkers %d, got %d", defaultCommitMaxWorkers, ca.maxWorkers)
	}
}
