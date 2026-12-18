package query

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/traversal"
)

// writeExplainPlan projects a PhysicalPlan for --explain (JSON by default; yaml when requested).
func writeExplainPlan(out io.Writer, plan *traversal.PhysicalPlan, format string) error {
	if plan == nil {
		return fmt.Errorf("query planning failed: physical plan is nil")
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "json", "plan":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(plan)
	case "yaml", "yml":
		data, err := yaml.Marshal(plan)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		return fmt.Errorf("unsupported --explain format %q: supported formats are table, json, yaml", format)
	}
}

func validateExplainFlagCombo(explain, interactive, visualize bool, format string) error {
	if !explain {
		return nil
	}
	if interactive {
		return fmt.Errorf("incompatible flags: --explain cannot be combined with --interactive")
	}
	if visualize {
		return fmt.Errorf("incompatible flags: --explain cannot be combined with --visualize")
	}
	norm := strings.ToLower(strings.TrimSpace(format))
	switch norm {
	case "", "table", "json", "yaml", "yml", "plan":
		return nil
	case "stream", "envelope", "visual":
		return fmt.Errorf("incompatible flags: --explain cannot be combined with --format %s", norm)
	default:
		return fmt.Errorf("unsupported --explain format %q: supported formats are table, json, yaml", format)
	}
}
