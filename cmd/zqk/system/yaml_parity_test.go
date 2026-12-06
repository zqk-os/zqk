package system

import (
	"bytes"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestParseStructuredOutputFormat(t *testing.T) {
	cases := []struct {
		in     string
		want   cli.OutputFormat
		wantOK bool
	}{
		{"json", cli.FormatJSON, true},
		{"  JSON ", cli.FormatJSON, true},
		{"yaml", cli.FormatYAML, true},
		{"yml", cli.FormatYAML, true},
		{"YAML", cli.FormatYAML, true},
		{"text", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := parseStructuredOutputFormat(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("parseStructuredOutputFormat(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestQuickstart_YAMLOutputParity(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	t.Setenv("ZQK_TEST_ROOT", "")

	cmd := NewQuickstartCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	cmd.SetArgs([]string{"--format", "yaml"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("quickstart --format yaml failed: %v", err)
	}

	var parsed map[string]any
	if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("quickstart YAML output is not valid YAML: %v\nraw:\n%s", err, buf.String())
	}
	if parsed["docs_url"] != "docs/INDEX.md" {
		t.Fatalf("expected docs_url=docs/INDEX.md, got %v", parsed["docs_url"])
	}
	if _, ok := parsed["steps"]; !ok {
		t.Fatalf("expected steps key in YAML output, got %v", parsed)
	}
}

func TestRenderIncrementalClean_YAMLOutputParity(t *testing.T) {
	for _, fmtName := range []string{"yaml", "yml"} {
		t.Run(fmtName, func(t *testing.T) {
			cmd := &cobra.Command{Use: "check"}
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))

			if err := renderIncrementalClean(cmd, fmtName, false, 12*time.Millisecond); err != nil {
				t.Fatalf("renderIncrementalClean(%s) failed: %v", fmtName, err)
			}
			var parsed map[string]any
			if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
				t.Fatalf("incremental clean %s output is not valid YAML: %v\nraw:\n%s", fmtName, err, buf.String())
			}
			clean, ok := parsed["membraneclean"].(bool)
			if !ok {
				clean, ok = parsed["membrane_clean"].(bool)
			}
			if !ok || !clean {
				t.Fatalf("expected membraneclean=true, got %v (full: %v)", parsed["membraneclean"], parsed)
			}
		})
	}
}

func TestCheckIncremental_YAMLOutputParity(t *testing.T) {
	cmd := NewCheckCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	cmd.SetArgs([]string{"--incremental", "--format", "yaml"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("system check --incremental --format yaml failed: %v\nout:\n%s", err, buf.String())
	}

	var parsed map[string]any
	if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("incremental check YAML output is not valid YAML: %v\nraw:\n%s", err, buf.String())
	}
	if len(parsed) == 0 {
		t.Fatalf("expected non-empty YAML summary, got empty map; raw:\n%s", buf.String())
	}
}

func TestResourceHygiene_YAMLOutputParity(t *testing.T) {
	tmpRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)
	t.Setenv("ZQK_TEST_ROOT", tmpRoot)

	cmd := NewResourceHygieneCmd()
	if cmd.Flags().Lookup("format") == nil {
		cmd.Flags().StringP("format", "f", "text", "Output format")
	}
	if cmd.Flags().Lookup("dry-run") == nil {
		cmd.Flags().Bool("dry-run", true, "Dry run")
	}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
	cmd.SetArgs([]string{"--dry-run=true", "--format", "yaml"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("resource-hygiene --dry-run --format yaml failed: %v\nout:\n%s", err, buf.String())
	}

	var parsed map[string]any
	if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("resource-hygiene YAML output is not valid YAML: %v\nraw:\n%s", err, buf.String())
	}
	if parsed["status"] != "success" {
		t.Fatalf("expected status=success, got %v", parsed["status"])
	}
	if _, ok := parsed["report"]; !ok {
		t.Fatalf("expected report key in YAML output, got %v", parsed)
	}
}
