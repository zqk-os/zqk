package golang

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
)

func TestAdaptersVendorIdentifiers(t *testing.T) {
	t.Parallel()
	if got := (CompletionGate{}).Vendor(); got != "golang" {
		t.Fatalf("CompletionGate.Vendor() = %q, want %q", got, "golang")
	}
	if got := (WorktreeBuildCheck{}).Vendor(); got != "golang" {
		t.Fatalf("WorktreeBuildCheck.Vendor() = %q, want %q", got, "golang")
	}
}

func TestModulePath_EdgeBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "single_line_without_newline",
			content: "module example.com/single-line",
			want:    "example.com/single-line",
		},
		{
			name:    "missing_module_prefix",
			content: "go 1.24\n",
			want:    missingModuleLabel,
		},
		{
			name:    "blank_module_name",
			content: "module    \n\ngo 1.24\n",
			want:    missingModuleLabel,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			mustWriteFile(t, filepath.Join(root, "go.mod"), tc.content)
			if got := modulePath(root); got != tc.want {
				t.Fatalf("modulePath(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestTruncateFeedback_Boundaries(t *testing.T) {
	t.Parallel()

	if got := gateFeedbackTruncation.Apply("  clean output  \n", gateFeedbackLimit); got != "clean output" {
		t.Fatalf("short feedback = %q, want %q", got, "clean output")
	}

	// Byte length exceeds gateFeedbackLimit (2500 * 2 = 5000 bytes), while rune
	// count stays strictly under gateFeedbackLimit (2500 <= 4000).
	multiByteUnderRuneCap := strings.Repeat("é", 2500)
	if len(multiByteUnderRuneCap) <= gateFeedbackLimit {
		t.Fatalf("setup invariant violated: byte len %d must exceed %d", len(multiByteUnderRuneCap), gateFeedbackLimit)
	}
	if got := gateFeedbackTruncation.Apply(multiByteUnderRuneCap, gateFeedbackLimit); got != multiByteUnderRuneCap {
		t.Fatalf("multi-byte feedback under rune cap was unexpectedly truncated (got len=%d)", len(got))
	}

	overRuneCap := strings.Repeat("a", gateFeedbackLimit+37)
	got := gateFeedbackTruncation.Apply(overRuneCap, gateFeedbackLimit)
	const wantSuffix = "\n… (output truncated)"
	if !strings.HasSuffix(got, wantSuffix) {
		t.Fatalf("over-cap feedback missing truncation suffix: %q", got[len(got)-40:])
	}
	prefix := strings.TrimSuffix(got, wantSuffix)
	if len([]rune(prefix)) != gateFeedbackLimit {
		t.Fatalf("truncated prefix rune length = %d, want %d", len([]rune(prefix)), gateFeedbackLimit)
	}
}

func TestRunGoTool_NilContextDefaultsToBackground(t *testing.T) {
	t.Parallel()

	var nilCtx context.Context
	out, ok := runGoTool(nilCtx, t.TempDir(), "version")
	if !ok || out != "" {
		t.Fatalf("runGoTool(nil, version) = (%q, %v), want (\"\", true)", out, ok)
	}
}

func setupProductCLITree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWriteGoModule(t, root)
	mustWriteFile(
		t,
		filepath.Join(root, "cmd", brand.CanonicalExecutableToken, "main.go"),
		"package main\n\nfunc main() {}\n",
	)
	return root
}

func TestWorktreeBuildCheck_NilContextAndCanceledContext(t *testing.T) {
	t.Parallel()

	root := setupProductCLITree(t)

	var nilCtx context.Context
	if err := (WorktreeBuildCheck{}).Verify(nilCtx, root); err != nil {
		t.Fatalf("WorktreeBuildCheck.Verify(nilCtx) failed: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (WorktreeBuildCheck{}).Verify(canceledCtx, root)
	if err == nil {
		t.Fatal("WorktreeBuildCheck.Verify with canceled context must fail closed")
	}
	if !strings.Contains(err.Error(), "worktree build check failed:") {
		t.Fatalf("unexpected canceled error message: %v", err)
	}
}

func TestWorktreeBuildCheck_MkdirTempFailure(t *testing.T) {
	root := setupProductCLITree(t)

	// Point TMPDIR to a nonexistent directory so fileutil.MkdirTemp fails deterministically.
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing-tmp-parent"))

	err := (WorktreeBuildCheck{}).Verify(context.Background(), root)
	if err == nil {
		t.Fatal("expected MkdirTemp error when TMPDIR parent does not exist")
	}
	if !strings.Contains(err.Error(), "create temp dir") {
		t.Fatalf("error = %v, want create temp dir context", err)
	}
}
