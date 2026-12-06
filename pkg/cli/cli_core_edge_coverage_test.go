package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type covQueryGraphConn struct {
	mockGraphConnection
	res *provider.QueryResult
	err error
}

func (c *covQueryGraphConn) ExecuteQuery(ctx context.Context, query provider.Query) (*provider.QueryResult, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.res, nil
}

func TestCLICoreEdge_QueryCommandSpecsAllPaths(t *testing.T) {
	if _, err := QueryCommandSpecs(context.Background(), nil, CommandSpecFilter{}); err == nil {
		t.Fatalf("expected error for nil connection")
	}

	errConn := &covQueryGraphConn{err: errors.New("db down")}
	if _, err := QueryCommandSpecs(context.Background(), errConn, CommandSpecFilter{
		TargetKind:    "goal",
		OperationType: "list",
		Name:          "goal",
	}); err == nil {
		t.Fatalf("expected error when ExecuteQuery fails")
	}

	nodesConn := &covQueryGraphConn{
		res: &provider.QueryResult{
			Nodes: []*provider.Node{
				{
					ID: "cmd_spec_goal_list",
					Properties: map[string]any{
						commandSpecPropertyName:       "goal list",
						commandSpecPropertyType:       commandSpecTypeCRUDCommand,
						commandSpecFieldOperationType: "list",
						commandSpecPropertyTargetKind: "goal",
					},
				},
			},
		},
	}
	specs, err := QueryCommandSpecs(context.Background(), nodesConn, CommandSpecFilter{TargetKind: "goal"})
	if err != nil || len(specs) != 1 || specs[0].Name != "goal list" {
		t.Fatalf("unexpected Nodes result: specs=%+v err=%v", specs, err)
	}

	rowsConn := &covQueryGraphConn{
		res: &provider.QueryResult{
			Rows: []map[string]any{
				{"other": "ignored"},
				{commandSpecQueryReturnAliasCmd: "unsupported-type"},
				{commandSpecQueryReturnAliasCmd: map[string]any{
					commandSpecPropertyName:       "map_cmd",
					commandSpecPropertyType:       commandSpecTypeRegularCommand,
					commandSpecFieldOperationType: "read",
					commandSpecPropertyTargetKind: "goal",
				}},
				{commandSpecQueryReturnAliasCmd: &provider.Node{
					ID: "cmd_spec_node_cmd",
					Properties: map[string]any{
						commandSpecPropertyName:       "node_cmd",
						commandSpecPropertyType:       commandSpecTypeCRUDCommand,
						commandSpecFieldOperationType: "delete",
						commandSpecPropertyTargetKind: "milestone",
					},
				}},
			},
		},
	}
	rowSpecs, err := QueryCommandSpecs(context.Background(), rowsConn, CommandSpecFilter{})
	if err != nil || len(rowSpecs) != 2 {
		t.Fatalf("expected 2 row specs, got %d, err=%v", len(rowSpecs), err)
	}
}

