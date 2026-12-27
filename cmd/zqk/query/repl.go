package query

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/traversal"
)

const initQueryScannerBufBytes = 64 * 1024

type replSession struct {
	cmd           *cobra.Command
	proc          *cli.Processor
	out           io.Writer
	errOut        io.Writer
	idx           *traversal.GraphIndex
	queryBuffer   strings.Builder
	visualizeMode bool
	currentFormat string
	lastPlan      *traversal.PhysicalPlan
	lastRows      int
	lastElapsedMs float64
}

func newREPLSession(cmd *cobra.Command, proc *cli.Processor, defaultVisualize bool) *replSession {
	currentFormat := "table"
	if defaultVisualize {
		currentFormat = "visual"
	}
	return &replSession{
		cmd:           cmd,
		proc:          proc,
		out:           cmd.OutOrStdout(),
		errOut:        cmd.ErrOrStderr(),
		idx:           traversal.NewGraphIndex(),
		visualizeMode: defaultVisualize,
		currentFormat: currentFormat,
	}
}

func (s *replSession) populateIndex(ctx context.Context, startMsg, doneFormat string) {
	fmt.Fprintln(s.out, startMsg)
	s.idx = traversal.NewGraphIndex()
	indexStart := time.Now()
	if s.proc != nil && s.proc.Storage() != nil {
		if err := PopulateIndexFromStorage(ctx, s.proc, s.idx); err != nil {
			fmt.Fprintf(s.errOut, strutil.GlyphWarning+" Indexing warning: %v\n", err)
		}
	}
	fmt.Fprintf(s.out, doneFormat, len(s.idx.GetAllNodeIDs()), time.Since(indexStart).Round(time.Millisecond))
}

func (s *replSession) resetLastPlan() {
	s.lastPlan = nil
	s.lastRows = 0
	s.lastElapsedMs = 0
}

func (s *replSession) toggleVisualize(cmdParts []string) {
	if len(cmdParts) > 1 {
		switch strings.ToLower(cmdParts[1]) {
		case "on", "true", "1", "yes":
			s.visualizeMode = true
		case "off", "false", "0", "no":
			s.visualizeMode = false
		default:
			s.visualizeMode = !s.visualizeMode
		}
	} else {
		s.visualizeMode = !s.visualizeMode
	}
	if s.visualizeMode {
		s.currentFormat = "visual"
		fmt.Fprintln(s.out, "Graph path visualizer mode enabled.")
		return
	}
	s.currentFormat = "table"
	fmt.Fprintln(s.out, "Graph path visualizer mode disabled (tabular output active).")
}

func (s *replSession) handleFormatMeta(cmdParts []string) {
	if len(cmdParts) <= 1 {
		fmt.Fprintf(s.out, "Current format: %s (visualize=%v)\n", s.currentFormat, s.visualizeMode)
		return
	}
	fmtChoice := strings.ToLower(cmdParts[1])
	switch fmtChoice {
	case "table", "json", "visual", "stream", "envelope":
		if fmtChoice == "envelope" {
			fmtChoice = "stream"
		}
		s.currentFormat = fmtChoice
		s.visualizeMode = (fmtChoice == "visual")
		fmt.Fprintf(s.out, "Output format set to: %s\n", s.currentFormat)
	default:
		fmt.Fprintln(s.errOut, "Unknown format. Supported: table, json, visual, stream")
	}
}

func (s *replSession) handleExplainMeta(cmdParts []string, analyze bool) {
	if s.lastPlan == nil {
		if analyze {
			fmt.Fprintln(s.errOut, "No physical plan available. Run a successful ZPARQL query first, then .explain-analyze.")
		} else {
			fmt.Fprintln(s.errOut, "No physical plan available. Run a successful ZPARQL query first, then .explain.")
		}
		return
	}
	explainFmt := s.currentFormat
	if len(cmdParts) > 1 {
		explainFmt = strings.ToLower(cmdParts[1])
	}
	if analyze {
		if err := writeExplainAnalyze(s.out, s.lastPlan, s.lastRows, s.lastElapsedMs, explainFmt); err != nil {
			fmt.Fprintf(s.errOut, strutil.GlyphFailureEmoji+" Explain Analyze Error: %v\n\n", err)
		}
		return
	}
	if err := writeExplainPlan(s.out, s.lastPlan, explainFmt); err != nil {
		fmt.Fprintf(s.errOut, strutil.GlyphFailureEmoji+" Explain Error: %v\n\n", err)
	}
}

