package agentprompt

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestSyncASKTwins_NilAndBlankGuards(t *testing.T) {
	t.Parallel()

	secCtx := pkgctx.NewSystemSecurityContext()
	if err := SyncASKTwins(nilContext, nil, secCtx, t.TempDir()); err == nil {
		t.Fatal("expected error for nil storage provider")
	}

	sp := &testMockSP{objects: map[string]map[string]any{}}
	if err := SyncASKTwins(nilContext, sp, secCtx, "   "); err == nil {
		t.Fatal("expected error for blank project root")
	}
	if err := SyncASKTwins(nilContext, sp, secCtx, t.TempDir()); err != nil {
		t.Fatalf("expected nil error for nil ctx with missing skills dir, got %v", err)
	}
}

func TestResolveSkillMarkdownPath_BlocksTraversal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, bad := range []string{"..", "../outside/SKILL.md", "skills/../../outside.md"} {
		if _, err := resolveSkillMarkdownPathSafe(root, bad); err == nil {
			t.Fatalf("expected traversal rejection for %q", bad)
		}
		if got := resolveSkillMarkdownPath(root, bad); got != "" {
			t.Fatalf("expected empty path for escaping %q, got %q", bad, got)
		}
	}

	got, err := resolveSkillMarkdownPathSafe(root, filepath.Join(".zqk", "skills", "safe", "SKILL.md"))
	if err != nil {
		t.Fatalf("expected valid relative path, got %v", err)
	}
	if !strings.HasPrefix(got, filepath.Clean(root)) {
		t.Fatalf("expected resolved path under root, got %q", got)
	}
}

func TestLoadRelevantSkillsOpts_RejectsTraversalPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	secCtx := pkgctx.NewSystemSecurityContext()
	sp := &testMockSP{
		objects: map[string]map[string]any{
			"ASK-ESCAPE": {
				objects.FieldKeyKind:                objects.KindAgentSkill,
				objects.FieldKeyID:                  "ASK-ESCAPE",
				objects.FieldKeyInstructionsSummary: "escape test",
				objects.FieldKeyFilePath:            "../../etc/passwd",
			},
		},
	}

	_, err := LoadRelevantSkillsOpts(nilContext, sp, secCtx, SkillLoadOptions{
		TaskDescription: "escape test",
		ProjectRoot:     root,
	})
	if err == nil || !strings.Contains(err.Error(), "escapes project root") {
		t.Fatalf("expected path traversal error, got %v", err)
	}
}

func TestSkillAndPolicyEnforcement_NilReceiverGuards(t *testing.T) {
	t.Parallel()

	var nilSkill *SkillEnforcement
	if out := nilSkill.GeneratePromptSection(); !strings.Contains(out, "No specialized skills") {
		t.Fatalf("unexpected nil SkillEnforcement refs output: %q", out)
	}
	if out := nilSkill.GeneratePromptSectionOpts(100); !strings.Contains(out, "No specialized skills") {
		t.Fatalf("unexpected nil SkillEnforcement opts output: %q", out)
	}

	var nilPolicy *PolicyEnforcement
	if out := nilPolicy.GeneratePromptSection(); !strings.Contains(out, "Policy Compliance") {
		t.Fatalf("unexpected nil PolicyEnforcement refs output: %q", out)
	}
	if out := nilPolicy.GeneratePromptSectionBodies(); !strings.Contains(out, "No active policies") {
		t.Fatalf("unexpected nil PolicyEnforcement bodies output: %q", out)
	}

	active, err := LoadActivePolicies(nilContext, nil, pkgctx.NewSystemSecurityContext())
	if err != nil || active == nil || len(active.ActivePolicies) != 0 {
		t.Fatalf("expected empty non-nil result for nil sp, got (%v, %v)", active, err)
	}
	bound, err := LoadBoundPolicies(nilContext, nil, pkgctx.NewSystemSecurityContext(), "PER-1")
	if err != nil || bound == nil || len(bound.ActivePolicies) != 0 {
		t.Fatalf("expected empty non-nil result for nil sp, got (%v, %v)", bound, err)
	}
}

func TestDiscoverArchitectureDocs_SkipsAppleDoubleAndSymlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	archDir := filepath.Join(root, "docs", "architecture")
	if err := fileutil.MkdirAll(archDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(archDir, "ADR_001.md"), []byte("# ADR 1\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(archDir, "._ADR_001.md"), []byte("sidecar"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(archDir, ".hidden.md"), []byte("hidden"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "secret.md")
	if err := fileutil.WriteFile(outside, []byte("secret"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := os.Symlink(outside, filepath.Join(archDir, "ADR_002_link.md")); err != nil {
		t.Fatalf("symlink creation failed: %v", err)
	}

	docs := discoverArchitectureDocs(root, 10)
	if len(docs) != 1 || docs[0] != "docs/architecture/ADR_001.md" {
		t.Fatalf("expected only ADR_001.md, got %#v", docs)
	}
}