func TestCLICoreEdge_CodegenCRUDAndRegularFullOptions(t *testing.T) {
	reqTrue := true
	reqFalse := false
	crudSpec := &CRUDCommandSpec{
		CommandSpec: CommandSpec{
			Name:            "goal-update",
			Short:           "Update goal",
			Description:     "Fallback description",
			QueryFlags:      true,
			CommonFlags:     true,
			RequiresStorage: &reqTrue,
			RequiresSession: &reqFalse,
			Flags: []FlagSpec{
				{Name: "file", Type: "string", Description: "clashes with built-in"},
				{Name: "custom-flag", Shorthand: "c", Type: "bool", Default: true, Description: "Custom flag"},
				{Name: "count", Type: "int", Default: 5, Description: "Count"},
				{Name: "rate", Type: "float64", Default: 1.5, Description: "Rate"},
				{Name: "wait", Type: "duration", Default: "5s", Description: "Wait"},
				{Name: "tags", Type: "string_array", Description: "Tags"},
			},
			Help: &HelpSpec{
				Short:        "Help short",
				Description:  []string{"Line 1", "Line 2"},
				Examples:     []HelpExampleSpec{{Comment: "# Example", Command: "%s goal update"}},
				ExcludeFlags: []string{"quiet"},
			},
		},
		OperationType:    "update",
		DataInput:        true,
		UpdateFlags:      true,
		DryRun:           true,
		Cascade:          true,
		UnlinkReferences: true,
	}
	crudCode := generateCRUDCommandBuilderCode(crudSpec, "goal_update", "bldr_cli_cmd_v1")
	for _, want := range []string{
		"WithDataInputFlags", "WithUpdateFlags", "WithQueryFlags",
		"WithDryRunFlag", "WithCascadeFlag", "WithUnlinkReferencesFlag",
		"WithCommonFlagsDefault", "AddBoolFlag(\"custom-flag\"",
		"AddExample(\"# Example\"", "ExcludeFlag(\"quiet\")",
	} {
		if !strings.Contains(crudCode, want) {
			t.Fatalf("expected %q in generated CRUD code:\n%s", want, crudCode)
		}
	}

	cnt := 2
	regSpec := &CommandSpec{
		Name:                   "goal-inspect",
		Short:                  "Inspect goal",
		Description:            "Inspect details",
		Aliases:                []string{"gi", "inspect"},
		CommonFlags:            true,
		QueryFlags:             true,
		RequiresStorage:        &reqTrue,
		RequiresSession:        &reqTrue,
		RequiresSchedulerCheck: &reqFalse,
		Args:                   &ArgsSpec{Type: "exact", Count: &cnt},
		Help: &HelpSpec{
			ExcludeFlags: []string{"verbose", "quiet"},
			Examples:     []HelpExampleSpec{{Comment: "# Inspect", Command: "%s goal inspect G-1"}},
		},
		Flags: []FlagSpec{{Name: "deep", Type: "bool", Description: "Deep inspect"}},
	}
	regCode := generateCommandBuilderCode(regSpec, "goal_inspect", "bldr_cli_cmd_v1")
	for _, want := range []string{
		"WithAliases(\"gi\", \"inspect\")", "WithCommonFlagsExcluding",
		"RequireStorage(cmd, true)", "RequireSession(cmd, true)", "RequireSchedulerCheck(cmd, false)",
	} {
		if !strings.Contains(regCode, want) {
			t.Fatalf("expected %q in generated regular code:\n%s", want, regCode)
		}
	}
}

func TestCLICoreEdge_TimeoutBuiltinDefaultsAndRetentionTolerance(t *testing.T) {
	if d, ok := builtinDefaultTimeout("zqk agent execute"); !ok || d != agentExecuteDefaultTimeout {
		t.Fatalf("expected agent execute default timeout, got %v, %v", d, ok)
	}
	if d, ok := builtinDefaultTimeout("zqk agent cap wait"); !ok || d != agentCapWaitDefaultTimeout {
		t.Fatalf("expected agent cap wait default timeout, got %v, %v", d, ok)
	}
	if _, ok := builtinDefaultTimeout("zqk object list"); ok {
		t.Fatalf("expected no builtin default timeout for object list")
	}

	if d, ok := builtinDefaultIdleShutdown("zqk agent execute"); !ok || d != agentExecuteDefaultIdleShutdown {
		t.Fatalf("expected agent execute idle shutdown, got %v, %v", d, ok)
	}
	if d, ok := builtinDefaultIdleShutdown("zqk agent cap wait"); !ok || d != agentCapWaitDefaultIdleShutdown {
		t.Fatalf("expected agent cap wait idle shutdown, got %v, %v", d, ok)
	}
	if _, ok := builtinDefaultIdleShutdown("zqk object list"); ok {
		t.Fatalf("expected no builtin idle shutdown for object list")
	}

	if !isBuiltinChildMaxTimeoutExempt("zqk agent cap wait") || isBuiltinChildMaxTimeoutExempt("zqk object get") {
		t.Fatalf("unexpected isBuiltinChildMaxTimeoutExempt result")
	}

	if isAggressiveRetentionTolerance("zqk object list", []string{"--batch-size", "9000", "--max-batches", "50"}) {
		t.Fatalf("expected false for non-retention command")
	}
	if isAggressiveRetentionTolerance("zqk system retention-tolerance", []string{"--batch-size", "100", "--max-batches", "5"}) {
		t.Fatalf("expected false below thresholds")
	}
	if !isAggressiveRetentionTolerance("zqk system retention-tolerance", []string{"--batch-size", "5000", "--max-batches", "20"}) {
		t.Fatalf("expected true at thresholds")
	}
}