// handleMetaCommand processes dot-prefixed REPL commands.
// It returns (exitREPL, continueLoop).
func (s *replSession) handleMetaCommand(line string) (bool, bool) {
	cmdParts := strings.Fields(line)
	metaCmd := strings.ToLower(cmdParts[0])

	switch metaCmd {
	case ".exit", ".quit", ".q":
		fmt.Fprintln(s.out, "Exiting ZPARQL console. Goodbye!")
		return true, true
	case ".help", ".h", "?":
		printREPLHelp(s.out)
	case ".kinds":
		printIndexedKinds(s.out, s.idx)
	case ".tables", ".relations", ".edges":
		printIndexedRelations(s.out, s.idx)
	case ".schema":
		targetKind := ""
		if len(cmdParts) > 1 {
			targetKind = cmdParts[1]
		}
		printSchemaInfo(s.out, targetKind)
	case ".clear":
		s.queryBuffer.Reset()
		fmt.Fprintln(s.out, "Query buffer cleared.")
	case ".visualize":
		s.toggleVisualize(cmdParts)
	case ".format":
		s.handleFormatMeta(cmdParts)
	case ".refresh", ".reload":
		s.populateIndex(s.cmd.Context(), "⚡ Refreshing knowledge kernel graph from storage...", strutil.GlyphSuccess+" Re-indexed %d node(s) (%v).\n")
	case ".explain":
		s.handleExplainMeta(cmdParts, false)
	case ".explain-analyze":
		s.handleExplainMeta(cmdParts, true)
	case ".run":
		if s.queryBuffer.Len() == 0 {
			fmt.Fprintln(s.errOut, "Query buffer is empty.")
			return false, true
		}
		return false, false
	default:
		fmt.Fprintf(s.errOut, "Unknown meta-command %q. Type .help for available commands.\n", metaCmd)
	}
	return false, true
}

func (s *replSession) executeBufferedQuery(rawQuery string) {
	cleanQuery := strings.TrimSpace(strings.TrimSuffix(rawQuery, ";"))
	if cleanQuery == "" {
		return
	}
	execStart := time.Now()
	ast, err := traversal.ParseZPARQL(rawQuery)
	if err != nil {
		s.resetLastPlan()
		fmt.Fprintf(s.errOut, strutil.GlyphFailureEmoji+" ZPARQL Syntax Error: %v\n\n", err)
		return
	}
	if err := validateQueryKinds(extractExplicitKinds(ast)); err != nil {
		s.resetLastPlan()
		fmt.Fprintf(s.errOut, strutil.GlyphFailureEmoji+" Execution Error: %v\n\n", err)
		return
	}

	result, plan, err := ExecuteIndexedQuery(s.cmd.Context(), s.idx, ast)
	execDuration := time.Since(execStart)
	if err != nil {
		s.resetLastPlan()
		fmt.Fprintf(s.errOut, strutil.GlyphFailureEmoji+" Execution Error: %v\n\n", err)
		return
	}

	s.lastPlan = plan
	s.lastRows = 0
	if result != nil {
		s.lastRows = len(result.Rows)
	}
	s.lastElapsedMs = float64(execDuration.Microseconds()) / 1000.0
	renderQueryResult(s.out, result, ast, s.currentFormat, cleanQuery, execDuration)
}

