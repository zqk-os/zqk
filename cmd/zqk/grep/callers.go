package grep

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/strutil"
)

var (
	callerTableHeaders = []string{"CALLER", "KIND", "FILE", "CALLER_LINE", "CALL_LINE", "LANG", "CALL_TEXT"}
	calleeTableHeaders = []string{"CALLEE", "FILE", "LINE", "COL", "CALLER_LINE", "LANG", "SNIPPET"}
	impactTableHeaders = []string{"DEPTH", "SYMBOL", "VIA", "FILE", "LINE", "LANG", "SNIPPET"}
)

type callGraphMode string

const (
	callGraphModeNone    callGraphMode = ""
	callGraphModeCallers callGraphMode = "--callers"
	callGraphModeCallees callGraphMode = "--callees"
	callGraphModeImpact  callGraphMode = "--impact"

	formatCompact = "compact"
	formatTable   = "table"
	formatJSON    = "json"
	formatYAML    = "yaml"

	compactCharsPerToken = 4
	minImpactDepth       = 1
)

type callGraphOptions struct {
	Mode        callGraphMode
	Depth       int
	GraphFormat search.GraphFormat
	RawLangs    []string
}

type groupedCompactLine struct {
	file string
	line string
}

func splitRawLanguages(rawLangs []string) []string {
	var langs []string
	seen := make(map[string]struct{})
	for _, entry := range rawLangs {
		for _, part := range strings.Split(entry, ",") {
			lang := strings.ToLower(strings.TrimSpace(part))
			if lang == "" {
				continue
			}
			if _, exists := seen[lang]; !exists {
				seen[lang] = struct{}{}
				langs = append(langs, lang)
			}
		}
	}
	return langs
}

func extensionsForLanguages(rawLangs []string) ([]string, error) {
	return search.ExtensionsForLanguages(rawLangs)
}

func parseCallGraphOptions(cmd *cobra.Command) (callGraphOptions, error) {
	var flags clipkg.FlagBag
	callersMode := flags.Bool(cmd, "callers")
	calleesMode := flags.Bool(cmd, "callees")
	impactMode := flags.Bool(cmd, "impact")
	depth := flags.Int(cmd, "depth")
	rawGraphFormat := flags.String(cmd, "graph-format")
	rawLangs := flags.StringArray(cmd, "lang")
	if err := flags.Err(); err != nil {
		return callGraphOptions{}, err
	}

	var active []string
	if callersMode {
		active = append(active, string(callGraphModeCallers))
	}
	if calleesMode {
		active = append(active, string(callGraphModeCallees))
	}
	if impactMode {
		active = append(active, string(callGraphModeImpact))
	}
	if len(active) > 1 {
		return callGraphOptions{}, fmt.Errorf("%s cannot be combined (choose only one)", strings.Join(active, " and "))
	}

	mode := callGraphModeNone
	if len(active) == 1 {
		mode = callGraphMode(active[0])
	}

	if depth < minImpactDepth {
		return callGraphOptions{}, fmt.Errorf("--depth must be >= %d (got %d)", minImpactDepth, depth)
	}

	var graphFormat search.GraphFormat
	normGF := strings.ToLower(strings.TrimSpace(rawGraphFormat))
	if normGF != "" {
		switch search.GraphFormat(normGF) {
		case search.GraphFormatMermaid, search.GraphFormatDOT:
			graphFormat = search.GraphFormat(normGF)
		default:
			return callGraphOptions{}, fmt.Errorf("invalid --graph-format %q (supported: %s, %s)", rawGraphFormat, search.GraphFormatMermaid, search.GraphFormatDOT)
		}
		if mode == callGraphModeNone {
			return callGraphOptions{}, fmt.Errorf("--graph-format requires one of %s, %s, or %s", callGraphModeCallers, callGraphModeCallees, callGraphModeImpact)
		}
	}

	return callGraphOptions{
		Mode:        mode,
		Depth:       depth,
		GraphFormat: graphFormat,
		RawLangs:    rawLangs,
	}, nil
}

func resolveScopedPaths(engineRoot, targetPath string) []string {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" || trimmed == "." || trimmed == engineRoot {
		return nil
	}
	return []string{trimmed}
}

