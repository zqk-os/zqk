package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestIsMutatingOperation_GlobalFlagsCannotBypass(t *testing.T) {
	tests := []struct {
		name    string
		cmdName string
		args    []string
		want    bool
	}{
		{"git -C commit", "git", []string{"-C", "/tmp/repo", "commit", "-m", "msg"}, true},
		{"git -c commit", "git", []string{"-c", "user.name=x", "commit", "-m", "msg"}, true},
		{"git --no-pager commit", "git", []string{"--no-pager", "commit", "-m", "msg"}, true},
		{"git --git-dir= commit", "git", []string{"--git-dir=/tmp/.git", "commit", "-m", "msg"}, true},
		{"git -C status", "git", []string{"-C", "/tmp/repo", "status"}, false},
		{"git -- commit", "git", []string{"--", "commit"}, false},
		{"gh -R pr create", "gh", []string{"-R", "owner/repo", "pr", "create", "--title", "t"}, true},
		{"gh --repo= pr create", "gh", []string{"--repo=owner/repo", "pr", "create"}, true},
		{"gh -R pr list", "gh", []string{"-R", "owner/repo", "pr", "list"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isMutatingOperation(tt.cmdName, tt.args); got != tt.want {
				t.Fatalf("isMutatingOperation(%q, %v) = %v, want %v", tt.cmdName, tt.args, got, tt.want)
			}
		})
	}
}

func TestHasBreakGlassOverride_CountsRunesNotBytes(t *testing.T) {
	// 10 four-byte emoji runes = 40 bytes, but only 10 characters (< 30 rune minimum).
	shortMultiByte := strings.Repeat("🔥", 10)
	bypassKey := zqkenv.ZqkShimBypassTraceability().Name()
	reasonKey := zqkenv.BreakGlassReason().Name()

	getenv := func(k string) string {
		switch k {
		case bypassKey:
			return "1"
		case reasonKey:
			return shortMultiByte
		default:
			return ""
		}
	}

	if ok, _ := hasBreakGlassOverride(getenv); ok {
		t.Fatalf("expected 10-rune multi-byte reason to be rejected")
	}
	err := validateCommitTraceabilityWithEnv("/nonexistent", getenv)
	if err == nil || !strings.Contains(err.Error(), "10 chars") {
		t.Fatalf("expected error reporting 10 chars, got: %v", err)
	}
}

func TestFindRealBinary_RejectsTraversalAndEmptyPathSegment(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../git", "sub/git", `sub\git`} {
		if got := findRealBinary(bad); got != "" {
			t.Fatalf("findRealBinary(%q) = %q, want empty", bad, got)
		}
	}

	// Empty PATH segment must not resolve executable from current working directory.
	cwd := t.TempDir()
	decoy := filepath.Join(cwd, "decoybin")
	if err := fileutil.WriteFile(decoy, []byte("#!/bin/sh\necho hijacked\n"), paths.DirPerm755); err != nil {
		t.Fatalf("WriteFile decoy: %v", err)
	}
	t.Chdir(cwd)
	t.Setenv(zqkenv.OSPath().Name(), "::")

	if got := findRealBinary("decoybin"); got != "" {
		t.Fatalf("findRealBinary resolved CWD binary via empty PATH segment: %q", got)
	}
}

func TestInjectPRBodyStamp_EqualsFormAndImmutableInput(t *testing.T) {
	orig := []string{"pr", "create", "--body=hello"}
	snapshot := append([]string(nil), orig...)

	stamped := injectPRBodyStamp(orig, "deadbeef")
	if len(stamped) != 3 {
		t.Fatalf("expected 3 args for --body= form, got %v", stamped)
	}
	if !strings.HasPrefix(stamped[2], "--body=hello") || !strings.Contains(stamped[2], "[ZQK_AGENT_STAMP: deadbeef]") {
		t.Fatalf("unexpected stamped --body= arg: %q", stamped[2])
	}
	if orig[2] != snapshot[2] {
		t.Fatalf("caller args slice was mutated in place: got %v, want %v", orig, snapshot)
	}

	shortForm := injectPRBodyStamp([]string{"pr", "create", "-b=short"}, "cafe1234")
	if len(shortForm) != 3 || !strings.Contains(shortForm[2], "[ZQK_AGENT_STAMP: cafe1234]") {
		t.Fatalf("unexpected stamped -b= arg: %v", shortForm)
	}
}