// RunInteractiveREPL starts an interactive ZPARQL query console.
func RunInteractiveREPL(cmd *cobra.Command, proc *cli.Processor, defaultVisualize bool) error {
	session := newREPLSession(cmd, proc, defaultVisualize)
	printREPLBanner(session.out)

	ctx := concurrency.ContextOrBackground(cmd.Context())
	session.populateIndex(ctx, "⚡ Indexing knowledge kernel graph from storage...", strutil.GlyphSuccess+" Indexed %d node(s) across kernel entities (%v).\n\n")

	scanner := bufio.NewScanner(cmd.InOrStdin())
	scanner.Buffer(make([]byte, 0, initQueryScannerBufBytes), maxQueryInputBytes)

	for {
		if session.queryBuffer.Len() == 0 {
			fmt.Fprint(session.out, "zparql> ")
		} else {
			fmt.Fprint(session.out, "   ...> ")
		}

		if !scanner.Scan() {
			break
		}

		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, ".") {
			exit, skip := session.handleMetaCommand(line)
			if exit {
				return nil
			}
			if skip {
				continue
			}
		}

		if metaCmd := strings.ToLower(strings.Fields(line)[0]); metaCmd != ".run" {
			if session.queryBuffer.Len() > 0 {
				session.queryBuffer.WriteString(" ")
			}
			session.queryBuffer.WriteString(line)
		}

		rawQuery := strings.TrimSpace(session.queryBuffer.String())
		if strings.HasSuffix(rawQuery, ";") || strings.HasPrefix(line, ".run") {
			session.executeBufferedQuery(rawQuery)
			session.queryBuffer.Reset()
		}
	}

	if err := scanner.Err(); err != nil && err != io.EOF {
		return fmt.Errorf("error reading interactive input: %w", err)
	}

	return nil
}

func printREPLBanner(w io.Writer) {
	fmt.Fprintln(w, "╔════════════════════════════════════════════════════════════════════════════╗")
	fmt.Fprintln(w, "║                 ZPARQL Interactive Graph Query Console                     ║")
	fmt.Fprintln(w, "║      Type ZPARQL queries ending with a semicolon (;).                      ║")
	fmt.Fprintln(w, "║      Type .help for commands, .kinds for ontology nodes, .exit to quit.    ║")
	fmt.Fprintln(w, "╚════════════════════════════════════════════════════════════════════════════╝")
	fmt.Fprintln(w)
}

func printREPLHelp(w io.Writer) {
	fmt.Fprintln(w, "\nAvailable Meta-Commands:")
	fmt.Fprintln(w, "  .help, .h            Show this help guide")
	fmt.Fprintln(w, "  .kinds               List all indexed object kinds and node counts")
	fmt.Fprintln(w, "  .tables, .edges      List graph relationships and edge counts")
	fmt.Fprintln(w, "  .schema [kind]       Display schema definition and fields for an object kind")
	fmt.Fprintln(w, "  .visualize [on|off]  Toggle graph path visualizer mode")
	fmt.Fprintln(w, "  .format [fmt]        Set output format (table, json, visual, stream)")
	fmt.Fprintln(w, "  .refresh             Re-index knowledge kernel storage graph")
	fmt.Fprintln(w, "  .explain [fmt]       Project last QueryPlanner PhysicalPlan (json/yaml/table)")
	fmt.Fprintln(w, "  .explain-analyze [fmt]  Project last plan + rows_returned/elapsed_ms (json/yaml/table)")
	fmt.Fprintln(w, "  .clear               Clear current multi-line query buffer")
	fmt.Fprintln(w, "  .exit, .quit, .q     Exit interactive REPL")
	fmt.Fprintln(w, "\nExample ZPARQL Queries:")
	fmt.Fprintln(w, "  MATCH (b:backlog_item) RETURN b.id, b.status LIMIT 5;")
	fmt.Fprintln(w, "  MATCH (g:goal) WHERE g.status == 'active' RETURN g.id, g.title;")
	fmt.Fprintln(w, "  MATCH (b:backlog_item)-[:requirement_refs]->(r:requirement)-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, r.id AS req, c.title AS criterion;")
	fmt.Fprintln(w, "  MATCH (b:backlog_item) RETURN count(*);")
	fmt.Fprintln(w)
}

func printIndexedKinds(w io.Writer, idx *traversal.GraphIndex) {
	if idx == nil {
		fmt.Fprintln(w, "Graph index uninitialized.")
		return
	}
	allKinds := make([]string, 0)
	for _, id := range idx.GetAllNodeIDs() {
		if node, ok := idx.GetNode(id); ok {
			if k := objects.GetString(node, "kind"); k != "" {
				allKinds = append(allKinds, k)
			}
		}
	}
	kindCounts := make(map[string]int)
	for _, k := range allKinds {
		kindCounts[k]++
	}
	sortedKinds := make([]string, 0, len(kindCounts))
	for k := range kindCounts {
		sortedKinds = append(sortedKinds, k)
	}
	sort.Strings(sortedKinds)

	fmt.Fprintln(w, "\nIndexed Object Kinds:")
	fmt.Fprintln(w, "KIND\t\t\t\tCOUNT")
	fmt.Fprintln(w, "----------------------------------------------------")
	for _, k := range sortedKinds {
		fmt.Fprintf(w, "%-30s\t%d\n", k, kindCounts[k])
	}
	fmt.Fprintf(w, "\n(%d unique kinds, %d total nodes)\n\n", len(sortedKinds), len(allKinds))
}