func runGrepCallGraph(ctx context.Context, out io.Writer, engine *search.Engine, engineRoot string, opts search.SearchOptions, cgOpts callGraphOptions, format string) error {
	switch cgOpts.Mode {
	case callGraphModeCallers:
		return runGrepCallers(ctx, out, engine, engineRoot, opts, opts.Query, format, cgOpts.GraphFormat)
	case callGraphModeCallees:
		return runGrepCallees(ctx, out, engineRoot, opts, cgOpts, format)
	case callGraphModeImpact:
		return runGrepImpact(ctx, out, engine, engineRoot, opts, cgOpts, format)
	default:
		return nil
	}
}

func runGrepCallers(ctx context.Context, out io.Writer, engine *search.Engine, engineRoot string, opts search.SearchOptions, symbol, format string, graphFormat search.GraphFormat) error {
	result, err := engine.FindCallers(opts, symbol)
	if err != nil {
		return err
	}
	count := len(result.Callers)
	recordGrepCompliance(ctx, engineRoot, opts, callGraphModeCallers, count, count, interceptor.DefaultBudgetedSearchTokens)
	if graphFormat != "" {
		return writeCallGraph(out, result.Symbol, search.EdgesFromCallers(result), graphFormat)
	}
	return renderCallerResult(out, format, opts.MaxTokens, result)
}

func runGrepCallees(ctx context.Context, out io.Writer, engineRoot string, opts search.SearchOptions, cgOpts callGraphOptions, format string) error {
	scopedPaths := resolveScopedPaths(engineRoot, opts.Path)
	result, err := findCalleesForLanguages(engineRoot, scopedPaths, opts.Query, cgOpts.RawLangs, opts.MaxMatches)
	if err != nil {
		return err
	}
	count := len(result.Callees)
	recordGrepCompliance(ctx, engineRoot, opts, callGraphModeCallees, count, count, interceptor.DefaultBudgetedSearchTokens)
	if cgOpts.GraphFormat != "" {
		return writeCallGraph(out, result.Symbol, search.EdgesFromCallees(result), cgOpts.GraphFormat)
	}
	return renderCalleeResult(out, format, opts.MaxTokens, result)
}

func findCalleesForLanguages(root string, scopedPaths []string, symbol string, rawLangs []string, maxResults int) (*search.CalleeResult, error) {
	langs := splitRawLanguages(rawLangs)
	if len(langs) <= 1 {
		lang := ""
		if len(langs) == 1 {
			lang = langs[0]
		}
		return search.FindCallees(search.CalleeOptions{
			Root:       root,
			Symbol:     symbol,
			Paths:      scopedPaths,
			Lang:       lang,
			MaxResults: maxResults,
		})
	}

	merged := &search.CalleeResult{
		Symbol:  symbol,
		Callees: []search.CalleeEntry{},
	}
	type calleeKey struct {
		file string
		line int
		name string
	}
	seenCallees := make(map[calleeKey]struct{})
	seenDefs := make(map[search.CalleeDefinition]struct{})

	for _, lang := range langs {
		partial, err := search.FindCallees(search.CalleeOptions{
			Root:   root,
			Symbol: symbol,
			Paths:  scopedPaths,
			Lang:   lang,
		})
		if err != nil {
			return nil, err
		}
		for _, def := range partial.CallerLocations {
			if _, ok := seenDefs[def]; !ok {
				seenDefs[def] = struct{}{}
				merged.CallerLocations = append(merged.CallerLocations, def)
			}
		}
		for _, entry := range partial.Callees {
			key := calleeKey{file: entry.File, line: entry.Line, name: entry.CalleeName}
			if _, ok := seenCallees[key]; !ok {
				seenCallees[key] = struct{}{}
				merged.Callees = append(merged.Callees, entry)
			}
		}
	}

	if maxResults > 0 && len(merged.Callees) > maxResults {
		merged.Callees = merged.Callees[:maxResults]
		merged.Truncated = true
	}
	return merged, nil
}

