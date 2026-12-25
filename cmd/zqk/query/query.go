package query

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/kindnames"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewQueryCmd creates the top-level 'zqk query' command for declarative ZPARQL graph queries.
func NewQueryCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewQueryCommandBuilder(), &cobra.Command{
		RunE: runQuery,
	})
	cmd.Flags().BoolP("interactive", "i", false, "Start interactive ZPARQL REPL console")
	cmd.Flags().Bool("visualize", false, "Format query results as graph edge path visualization")
	cli.BindAsyncProgress(cmd, runQuery)
	return cmd
}

const maxQueryInputBytes = 2 * 1024 * 1024

const (
	queryFormatStream   = "stream"
	queryFormatEnvelope = "envelope"
)

func isPortableStreamFormat(normFormat string) bool {
	return normFormat == queryFormatStream || normFormat == queryFormatEnvelope
}

func readBoundedQueryInput(r io.Reader, source string) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxQueryInputBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read query from %s: %w", source, err)
	}
	if len(b) > maxQueryInputBytes {
		return "", fmt.Errorf("query from %s exceeds maximum size of %d bytes", source, maxQueryInputBytes)
	}
	return string(b), nil
}

type queryRunOptions struct {
	filePath    string
	format      string
	interactive bool
	visualize   bool
	explain     bool
	analyze     bool
}

func parseQueryRunOptions(cmd *cobra.Command) (queryRunOptions, error) {
	var flags clipkg.FlagBag
	opts := queryRunOptions{
		filePath:    readOptionalQueryString(&flags, cmd, "file"),
		format:      readOptionalQueryString(&flags, cmd, "format"),
		interactive: readOptionalQueryBool(&flags, cmd, "interactive"),
		visualize:   readOptionalQueryBool(&flags, cmd, "visualize"),
		explain:     readOptionalQueryBool(&flags, cmd, "explain"),
		analyze:     readOptionalQueryBool(&flags, cmd, "explain-analyze"),
	}
	if err := flags.Err(); err != nil {
		return queryRunOptions{}, err
	}
	return opts, nil
}

func readOptionalQueryString(flags *clipkg.FlagBag, cmd *cobra.Command, name string) string {
	if cmd.Flags().Lookup(name) == nil {
		return ""
	}
	return flags.String(cmd, name)
}

func readOptionalQueryBool(flags *clipkg.FlagBag, cmd *cobra.Command, name string) bool {
	if cmd.Flags().Lookup(name) == nil {
		return false
	}
	return flags.Bool(cmd, name)
}

func resolveQueryInput(cmd *cobra.Command, filePath string, args []string) (string, error) {
	if filePath != "" {
		return readQueryFromFileOrStdin(cmd, filePath)
	}
	if len(args) > 0 {
		if args[0] == "-" {
			return readBoundedQueryInput(cmd.InOrStdin(), "stdin")
		}
		return args[0], nil
	}
	return "", fmt.Errorf("query string required as argument or via --file (or pass -i / --interactive for console)")
}

func readQueryFromFileOrStdin(cmd *cobra.Command, filePath string) (string, error) {
	if filePath == "-" {
		return readBoundedQueryInput(cmd.InOrStdin(), "stdin")
	}
	if strings.ContainsRune(filePath, '\x00') {
		return "", fmt.Errorf("invalid query file path: contains NUL byte")
	}
	f, err := fileutil.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read query file: %w", err)
	}
	queryStr, readErr := readBoundedQueryInput(f, "file")
	closeErr := f.Close()
	if readErr != nil {
		return "", readErr
	}
	if closeErr != nil {
		return "", fmt.Errorf("failed to close query file: %w", closeErr)
	}
	return queryStr, nil
}

func runQuery(cmd *cobra.Command, args []string) error {
	opts, err := parseQueryRunOptions(cmd)
	if err != nil {
		return err
	}

	if err := validateExplainFlagCombo(opts.explain, opts.analyze, opts.interactive, opts.visualize, opts.format); err != nil {
		return err
	}

	if opts.interactive || (len(args) > 0 && args[0] == "repl") {
		proc, err := cli.NewProcessor(cmd)
		if err != nil {
			return fmt.Errorf("failed to initialize processor for interactive query: %w", err)
		}
		return RunInteractiveREPL(cmd, proc, opts.visualize)
	}

	queryStr, err := resolveQueryInput(cmd, opts.filePath, args)
	if err != nil {
		return err
	}

	ast, err := traversal.ParseZPARQL(queryStr)
	if err != nil {
		return fmt.Errorf("ZPARQL query syntax error: %w", err)
	}

	if err := validateQueryKinds(extractExplicitKinds(ast)); err != nil {
		return err
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())

	// Build graph index from kernel storage
	idx := traversal.NewGraphIndex()
	targetKinds := extractTargetKinds(ast)
	if proc, procErr := cli.NewProcessor(cmd); procErr == nil && proc.Storage() != nil {
		idx = loadQueryIndex(ctx, proc, ast, targetKinds)
	}

	out := cmd.OutOrStdout()
	normFormat := strings.ToLower(strings.TrimSpace(opts.format))
	if opts.explain {
		return writeQueryExplainOutput(ctx, out, idx, ast, queryStr, opts.format, normFormat)
	}

	execStart := time.Now()
	result, plan, err := ExecuteIndexedQuery(ctx, idx, ast)
	elapsedMs := float64(time.Since(execStart).Microseconds()) / 1000.0
	if err != nil {
		return fmt.Errorf("query execution failed: %w", err)
	}

	if opts.analyze {
		return writeQueryAnalyzeOutput(ctx, out, queryStr, result, plan, elapsedMs, opts.format, normFormat)
	}

	return writeFormattedQueryOutput(ctx, out, queryStr, result, ast, opts.format, normFormat, opts.visualize)
}

