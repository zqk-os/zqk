package system

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
	"gopkg.in/yaml.v3"
)

func runDashboardForCoverage(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewDashboardCmd()
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().StringP("format", "f", "", "Output format")
	root.AddCommand(cmd)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	root.SetContext(ctx)
	cmd.SetContext(ctx)
	root.SetArgs(append([]string{"dashboard"}, args...))
	err := root.Execute()
	return buf.String(), err
}

func TestDashboardRelease_TextOutputReportsSituationRoom(t *testing.T) {
	testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.dashboard.release",
		SeedSchemaPlane: true,
	})

	out, err := runDashboardForCoverage(t)
	if err != nil {
		t.Fatalf("dashboard failed: %v\n%s", err, out)
	}
	for _, want := range []string{
		"THE SITUATION ROOM",
		"PILLAR 1: CONFIDENCE SIGNALS",
		"PILLAR 2: VARIANCE RADAR",
		"PILLAR 3: STRUCTURAL INTEGRITY",
		"PILLAR 4: SYNERGY INDEX",
		"PILLAR 5: MESH PULSE",
		"Structural Health:",
		"Strategic Alignment:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dashboard text output missing %q\n%s", want, out)
		}
	}
}

func TestDashboardRelease_StructuredOutputContainsPillars(t *testing.T) {
	testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.dashboard.release.structured",
		SeedSchemaPlane: true,
	})

	for _, format := range []string{"json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			out, err := runDashboardForCoverage(t, "--format", format)
			if err != nil {
				t.Fatalf("dashboard --format %s failed: %v\n%s", format, err, out)
			}
			parsed := map[string]any{}
			if format == "json" {
				if err := json.Unmarshal([]byte(out), &parsed); err != nil {
					t.Fatalf("dashboard JSON output is invalid: %v\n%s", err, out)
				}
			} else if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
				t.Fatalf("dashboard YAML output is invalid: %v\n%s", err, out)
			}
			if parsed["title"] != "THE SITUATION ROOM | Sovereign Mesh Strategic Pulse" {
				t.Errorf("unexpected title: %v", parsed["title"])
			}
			for _, key := range []string{"confidence_signals", "variance_radar", "structural_integrity", "synergy_index", "mesh_pulse"} {
				if _, ok := parsed[key]; !ok {
					t.Errorf("structured dashboard output missing %q: %v", key, parsed)
				}
			}
			synergy, ok := parsed["synergy_index"].(map[string]any)
			if !ok {
				t.Fatalf("synergy_index has unexpected type %T", parsed["synergy_index"])
			}
			if velocity, _ := synergy["resource_velocity"].(string); velocity != "STATIC" && velocity != "ACCELERATING" {
				t.Errorf("unexpected resource_velocity %q", velocity)
			}
		})
	}
}
