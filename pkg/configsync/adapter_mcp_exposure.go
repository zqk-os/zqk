package configsync

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
)

// MCPExposureValidator validates the MCP server exposed_commands allowlist in
// .zqk/mcp/config.yaml against the live Cobra command tree.
type MCPExposureValidator struct {
	rootCmd     *cobra.Command
	requireFile bool
}

// NewMCPExposureValidator constructs an MCPExposureValidator.
func NewMCPExposureValidator(rootCmd *cobra.Command, requireFile bool) *MCPExposureValidator {
	return &MCPExposureValidator{
		rootCmd:     rootCmd,
		requireFile: requireFile,
	}
}

func (v *MCPExposureValidator) Name() string {
	return "mcp_exposure"
}

func (v *MCPExposureValidator) ConfigSource() string {
	return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile))
}

func (v *MCPExposureValidator) TruthSource() string {
	return "live cobra command tree"
}

// Validate parses .zqk/mcp/config.yaml and checks exposed_commands entries for
// missing config, orphan command references, and shadowed/duplicate rules.
func (v *MCPExposureValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	relPath := v.ConfigSource()
	data, missingFindings, err := readConfigOrMissing(projectRoot, relPath, v.Name(), "MCP configuration", v.requireFile)
	if err != nil || data == nil {
		return missingFindings, err
	}

	exposed, err := parseExposedCommandsWithLines(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	if len(exposed) == 0 {
		return nil, nil
	}

	var findings []Finding

	// 1. Duplicate / wildcard-shadowed entries.
	for j := 0; j < len(exposed); j++ {
		cur := exposed[j].value
		for i := 0; i < j; i++ {
			prev := exposed[i].value
			if prev == cur {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					File:      relPath,
					Line:      exposed[j].line,
					Entry:     cur,
					Message:   fmt.Sprintf("duplicate exposed_commands entry %q (already listed at line %d)", cur, exposed[i].line),
					Severity:  SeverityError,
				})
				break
			}
			if mcpPatternCovers(prev, cur) {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					File:      relPath,
					Line:      exposed[j].line,
					Entry:     cur,
					Message:   fmt.Sprintf("exposed_commands entry %q is shadowed by earlier wildcard %q at line %d", cur, prev, exposed[i].line),
					Severity:  SeverityError,
				})
				break
			}
		}
	}

	if v.rootCmd == nil {
		return findings, nil
	}

	cmdEntries := collectCommandTreeEntries(v.rootCmd)

	// 2. Orphan entries that match no command in the live CLI tree.
	for _, item := range exposed {
		if !mcpEntryMatchesAnyCommand(item.value, cmdEntries) {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingOrphan,
				File:      relPath,
				Line:      item.line,
				Entry:     item.value,
				Message:   fmt.Sprintf("exposed_commands entry %q matches no command in the live CLI command tree", item.value),
				Severity:  SeverityError,
			})
		}
	}

	return findings, nil
}

func parseExposedCommandsWithLines(data []byte) ([]enumItemWithLine, error) {
	root, err := parseYAMLRootNode(data)
	if err != nil || root == nil {
		return nil, err
	}
	serverNode := findYAMLMappingValue(root, "mcp_server")
	exposedNode := findYAMLMappingValue(serverNode, "exposed_commands")
	if exposedNode == nil || exposedNode.Kind != yaml.SequenceNode {
		return nil, nil
	}
	out := make([]enumItemWithLine, 0, len(exposedNode.Content))
	for _, n := range exposedNode.Content {
		if n.Kind == yaml.ScalarNode && strings.TrimSpace(n.Value) != "" {
			out = append(out, enumItemWithLine{value: strings.TrimSpace(n.Value), line: n.Line})
		}
	}
	return out, nil
}

func mcpPatternCovers(earlier, later string) bool {
	if earlier == "*" {
		return true
	}
	if strings.HasSuffix(earlier, " *") {
		prefix := strings.TrimSuffix(earlier, " *")
		return later == prefix || strings.HasPrefix(later, prefix+" ")
	}
	return false
}

func mcpEntryMatchesAnyCommand(entry string, entries []commandTreeEntry) bool {
	if entry == "*" {
		return len(entries) > 0
	}
	if strings.HasSuffix(entry, " *") {
		prefix := strings.TrimSuffix(entry, " *")
		for _, c := range entries {
			if c.path == prefix || strings.HasPrefix(c.path, prefix+" ") {
				return true
			}
		}
		return false
	}
	for _, c := range entries {
		if c.path == entry {
			return true
		}
		for _, ap := range c.aliases {
			if ap == entry {
				return true
			}
		}
	}
	return false
}