func printIndexedRelations(w io.Writer, idx *traversal.GraphIndex) {
	if idx == nil {
		fmt.Fprintln(w, "Graph index uninitialized.")
		return
	}
	fmt.Fprintln(w, "\nIndexed Graph Relationships & Edges:")
	fmt.Fprintln(w, "Common Traversal Edges: priority_plan_ref, criteria_refs, requirement_refs, milestone_refs, depends_on, persona_refs, goal_refs")
	fmt.Fprintln(w, "Example: MATCH (b:backlog_item)-[:requirement_refs]->(r:requirement)-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, r.id AS req, c.title AS criterion;")
	fmt.Fprintln(w)
}

func printSchemaInfo(w io.Writer, kind string) {
	registry := objects.GetGlobalFieldRegistry()
	loadErr := registry.LoadFields()

	if kind == "" {
		allKinds, err := registry.GetAllKinds()
		if err != nil {
			fmt.Fprintf(w, "Failed to load kinds: %v\n", err)
			return
		}
		if len(allKinds) == 0 && loadErr != nil {
			fmt.Fprintf(w, "Failed to load kinds: %v\n", loadErr)
			return
		}
		sort.Strings(allKinds)
		fmt.Fprintln(w, "Available Schemas: Use '.schema <kind>' to inspect fields.")
		fmt.Fprintf(w, "%s\n\n", strings.Join(allKinds, ", "))
		return
	}

	kindFields, err := registry.GetFieldsForKind(kind)
	if err != nil || kindFields == nil || len(kindFields.AllFields) == 0 {
		fmt.Fprintf(w, "No schema fields found for kind %q.\n\n", kind)
		return
	}

	fmt.Fprintf(w, "\nSchema Fields for %q (%d fields):\n", kind, len(kindFields.AllFields))
	for _, info := range kindFields.AllFields {
		reqStr := ""
		if info.Required {
			reqStr = " [REQUIRED]"
		}
		fmt.Fprintf(w, "  %-25s %-15s%s\n", info.Name, info.Type, reqStr)
	}
	fmt.Fprintln(w)
}

func renderQueryResult(w io.Writer, result *traversal.QueryResult, ast *traversal.QueryAST, format string, queryText string, elapsed time.Duration) {
	if strings.EqualFold(format, "json") {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			fmt.Fprintf(w, strutil.GlyphFailureEmoji+" JSON Encode Error: %v\n", err)
		}
		return
	}

	if strings.EqualFold(format, "visual") {
		fmt.Fprint(w, FormatVisualizer(result, ast))
		fmt.Fprintf(w, "Query executed in %v\n\n", elapsed.Round(time.Microsecond))
		return
	}

	if strings.EqualFold(format, "stream") || strings.EqualFold(format, "envelope") {
		if err := StreamQueryResult(context.Background(), w, queryText, result, traversal.DefaultStreamChunkSize, traversal.DefaultStreamBufferCapacity); err != nil {
			fmt.Fprintf(w, strutil.GlyphFailureEmoji+" Stream Error: %v\n", err)
		}
		return
	}

	// Tabular format
	if len(result.Rows) == 0 {
		fmt.Fprintf(w, "No matches found. (0 rows in %v)\n\n", elapsed.Round(time.Microsecond))
		return
	}

	headerLine := strings.Join(result.Headers, "\t| ")
	fmt.Fprintln(w, headerLine)
	fmt.Fprintln(w, strings.Repeat("-", len(headerLine)+10))

	for _, row := range result.Rows {
		rowVals := make([]string, len(result.Headers))
		for i, h := range result.Headers {
			rowVals[i] = fmt.Sprintf("%v", row[h])
		}
		fmt.Fprintln(w, strings.Join(rowVals, "\t| "))
	}

	fmt.Fprintf(w, "\n(%d rows in %v)\n\n", len(result.Rows), elapsed.Round(time.Microsecond))
}
