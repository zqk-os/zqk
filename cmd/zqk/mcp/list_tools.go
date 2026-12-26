package mcp

import (
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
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
	config, cfgErr := mcp.LoadMCPConfig(initCtx.GetProjectRoot())
	if cfgErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))).
			Debug("optional MCP config unavailable in list-tools; using default profile").
			WithError(cfgErr).
			Log()
	}
	profile, err := mcp.ResolveToolProfile("", config)
	if err != nil {
		return err
	}

	tools := mcp.ListExposedTools(initCtx, rootCmd, config, secCtx)
	slices.SortFunc(tools, func(a, b mcp.Tool) int {
		return strings.Compare(a.Name, b.Name)
	})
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
			if _, writeErr := io.WriteString(out, line+"\n"); writeErr != nil {
				return writeErr
			}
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
		_, writeErr := io.WriteString(out, string(b)+"\n")
		return writeErr
	}
	b, err := yaml.Marshal(payload)
	if err != nil {
		return errfmt.Newf("marshal list-tools yaml").Wrap(err)
	}
	_, writeErr := out.Write(b)
	return writeErr
}

var equivalentCLICmdPattern = regexp.MustCompile(`Equivalent to '[^'\s]+\s+([^']+)'`)

var curatedToolCommandPaths = map[string]string{
	"whats_next":           "workflow whats-next",
	"grep":                 "grep",
	"prepare_context":      "agent prepare-context",
	"feed_read":            "feed pending",
	"feed_wake":            "feed wake",
	"test_run":             "test run",
	"query":                "query",
	"object_list":          "object list",
	"object_get":           "object get",
	"object_count":         "object count",
	"object_create":        "object create",
	"object_update":        "object update",
	"object_delete":        "object delete",
	"system_status":        "system status",
	"system_check":         "system check",
	"session_lease":        "agent claim",
	"session_disconnect":   "agent release",
	"session_list":         "object list zqk_session",
	"report_pcs":           "reports pcs",
	"report_edd":           "reports edd",
	"report_dandb":         "reports dandb",
	"workflow_whats_next":  "workflow whats-next",
	"workflow_verify_done": "workflow verify-done",
	"workflow_next_action": "workflow next-action",
}

// commandPathFromTool extracts the CLI command path from a tool's input schema if present
// (e.g. _command_path default "object list"), falling back to curated tool mappings or
// description metadata. Returns empty string if not found.
func commandPathFromTool(t *mcp.Tool) string {
	if t.InputSchema != nil {
		if schema, ok := t.InputSchema.(map[string]any); ok {
			if props, ok := schema["properties"].(map[string]any); ok {
				if cp, ok := props["_command_path"].(map[string]any); ok {
					if def := objects.GetString(cp, "default"); def != emptyValue {
						return mcp.NormalizeCommandPath(def)
					}
					if c := objects.GetString(cp, "const"); c != emptyValue {
						return mcp.NormalizeCommandPath(c)
					}
				}
			}
		}
	}
	if t.Description != emptyValue {
		if m := equivalentCLICmdPattern.FindStringSubmatch(t.Description); len(m) == 2 && strings.TrimSpace(m[1]) != emptyValue {
			return mcp.NormalizeCommandPath(m[1])
		}
	}
	suffix := strings.TrimPrefix(t.Name, "zqk_")
	if path, ok := curatedToolCommandPaths[suffix]; ok {
		return mcp.NormalizeCommandPath(path)
	}
	return ""
}