func writeQueryExplainOutput(ctx context.Context, out io.Writer, idx *traversal.GraphIndex, ast *traversal.QueryAST, queryStr, format, normFormat string) error {
	plan, planErr := PlanIndexedQuery(idx, ast)
	if planErr != nil {
		return planErr
	}
	if isPortableStreamFormat(normFormat) {
		return writeStreamExplainPlan(ctx, out, queryStr, ast, plan)
	}
	return writeExplainPlan(out, plan, format)
}

func writeQueryAnalyzeOutput(ctx context.Context, out io.Writer, queryStr string, result *traversal.QueryResult, plan *traversal.PhysicalPlan, elapsedMs float64, format, normFormat string) error {
	rows := 0
	if result != nil {
		rows = len(result.Rows)
	}
	if isPortableStreamFormat(normFormat) {
		report := newExplainAnalyzeReport(plan, rows, elapsedMs)
		return StreamQueryResultAnalyze(ctx, out, queryStr, result, traversal.DefaultStreamChunkSize, traversal.DefaultStreamBufferCapacity, report)
	}
	return writeExplainAnalyze(out, plan, rows, elapsedMs, format)
}

func writeFormattedQueryOutput(ctx context.Context, out io.Writer, queryStr string, result *traversal.QueryResult, ast *traversal.QueryAST, format, normFormat string, visualize bool) error {
	switch normFormat {
	case "", "table":
		// handled below
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	case "yaml", "yml":
		data, err := yaml.Marshal(result)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	case "visual":
		fmt.Fprint(out, FormatVisualizer(result, ast))
		return nil
	case queryFormatStream, queryFormatEnvelope:
		return StreamQueryResult(ctx, out, queryStr, result, traversal.DefaultStreamChunkSize, traversal.DefaultStreamBufferCapacity)
	default:
		return fmt.Errorf("unsupported format %q: supported formats are table, json, yaml, visual, stream", format)
	}

	if visualize {
		fmt.Fprint(out, FormatVisualizer(result, ast))
		return nil
	}

	writeTableQueryResult(out, result)
	return nil
}

func writeTableQueryResult(out io.Writer, result *traversal.QueryResult) {
	if len(result.Rows) == 0 {
		fmt.Fprintln(out, "No matches found.")
		return
	}

	headerLine := strings.Join(result.Headers, "\t| ")
	fmt.Fprintln(out, headerLine)
	fmt.Fprintln(out, strings.Repeat("-", len(headerLine)+10))

	for _, row := range result.Rows {
		rowVals := make([]string, len(result.Headers))
		for i, h := range result.Headers {
			rowVals[i] = fmt.Sprintf("%v", row[h])
		}
		fmt.Fprintln(out, strings.Join(rowVals, "\t| "))
	}

	fmt.Fprintf(out, "\n(%d rows)\n", len(result.Rows))
}

func collectPatternKinds(patterns []traversal.PathPattern, kindsSet map[string]struct{}) bool {
	for _, p := range patterns {
		for _, node := range p.Nodes {
			if node.Kind == "" {
				return false
			}
			kindsSet[node.Kind] = struct{}{}
		}
	}
	return true
}

func extractTargetKinds(ast *traversal.QueryAST) []string {
	if ast == nil || len(ast.Patterns) == 0 {
		return nil
	}
	kindsSet := make(map[string]struct{})
	if !collectQueryKinds(ast, kindsSet) {
		return nil // Wildcard match requires scanning all kinds
	}
	return strutil.SortedMapKeys(kindsSet, true)
}

func collectQueryKinds(ast *traversal.QueryAST, kindsSet map[string]struct{}) bool {
	if ast == nil {
		return true
	}
	if !collectPatternKinds(ast.Patterns, kindsSet) || !collectPatternKinds(ast.OptionalPatterns, kindsSet) {
		return false
	}
	for _, arm := range ast.Union {
		if !collectQueryKinds(arm, kindsSet) {
			return false
		}
	}
	return true
}

