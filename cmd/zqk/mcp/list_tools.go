package mcp

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"gopkg.in/yaml.v3"
)

const (
	listToolsWithCommandFlag = "with-command"
	listToolsFormatJSON      = "json"
	listToolsFormatYAML      = "yaml"
)

type listToolsEntry struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
	CommandPath string `json:"command_path,omitempty" yaml:"command_path,omitempty"`
}

type listToolsPayload struct {
	Profile string           `json:"profile" yaml:"profile"`
	Count   int              `json:"count" yaml:"count"`
	Tools   []listToolsEntry `json:"tools" yaml:"tools"`
}

func NewListToolsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSvcListToolsCommandBuilder()
	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		withCommand := flags.Bool(cmd, listToolsWithCommandFlag)
		if err := flags.Err(); err != nil {
			return err
		}
		return runListTools(cmd, cli.CommandOutputWriter(cmd, nil), withCommand)
	})
	return cmd
}

func runListTools(cmd *cobra.Command, out io.Writer, withCommand bool) error {
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	rootCmd := cmd.Root()
	secCtx := pkgctx.NewSystemSecurityContext()
	config, _ := mcp.LoadMCPConfig(initCtx.GetProjectRoot()) //nolint:errcheck
	profile, err := mcp.ResolveToolProfile("", config)
	if err != nil {
		return err
	}

	tools := mcp.ListExposedTools(initCtx, rootCmd, config, secCtx)
	format := strings.ToLower(strings.TrimSpace(string(cli.GetFormat(cmd))))
	switch format {
	case listToolsFormatJSON, listToolsFormatYAML:
		return writeStructuredListTools(out, format, profile, tools, withCommand)
	default:
		for _, t := range tools {
			line := t.Name
			if withCommand {
				if path := commandPathFromTool(&t); path != emptyValue {
					line = t.Name + "  # " + path
				}
			}
			_, _ = io.WriteString(out, line+"\n")
		}
		return nil
	}
}

func writeStructuredListTools(out io.Writer, format, profile string, tools []mcp.Tool, withCommand bool) error {
	entries := make([]listToolsEntry, 0, len(tools))
	for _, t := range tools {
		entry := listToolsEntry{
			Name:        t.Name,
			Description: t.Description,
		}
		if withCommand {
			entry.CommandPath = commandPathFromTool(&t)
		}
		entries = append(entries, entry)
	}
	payload := listToolsPayload{
		Profile: profile,
		Count:   len(entries),
		Tools:   entries,
	}
	if format == listToolsFormatJSON {
		b, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return errfmt.Newf("marshal list-tools json").Wrap(err)
		}
		_, _ = io.WriteString(out, string(b)+"\n")
		return nil
	}
	b, err := yaml.Marshal(payload)
	if err != nil {
		return errfmt.Newf("marshal list-tools yaml").Wrap(err)
	}
	_, _ = out.Write(b)
	return nil
}

// commandPathFromTool extracts the CLI command path from a tool's input schema if present
// (e.g. _command_path default "object list"). Returns empty string if not found.
func commandPathFromTool(t *mcp.Tool) string {
	if t.InputSchema == nil {
		return ""
	}
	schema, ok := t.InputSchema.(map[string]any)
	if !ok {
		return ""
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return ""
	}
	cp, ok := props["_command_path"].(map[string]any)
	if !ok {
		return ""
	}
	if def, ok := cp["default"].(string); ok && def != emptyValue {
		return mcp.NormalizeCommandPath(def)
	}
	if c, ok := cp["const"].(string); ok && c != emptyValue {
		return mcp.NormalizeCommandPath(c)
	}
	return ""
}
