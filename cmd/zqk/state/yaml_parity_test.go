package state

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"gopkg.in/yaml.v3"
)

func TestParseStateStructuredFormat(t *testing.T) {
	cases := []struct {
		in     string
		want   cli.OutputFormat
		wantOK bool
	}{
		{"json", cli.FormatJSON, true},
		{"yaml", cli.FormatYAML, true},
		{"YML", cli.FormatYAML, true},
		{"text", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := parseStateStructuredFormat(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("parseStateStructuredFormat(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestStreamJournalMutations_YAMLOutputParity(t *testing.T) {
	tmpRoot := t.TempDir()
	cmd := &cobra.Command{Use: "stream"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))

	if err := StreamJournalMutations(cmd, tmpRoot, false, 5, "yaml"); err != nil {
		t.Fatalf("StreamJournalMutations(yaml) failed: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("stream YAML output invalid: %v\nraw:\n%s", err, buf.String())
	}
	if _, ok := parsed["count"]; !ok {
		t.Fatalf("expected count key in YAML output, got %v", parsed)
	}
}

func TestStateJournalAndTSDB_YAMLOutputParity(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)
	t.Setenv("ZQK_TEST_ROOT", tmpRoot)

	t.Run("journal yaml", func(t *testing.T) {
		cmd := newJournalCmd()
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().StringP("format", "f", "text", "Output format")
		}
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
		cmd.SetArgs([]string{"--format", "yaml"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("state journal --format yaml failed: %v", err)
		}
		var parsed map[string]any
		if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
			t.Fatalf("journal YAML output invalid: %v\nraw:\n%s", err, buf.String())
		}
		if _, ok := parsed["count"]; !ok {
			t.Fatalf("expected count key in journal YAML output, got %v", parsed)
		}
	})

	t.Run("tsdb yaml", func(t *testing.T) {
		cmd := newTsdbCmd()
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().StringP("format", "f", "text", "Output format")
		}
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &buf))
		cmd.SetArgs([]string{"--format", "yaml"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("state tsdb --format yaml failed: %v", err)
		}
		var parsed TSDBTelemetry
		if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
			t.Fatalf("tsdb YAML output invalid: %v\nraw:\n%s", err, buf.String())
		}
	})
}
