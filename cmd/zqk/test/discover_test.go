package test_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/cmd/zqk/test"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDiscoverCmd_Basic(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.test.discover"})

	testFile := `package dummy_test
import "testing"
func TestDummyItem(t *testing.T) {}
`
	if err := fileutil.WriteFile(filepath.Join(proj.Root, "dummy_test.go"), []byte(testFile), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cmd := test.NewDiscoverCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{proj.Root})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("discover command failed: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "TestDummyItem") {
		t.Errorf("expected output to contain TestDummyItem, got:\n%s", out)
	}
}

func TestDiscoverCmd_JSONFormat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.test.discover.json"})

	testFile := `package dummy_test
import "testing"
func TestDummyJson(t *testing.T) {}
`
	if err := fileutil.WriteFile(filepath.Join(proj.Root, "dummy_test.go"), []byte(testFile), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cmd := test.NewDiscoverCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{proj.Root, "--format", "json"})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("discover command failed: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, `"function": "TestDummyJson"`) {
		t.Errorf("expected JSON output with function TestDummyJson, got:\n%s", out)
	}
}

func TestDiscoverCmd_MarkdownFormat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.test.discover.markdown"})

	testFile := `package dummy_test
import "testing"
func TestDummyMarkdown(t *testing.T) {}
`
	if err := fileutil.WriteFile(filepath.Join(proj.Root, "dummy_test.go"), []byte(testFile), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cmd := test.NewDiscoverCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{proj.Root, "--format", "markdown"})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("discover command failed: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "## ZQK Discovered Test Inventory") || !strings.Contains(out, "`TestDummyMarkdown`") {
		t.Errorf("expected Markdown inventory output with TestDummyMarkdown, got:\n%s", out)
	}
}

func TestDiscoverCmd_YAMLVerboseLangAndSync(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.test.discover.extended"})

	testFile := `package dummy_test
import "testing"

// CRIT-1234 verifies dummy behavior.
func TestDummyExtended(t *testing.T) {}
`
	if err := fileutil.WriteFile(filepath.Join(proj.Root, "dummy_ext_test.go"), []byte(testFile), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// 1. YAML format with --lang filter
	t.Run("YAMLAndLangFilter", func(t *testing.T) {
		cmd := test.NewDiscoverCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs([]string{proj.Root, "--format", "yaml", "--lang", "go, "})

		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("discover yaml failed: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "TestDummyExtended") {
			t.Errorf("expected YAML output with TestDummyExtended, got:\n%s", out)
		}
	})

	// 2. Verbose + Sync to CAS (default "." path when no positional args)
	t.Run("VerboseAndSync", func(t *testing.T) {
		cmd := test.NewDiscoverCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs([]string{proj.Root, "--verbose", "--sync", "--lang", "go"})

		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("discover verbose sync failed: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "TestDummyExtended") || !strings.Contains(out, "Synchronizing") {
			t.Errorf("expected verbose+sync output, got:\n%s", out)
		}
	})
}

func TestIdentifyParallelAndContamination_EdgeBranches(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: "cmd.test.parallel.contam"})

	testFile := `package sample_test
import "testing"

func TestSafeSample(t *testing.T) {}
func TestParallelSample(t *testing.T) { t.Parallel() }
func TestUnsafeSample(t *testing.T) { t.Setenv("FOO", "BAR") }
`
	if err := fileutil.WriteFile(filepath.Join(proj.Root, "sample_test.go"), []byte(testFile), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write sample_test.go: %v", err)
	}

	// 1. identify-parallel with --safe-only and --unsafe-only and --format yaml
	for _, args := range [][]string{
		{proj.Root},
		{proj.Root, "--safe-only"},
		{proj.Root, "--unsafe-only"},
		{proj.Root, "--format", "yaml"},
	} {
		cmd := test.NewIdentifyParallelCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("identify-parallel %v failed: %v", args, err)
		}
	}

	// 2. check-contamination with no command returns actionable error
	t.Run("ContaminationMissingCommand", func(t *testing.T) {
		cmd := test.NewCheckContaminationCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
		cmd.SetArgs([]string{})
		if err := cmd.ExecuteContext(context.Background()); err == nil {
			t.Fatal("expected error when no command specified")
		}
	})
}