func runGrepImpact(ctx context.Context, out io.Writer, engine *search.Engine, engineRoot string, opts search.SearchOptions, cgOpts callGraphOptions, format string) error {
	impactOpts := search.ImpactOptions{
		Root:     engineRoot,
		Symbol:   opts.Query,
		Paths:    resolveScopedPaths(engineRoot, opts.Path),
		Lang:     strings.Join(splitRawLanguages(cgOpts.RawLangs), ","),
		MaxDepth: cgOpts.Depth,
		MaxNodes: opts.MaxMatches,
	}
	result, err := engine.FindImpact(impactOpts)
	if err != nil {
		return err
	}
	count := len(result.Nodes)
	recordGrepCompliance(ctx, engineRoot, opts, callGraphModeImpact, count, count, interceptor.DefaultBudgetedSearchTokens)
	if cgOpts.GraphFormat != "" {
		return writeCallGraph(out, result.RootSymbol, edgesFromImpact(result), cgOpts.GraphFormat)
	}
	return renderImpactResult(out, format, opts.MaxTokens, result)
}

func edgesFromImpact(res *search.ImpactResult) []search.CallGraphEdge {
	if res == nil || len(res.Nodes) == 0 {
		return nil
	}
	edges := make([]search.CallGraphEdge, 0, len(res.Nodes))
	for _, n := range res.Nodes {
		from := strings.TrimSpace(n.Symbol)
		to := strings.TrimSpace(n.ViaSymbol)
		if from == "" || to == "" {
			continue
		}
		edges = append(edges, search.CallGraphEdge{
			From:     from,
			To:       to,
			File:     n.File,
			Line:     n.Line,
			Language: n.Language,
		})
	}
	return edges
}

func writeCallGraph(out io.Writer, rootSymbol string, edges []search.CallGraphEdge, graphFormat search.GraphFormat) error {
	rendered, err := search.RenderCallGraph(rootSymbol, edges, graphFormat)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, rendered)
	return err
}

// tableCells splits cells on embedded tabs, which text/tabwriter treated as
// column breaks, so source snippets keep their historical table layout.
func tableCells(cells ...string) []string {
	return strings.Split(strings.Join(cells, "\t"), "\t")
}

func writeTable(out io.Writer, headers []string, rows [][]string) error {
	if len(rows) == 0 {
		return nil
	}
	body := make([][]string, len(rows))
	for i, row := range rows {
		body[i] = tableCells(row...)
	}
	return strutil.Table{Headers: headers, Rows: body}.Render(out)
}

func writeGroupedCompact(out io.Writer, maxTokens int, items []groupedCompactLine, totalCount int, itemLabel string, truncatedByLimit bool) error {
	if len(items) == 0 {
		return nil
	}

	fileOrder := make([]string, 0, len(items))
	byFile := make(map[string][]string)
	for _, item := range items {
		if _, seen := byFile[item.file]; !seen {
			fileOrder = append(fileOrder, item.file)
		}
		byFile[item.file] = append(byFile[item.file], item.line)
	}

	var (
		b         strings.Builder
		shown     int
		budgetHit bool
		maxChars  = maxTokens * compactCharsPerToken
	)

	for _, file := range fileOrder {
		header := file + "\n"
		headerWritten := false
		for _, line := range byFile[file] {
			addLen := len(line)
			if !headerWritten {
				addLen += len(header)
			}
			if maxChars > 0 && shown > 0 && b.Len()+addLen > maxChars {
				budgetHit = true
				break
			}
			if !headerWritten {
				b.WriteString(header)
				headerWritten = true
			}
			b.WriteString(line)
			shown++
		}
		if budgetHit {
			break
		}
	}

	if budgetHit {
		fmt.Fprintf(&b, "# ... truncated (showing %d of %d %s; max_tokens)\n", shown, totalCount, itemLabel)
	} else if truncatedByLimit || totalCount > shown {
		fmt.Fprintf(&b, "# ... truncated (showing %d of %d %s; max_matches)\n", shown, totalCount, itemLabel)
	}

	_, err := io.WriteString(out, b.String())
	return err
}

