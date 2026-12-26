package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executeInitCmd(t *testing.T, args ...string) string {
	t.Helper()
	cmd := NewInitCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	if args == nil {
		// A nil argument slice makes Cobra fall back to os.Args, which contains
		// the test runner flags when the command runs inside a test binary.
		args = []string{}
	}
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init %v failed: %v\noutput:\n%s", args, err, buf.String())
	}
	return buf.String()
}

func TestInitCmd_HelpMentionsDefaultVDSProfiles(t *testing.T) {
	t.Parallel()

	helpText := executeInitCmd(t, "--help")
	if !strings.Contains(helpText, "default VDS profiles") {
		t.Fatalf("expected init --help to mention default VDS profiles, got:\n%s", helpText)
	}
	if !strings.Contains(helpText, "workflow vds evaluate") {
		t.Fatalf("expected init --help to mention workflow vds evaluate, got:\n%s", helpText)
	}
}

func TestInitCmd_DryRunMutatesNothing(t *testing.T) {
	isolateSystemTestHostEnv(t)
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	out := executeInitCmd(t, "--dry-run")
	for _, want := range []string{
		"[dry-run]",
		vds.DefaultSpineProfileRel,
		vds.DefaultCustomizationProfileRel,
		vds.DefaultChunksRel,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected dry-run output to mention %q, got:\n%s", want, out)
		}
	}

	entries, err := fileutil.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("failed reading temp dir after dry-run: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected init --dry-run to create zero files/dirs, found %d entries", len(entries))
	}
}

func TestInitCmd_GreenfieldSeedsDefaultVDSPackUsableByEvaluate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy greenfield init test in short mode")
	}
	isolateSystemTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
	})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	executeInitCmd(t, "--project-name", "vds-greenfield-smoke")

	for _, rel := range []string{
		vds.DefaultSpineProfileRel,
		vds.DefaultCustomizationProfileRel,
		vds.DefaultChunksRel,
	} {
		if !fileutil.Exists(filepath.Join(tmpDir, rel)) {
			t.Fatalf("expected greenfield init to create %s", rel)
		}
	}

	spine, cust, err := vds.ResolveProfiles(tmpDir, "", "")
	if err != nil {
		t.Fatalf("vds.ResolveProfiles failed after init: %v", err)
	}
	chunks, err := vds.LoadChunks(filepath.Join(tmpDir, vds.DefaultChunksRel))
	if err != nil {
		t.Fatalf("vds.LoadChunks failed after init: %v", err)
	}
	rep := vds.Evaluate(context.Background(), chunks, spine, cust, vds.EvalOptions{ProjectRoot: tmpDir})
	if !rep.Passed() {
		t.Fatalf("expected vds.Evaluate to PASS immediately after init, got verdict=%s failed=%v", rep.Verdict, rep.FailedChunkIDs)
	}
	if rep.SpineProfileID != "verifiable_decomposition_spine_v1" {
		t.Fatalf("unexpected SpineProfileID: %q", rep.SpineProfileID)
	}
	if rep.CustomizationID != "verifiable_decomposition_customization_v1" {
		t.Fatalf("unexpected CustomizationID: %q", rep.CustomizationID)
	}
}

func TestInitVDSDefaults_ASTAudit(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	targets := []string{
		"init_vds_defaults_test.go",
		filepath.Join("..", "..", "..", "pkg", "vds", "profile.go"),
		filepath.Join("..", "..", "..", "pkg", "vds", "init_chunks.go"),
		filepath.Join("..", "..", "..", "pkg", "vds", "profile_pack_test.go"),
		filepath.Join("..", "..", "..", "pkg", "bootstrap", "extract.go"),
		filepath.Join("..", "..", "..", "pkg", "bootstrap", "vds_defaults_test.go"),
	}
	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("ASTAuditor failed on %s: %v", file, err)
		}
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}
