package process

import (
	"os"
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestProcess_CommandLineAndParentNameBoundaries(t *testing.T) {
	t.Parallel()

	if got := ProcessCommandLine(0); got != "" {
		t.Fatalf("expected empty cmdline for pid 0, got %q", got)
	}
	if got := ProcessCommandLine(-42); got != "" {
		t.Fatalf("expected empty cmdline for negative pid, got %q", got)
	}
	if got := ProcessCommandLine(999999999); got != "" {
		t.Fatalf("expected empty cmdline for nonexistent pid, got %q", got)
	}
	if got := ProcessCommandLine(os.Getpid()); got == "" {
		t.Fatal("expected non-empty cmdline for current process")
	}

	if got := ParentProcessName(0); got != "" {
		t.Fatalf("expected empty parent name for pid 0, got %q", got)
	}
	if got := ParentProcessName(-1); got != "" {
		t.Fatalf("expected empty parent name for negative pid, got %q", got)
	}
	if got := ParentProcessName(999999999); got != "" {
		t.Fatalf("expected empty parent name for nonexistent pid, got %q", got)
	}
	if got := ParentProcessName(os.Getpid()); got == "" {
		t.Fatal("expected non-empty process name for current process")
	}
}

func TestProcess_IsParentZqkAndAncestorBoundaries(t *testing.T) {
	// Explicit env override returns true immediately.
	t.Setenv(zqkenv.IsParentZqk().Key, "1")
	if !IsParentZqk() {
		t.Fatal("expected IsParentZqk=true when env override is 1")
	}

	// Unset env exercises live ppid lookup path.
	t.Setenv(zqkenv.IsParentZqk().Key, "")
	t.Logf("IsParentZqk() live lookup = %v", IsParentZqk())

	if got := ParentPID(0); got != 0 {
		t.Fatalf("expected ParentPID(0)=0, got %d", got)
	}
	if got := ParentPID(-5); got != 0 {
		t.Fatalf("expected ParentPID(-5)=0, got %d", got)
	}
	if got := ParentPID(os.Getpid()); got <= 0 {
		t.Fatalf("expected positive ParentPID for current pid, got %d", got)
	}

	if IsAncestorPID(0, os.Getpid()) {
		t.Fatal("expected pid 0 not to be an ancestor")
	}
	if IsAncestorPID(os.Getpid(), 0) {
		t.Fatal("expected child pid 0 not to have ancestor")
	}
	if !IsAncestorPID(os.Getppid(), os.Getpid()) {
		t.Fatal("expected os.Getppid() to be an ancestor of os.Getpid()")
	}
}

func TestProcess_TokenizeAndProjectRootMatchEdges(t *testing.T) {
	t.Parallel()

	tokens := TokenizeCommandLine(`"/path/with spaces/zqk" --root='proj root' plain`)
	if len(tokens) != 3 {
		t.Fatalf("expected 3 tokens, got %d: %q", len(tokens), tokens)
	}
	if CmdLineBelongsToProjectRoot("", "daemon", "/tmp/proj") {
		t.Fatal("expected false for empty cmdline")
	}
	if CmdLineBelongsToProjectRoot("zqk daemon run", "daemon", "") {
		t.Fatal("expected false for empty projectRoot")
	}
	if CmdLineBelongsToProjectRoot("zqk daemon run --project-root /tmp/proj-other", "daemon", "/tmp/proj") {
		t.Fatal("expected false for sibling prefix /tmp/proj-other")
	}
	if CmdLineBelongsToProjectRoot("zqk other run --project-root /tmp/proj", "daemon", "/tmp/proj") {
		t.Fatal("expected false when requiredSubcmd does not match")
	}
	if !CmdLineBelongsToProjectRoot("zqk daemon run --project-root /tmp/proj", "daemon", "/tmp/proj") {
		t.Fatal("expected true for exact project root match")
	}
	if !CmdLineBelongsToProjectRoot("/tmp/proj/bin/zqk daemon run", "daemon", "/tmp/proj") {
		t.Fatal("expected true for executable path inside project root")
	}
}
