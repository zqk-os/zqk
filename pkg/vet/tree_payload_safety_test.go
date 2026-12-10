package vet

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckTreePoliceAndCheckPayloadAcceptNilConfig(t *testing.T) {
	dir := t.TempDir()
	if _, err := CheckTreePolice(dir, nil); err != nil {
		t.Fatalf("CheckTreePolice(nil cfg) returned error: %v", err)
	}
	if _, err := CheckPayload(dir, nil); err != nil {
		t.Fatalf("CheckPayload(nil cfg) returned error: %v", err)
	}
}

func TestGoModDeclaresModuleExactMatchNotPrefixOrComment(t *testing.T) {
	req := "github.com/zqk-os/zqk"
	if !goModDeclaresModule("module github.com/zqk-os/zqk\n\ngo 1.24\n", req) {
		t.Fatal("expected exact module directive to match")
	}
	if !goModDeclaresModule("module \"github.com/zqk-os/zqk\" // canonical\n", req) {
		t.Fatal("expected quoted module directive with trailing comment to match")
	}
	if goModDeclaresModule("// module github.com/zqk-os/zqk\nmodule github.com/evil/other\n", req) {
		t.Fatal("commented module directive must not match")
	}
	if goModDeclaresModule("module github.com/zqk-os/zqk-evil\n", req) {
		t.Fatal("prefix-matching module path must not match")
	}
}

func TestRunGitGrepBlocksFlagInjectionAndHandlesLongLines(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")

	// File containing a dash-prefixed token and a >70 KiB line to verify scanner buffer expansion.
	longLine := strings.Repeat("x", 70*1024) + " LEAK_TOKEN_LONG_LINE\n"
	content := "flag: --secret-flag-literal\n" + longLine
	if err := fileutil.WriteFile(filepath.Join(dir, "sample.txt"), []byte(content), 0o600); err != nil {
		t.Fatalf("write sample.txt: %v", err)
	}
	runGit("add", "sample.txt")

	// Pattern starting with '-' must be treated as a pattern via -e, not as a git grep flag.
	matches, err := runGitGrep(dir, "--secret-flag-literal", []string{"."})
	if err != nil {
		t.Fatalf("runGitGrep dash pattern failed: %v", err)
	}
	if len(matches) != 1 || matches[0].File != "sample.txt" {
		t.Fatalf("expected 1 match for dash-prefixed pattern, got %+v", matches)
	}

	// Long line (>64 KiB) must not be silently truncated by bufio.Scanner.
	longMatches, err := runGitGrep(dir, "LEAK_TOKEN_LONG_LINE", []string{"."})
	if err != nil {
		t.Fatalf("runGitGrep long line failed: %v", err)
	}
	if len(longMatches) != 1 || longMatches[0].Line != 2 {
		t.Fatalf("expected 1 match on >64 KiB line 2, got %+v", longMatches)
	}
}