var defaultQueryKinds = []string{
	kindnames.Goal,
	kindnames.Milestone,
	kindnames.PriorityPlan,
	kindnames.Workstream,
	kindnames.BacklogItem,
	kindnames.Requirement,
	kindnames.Criteria,
	kindnames.TestCase,
	kindnames.Policy,
	kindnames.Persona,
	kindnames.PromptTemplate,
	kindnames.AuditEvent,
	kindnames.TechnicalDebt,
}

func collectExplicitPatternKinds(patterns []traversal.PathPattern, kindsSet map[string]struct{}) {
	for _, p := range patterns {
		for _, node := range p.Nodes {
			if node.Kind == "" {
				continue
			}
			kindsSet[node.Kind] = struct{}{}
		}
	}
}

func collectExplicitQueryKinds(ast *traversal.QueryAST, kindsSet map[string]struct{}) {
	if ast == nil {
		return
	}
	collectExplicitPatternKinds(ast.Patterns, kindsSet)
	collectExplicitPatternKinds(ast.OptionalPatterns, kindsSet)
	for _, arm := range ast.Union {
		collectExplicitQueryKinds(arm, kindsSet)
	}
}

func extractExplicitKinds(ast *traversal.QueryAST) []string {
	if ast == nil || len(ast.Patterns) == 0 {
		return nil
	}
	kindsSet := make(map[string]struct{})
	collectExplicitQueryKinds(ast, kindsSet)
	if len(kindsSet) == 0 {
		return nil
	}
	return strutil.SortedMapKeys(kindsSet, false)
}

func validateQueryKinds(kinds []string) error {
	if len(kinds) == 0 {
		return nil
	}
	registry := objects.GetGlobalFieldRegistry()
	fallback := false
	for _, kind := range kinds {
		if queryKindKnown(registry, kind) {
			continue
		}
		if !fallback {
			// Preserve the previous fallback: when the field registry cannot
			// enumerate kinds, the built-in query kinds remain accepted.
			allKinds, err := registry.GetAllKinds()
			if err != nil || len(allKinds) == 0 {
				fallback = true
				if slices.Contains(defaultQueryKinds, kind) {
					continue
				}
			} else if slices.Contains(allKinds, kind) {
				continue
			}
		} else if slices.Contains(defaultQueryKinds, kind) {
			continue
		}
		return fmt.Errorf("unknown object kind: %s", kind)
	}
	return nil
}

// queryKindKnown checks one kind by loading only that kind's spec. The full
// field registry is loaded only when the per-kind lookup cannot decide.
func queryKindKnown(registry *objects.FieldRegistry, kind string) bool {
	if registry == nil || kind == "" {
		return false
	}
	fields, err := registry.GetFieldsForKind(kind)
	return err == nil && fields != nil && fields.Kind == kind
}

// PopulateIndexFromStorage scans known object kinds and indexes nodes and relationships.
func PopulateIndexFromStorage(ctx context.Context, proc *cli.Processor, idx *traversal.GraphIndex, targetKinds ...string) error {
	if proc == nil || proc.Storage() == nil || idx == nil {
		return nil
	}
	var kinds []string
	if len(targetKinds) > 0 {
		kinds = targetKinds
	} else {
		kinds = allQueryIndexKinds()
	}

	storageCtx := proc.StorageContext()
	for _, kind := range kinds {
		filter := storage.ListFilter{Kind: kind}
		res, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), storageCtx, filter)
		if err != nil || res == nil {
			continue
		}
		for _, obj := range res.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			if id == "" {
				continue
			}
			idx.AddNode(id, kind, obj)

			for fieldName, fieldVal := range obj {
				addFieldEdges(idx, id, fieldName, fieldVal)
			}
		}
	}
	return nil
}

func addFieldEdges(idx *traversal.GraphIndex, id, fieldName string, fieldVal any) {
	switch {
	case fieldName == "depends_on":
		addEdges(idx, id, "depends_on", fieldVal)
	case strings.HasSuffix(fieldName, "_refs"):
		addSuffixedEdges(idx, id, fieldName, "_refs", fieldVal)
	case strings.HasSuffix(fieldName, "_ref"):
		addSuffixedEdges(idx, id, fieldName, "_ref", fieldVal)
	}
}

func addSuffixedEdges(idx *traversal.GraphIndex, id, fieldName, suffix string, fieldVal any) {
	addEdges(idx, id, fieldName, fieldVal)
	if shortRel := strings.TrimSuffix(fieldName, suffix); shortRel != fieldName {
		addEdges(idx, id, shortRel, fieldVal)
	}
}

func addEdges(idx *traversal.GraphIndex, sourceID, relation string, val any) {
	switch v := val.(type) {
	case string:
		if v != "" {
			idx.AddEdge(sourceID, relation, v)
		}
	case []string:
		for _, target := range v {
			if target != "" {
				idx.AddEdge(sourceID, relation, target)
			}
		}
	case []any:
		for _, item := range v {
			if target, ok := item.(string); ok && target != "" {
				idx.AddEdge(sourceID, relation, target)
			}
		}
	}
}