func renderCallerResult(out io.Writer, format string, maxTokens int, result *search.CallerResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case formatCompact:
		if result == nil || len(result.Callers) == 0 {
			return nil
		}
		items := make([]groupedCompactLine, 0, len(result.Callers))
		for _, c := range result.Callers {
			items = append(items, groupedCompactLine{
				file: c.File,
				line: fmt.Sprintf("  [%s] %s (%s:%d) -> L%d: %s\n",
					c.CallerKind, c.CallerName, c.File, c.CallerLine, c.CallLine, c.CallText),
			})
		}
		return writeGroupedCompact(out, maxTokens, items, result.TotalCalls, "callers", false)
	case formatTable:
		if result == nil || len(result.Callers) == 0 {
			return nil
		}
		rows := make([][]string, 0, len(result.Callers))
		for _, c := range result.Callers {
			rows = append(rows, []string{
				c.CallerName, c.CallerKind, c.File,
				strconv.Itoa(c.CallerLine), strconv.Itoa(c.CallLine),
				c.Language, c.CallText,
			})
		}
		return writeTable(out, callerTableHeaders, rows)
	case formatJSON:
		return cli.WriteJSON(out, result)
	case formatYAML:
		return cli.WriteYAML(out, result)
	default:
		if result == nil || len(result.Callers) == 0 {
			return nil
		}
		for _, c := range result.Callers {
			fmt.Fprintf(out, "%s:%d: [%s] %s (call L%d): %s\n",
				c.File, c.CallerLine, c.CallerKind, c.CallerName, c.CallLine, c.CallText)
		}
		return nil
	}
}

func renderCalleeResult(out io.Writer, format string, maxTokens int, result *search.CalleeResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case formatCompact:
		if result == nil || len(result.Callees) == 0 {
			return nil
		}
		items := make([]groupedCompactLine, 0, len(result.Callees))
		for _, c := range result.Callees {
			items = append(items, groupedCompactLine{
				file: c.File,
				line: fmt.Sprintf("  -> %s (L%d:%d) [%s]: %s\n",
					c.CalleeName, c.Line, c.Column, c.Language, c.Snippet),
			})
		}
		return writeGroupedCompact(out, maxTokens, items, len(result.Callees), "callees", result.Truncated)
	case formatTable:
		if result == nil || len(result.Callees) == 0 {
			return nil
		}
		rows := make([][]string, 0, len(result.Callees))
		for _, c := range result.Callees {
			rows = append(rows, []string{
				c.CalleeName, c.File,
				strconv.Itoa(c.Line), strconv.Itoa(c.Column), strconv.Itoa(c.CallerLine),
				c.Language, c.Snippet,
			})
		}
		return writeTable(out, calleeTableHeaders, rows)
	case formatJSON:
		return cli.WriteJSON(out, result)
	case formatYAML:
		return cli.WriteYAML(out, result)
	default:
		if result == nil || len(result.Callees) == 0 {
			return nil
		}
		for _, c := range result.Callees {
			fmt.Fprintf(out, "%s:%d:%d: -> %s [%s]: %s\n",
				c.File, c.Line, c.Column, c.CalleeName, c.Language, c.Snippet)
		}
		return nil
	}
}

func renderImpactResult(out io.Writer, format string, maxTokens int, result *search.ImpactResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case formatCompact:
		if result == nil || len(result.Nodes) == 0 {
			return nil
		}
		items := make([]groupedCompactLine, 0, len(result.Nodes))
		for _, n := range result.Nodes {
			items = append(items, groupedCompactLine{
				file: n.File,
				line: fmt.Sprintf("  [depth %d] %s -> %s (L%d) [%s]: %s\n",
					n.Depth, n.Symbol, n.ViaSymbol, n.Line, n.Language, n.Snippet),
			})
		}
		return writeGroupedCompact(out, maxTokens, items, len(result.Nodes), "impacted symbols", result.Truncated)
	case formatTable:
		if result == nil || len(result.Nodes) == 0 {
			return nil
		}
		rows := make([][]string, 0, len(result.Nodes))
		for _, n := range result.Nodes {
			rows = append(rows, []string{
				strconv.Itoa(n.Depth), n.Symbol, n.ViaSymbol,
				n.File, strconv.Itoa(n.Line), n.Language, n.Snippet,
			})
		}
		return writeTable(out, impactTableHeaders, rows)
	case formatJSON:
		return cli.WriteJSON(out, result)
	case formatYAML:
		return cli.WriteYAML(out, result)
	default:
		if result == nil || len(result.Nodes) == 0 {
			return nil
		}
		for _, n := range result.Nodes {
			fmt.Fprintf(out, "%s:%d: [depth %d] %s -> %s [%s]: %s\n",
				n.File, n.Line, n.Depth, n.Symbol, n.ViaSymbol, n.Language, n.Snippet)
		}
		return nil
	}
}