func TestCLICoreEdge_BulkOutputDisplayFieldsAndGroupKey(t *testing.T) {
	errs := []BulkErrorInfo{
		{ID: "OBJ-1", Index: 0, Message: "failed"},
		{ID: "", Index: 1, Message: "missing id"},
	}
	results := []map[string]any{{"id": "OBJ-2"}}
	for _, format := range []string{"json", "yaml", "table", "unknown"} {
		out, err := OutputBulkResult(3, 1, 2, results, errs, "get", format)
		if err != nil || len(out) == 0 {
			t.Fatalf("OutputBulkResult(%q) failed: err=%v len=%d", format, err, len(out))
		}
	}

	obj := map[string]any{
		"str":    "hello",
		"num":    42,
		"flag":   true,
		"slice":  []any{"a", "b"},
		"sslice": []string{"x", "y"},
		"nested": map[string]any{"k": "v"},
	}
	for _, field := range []string{"str", "num", "flag", "slice", "sslice", "nested", "missing"} {
		_ = GetDisplayValue(obj, field, false)
		_ = GetDisplayValue(obj, field, true)
		_ = groupKey(obj[field])
	}
}

func TestCLICoreEdge_HelpBuilderDynamicAndSpecGraph(t *testing.T) {
	parent := &cobra.Command{Use: "root"}
	parent.Flags().StringP("name", "n", "default", "A very long flag description that wraps across multiple lines when terminal width is narrow")
	parent.Flags().Bool("flag-bool", false, "Bool flag")
	parent.AddCommand(&cobra.Command{Use: "sub1", Short: "First visible subcommand with a description that wraps nicely"})
	parent.AddCommand(&cobra.Command{Use: "sub2"})
	parent.AddCommand(&cobra.Command{Use: "hidden-sub", Hidden: true})

	hb := DynamicHelpBuilder("Short help", "Line one", "Line two").
		AddDescriptionLine("Extra line").
		AddDescriptionParagraph("Extra paragraph").
		AddExample("# Run sub1", "%s root sub1").
		AddSection("Notes", "Some wrapped notes content for the help builder section.").
		CategorizeFlag("General", "name").
		CategorizeFlag("Flags", "flag-bool").
		WithTerminalWidth(50)
	hb.ApplyToCommand(parent)
	if !strings.Contains(parent.Long, "Available Subcommands:") || !strings.Contains(parent.Long, "Notes:") {
		t.Fatalf("expected subcommands and Notes section in help:\n%s", parent.Long)
	}

	_ = StandardHelpBuilder("Std", "desc").Build()
	_ = ObjectCommandHelpBuilder("Obj", "goal", "desc").Build()

	// CommandSpecGraph BuildGraph + StoreInGraph
	dir := t.TempDir()
	specYAML := "name: goal_list\noperation_type: list\nshort: List goals\ndescription: Lists goal objects\naliases: [gl]\nsynonyms: [goals]\n"
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "goal_list_command.yaml"), []byte(specYAML)); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	regYAML := "name: system_check\nshort: Check\ndescription: Check object health\naliases: [chk]\nsynonyms: [verify]\nsubcommands:\n  - name: status\n"
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "system_check_command.yaml"), []byte(regYAML)); err != nil {
		t.Fatalf("write reg spec: %v", err)
	}
	g := NewCommandSpecGraph(dir)
	if err := g.BuildGraph(); err != nil {
		t.Fatalf("BuildGraph failed: %v", err)
	}
	conn := &mockGraphConnection{}
	if err := g.StoreInGraph(context.Background(), conn); err != nil {
		t.Fatalf("StoreInGraph failed: %v", err)
	}
	if len(g.GetAllSpecs()) != 2 {
		t.Fatalf("expected 2 specs, got %d", len(g.GetAllSpecs()))
	}
	_ = g.GetEdges("goal_list")
	_ = objects.KindGoal
	_ = time.Second
}
