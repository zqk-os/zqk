package grep

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	filesTableHeaders    = []string{"FILE"}
	countTableHeaders    = []string{"FILE", "COUNT"}
	matchTableHeaders    = []string{"FILE", "LINE", "COL", "SYMBOL", "LINE_CONTENT"}
	refMatchTableHeaders = []string{"ROLE", "FILE", "LINE", "CONTEXT", "LINE_CONTENT"}
)

const (
	errQueryRequired = "search query required (e.g. zqk grep 'pattern')"
	fmtTextNormal    = "%s:%d:%d: %s\n"
	fmtTextSymbol    = "%s:%d:%d: [%s] %s%s: %s\n"
)

// NewGrepCmd creates the 'zqk grep' command for native in-process code search.
func NewGrepCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"In-process trigram and polyglot AST code search",
		"In-process pure-Go code search engine with trigram indexing, polyglot AST structural queries (Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript, Vue.js, React, Shell, Ruby), token-budgeted compact and JSON output, and pilot ROI compliance scorecards.",
		"",
		"Executes indexed trigram and polyglot AST code searches without external ripgrep/tgrep binaries.",
		"Supports regular expression, literal text, trigram indexing, and polyglot AST symbol queries (functions, methods, structs, classes, interfaces, traits, enums).",
	).
		AddExample("Literal search", "%s grep 'MaterializedView'").
		AddExample("Case-insensitive search", "%s grep -i 'wal_subscriber'").
		AddExample("Regex search", "%s grep -e 'func.*Start\\('").
		AddExample("Polyglot AST search for structs/classes", "%s grep --ast --kind struct").
		AddExample("Polyglot AST search for methods on a receiver/class", "%s grep --ast --recv Engine").
		AddExample("Cross-file symbol definitions and references", "%s grep --refs Engine -f compact").
		AddExample("Find 1-hop callers of a symbol across polyglot AST languages", "%s grep --callers Start -f compact").
		AddExample("Find 1-hop outgoing callees of a symbol across polyglot AST languages", "%s grep --callees BootAll -f compact").
		AddExample("Compute multi-hop transitive caller impact graph", "%s grep --impact Start --depth 2 -f json").
		AddExample("Render call/impact graph as Mermaid or Graphviz DOT", "%s grep --impact Start --depth 2 --graph-format mermaid").
		AddExample("Compact token-budgeted output for AI agents", "%s grep 'error' --max-tokens 2000 -f compact").
		AddExample("Token-budgeted JSON output for structured parsing", "%s grep 'error' --max-tokens 2000 -f json").
		AddExample("List unique file paths containing matches", "%s grep -l 'Engine'").
		AddExample("Count matches per file without emitting match lines", "%s grep -c 'Engine'").
		AddExample("Exclude test files from search", "%s grep 'Engine' --exclude '*_test.go'").
		AddExample("Restrict search to test files only", "%s grep 'Engine' --include '*_test.go'").
		AddExample("Polyglot symbol-index coverage telemetry", "%s grep --stats").
		AddExample("Per-language symbol-index telemetry in JSON", "%s grep --stats --stats-lang go,python -f json").
		AddExample("Pilot ROI compliance & token savings scorecard", "%s grep --roi").
		AddExample("Rebuild persistent index cache", "%s grep --reindex")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewGrepCommandBuilder(), &cobra.Command{
		Use:     "grep [query] [path]",
		Aliases: []string{"zgrep"},
		Short:   "In-process trigram and AST code search",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGrepExecution(cmd, args)
		},
	})

	if astFlag := cmd.Flags().Lookup("ast"); astFlag != nil {
		astFlag.Usage = "Enable polyglot AST structural query mode (Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript, Vue.js, React, Shell, Ruby)"
	}
	helpBuilder.ApplyToCommand(cmd)
	if fmtFlag := cmd.Flags().Lookup("format"); fmtFlag != nil {
		fmtFlag.Usage = "Output format: lines, compact, table, json, yaml"
	}
	cmd.Flags().Bool("compact", false, "Shorthand for --format compact (file-grouped output without JSON envelope)")
	cmd.Flags().BoolP("files-with-matches", "l", false, "Print only unique file paths containing at least one match")
	cmd.Flags().BoolP("count", "c", false, "Print per-file match counts without emitting matching lines")
	cmd.Flags().Bool("vendor", false, "Include vendor directories in search")
	cmd.Flags().Bool("no-ignore", false, "Do not respect .gitignore files")
	cmd.Flags().StringArray("include", nil, "Restrict search to files matching glob pattern (repeatable or comma-separated, e.g. --include '*_test.go' --include 'docs/*')")
	cmd.Flags().StringArray("exclude", nil, "Exclude files or directories matching glob pattern (repeatable or comma-separated, e.g. --exclude '*_test.go' --exclude 'docs/*')")
	cmd.Flags().Bool("roi", false, "Display zgrep compliance ratio and estimated token savings ROI scorecard")
	cmd.Flags().Float64("min-compliance", 0, "With --roi, fail closed if zgrep compliance ratio is below this percentage (0-100)")
	cmd.Flags().StringSlice("repos", nil, "With --roi, aggregate compliance telemetry across multiple repository root paths")
	cmd.Flags().String("since", "", "With --roi, filter telemetry to events within a rolling window (e.g. 7d, 24h, or RFC3339 timestamp)")
	cmd.Flags().Bool("bench", false, "Run instant in-process self-benchmark comparing raw search vs. token-budgeted zgrep on this repo")
	cli.ConfigureRequirements(cmd, false, false)
	return cmd
}

func parseGrepOptions(cmd *cobra.Command, args []string) (search.SearchOptions, bool, string, error) {
	var flags clipkg.FlagBag
	ignoreCase := flags.Bool(cmd, "ignore-case")
	useRegex := flags.Bool(cmd, "regex")
	wordRegexp := flags.Bool(cmd, "word-regexp")
	astMode := flags.Bool(cmd, "ast")
	astKind := flags.String(cmd, "kind")
	astReceiver := flags.String(cmd, "recv")
	refsSymbol := flags.String(cmd, "refs")
	rawLangs := flags.StringArray(cmd, "lang")
	contextLines := flags.Int(cmd, "context")
	maxCount := flags.Int(cmd, "max-count")
	maxTokens := flags.Int(cmd, "max-tokens")
	rawExts := flags.StringArray(cmd, "ext")
	rawIncludes := flags.StringArray(cmd, "include")
	rawExcludes := flags.StringArray(cmd, "exclude")
	useIndex := flags.Bool(cmd, "use-index")
	reindex := flags.Bool(cmd, "reindex")
	includeHidden := flags.Bool(cmd, "hidden")
	noIgnore := flags.Bool(cmd, "no-ignore")
	includeVendor := flags.Bool(cmd, "vendor")
	filesWithMatches := flags.Bool(cmd, "files-with-matches")
	countMode := flags.Bool(cmd, "count")
	pathFlag := flags.String(cmd, "path")
	format := flags.String(cmd, "format")
	compact := flags.Bool(cmd, "compact")
	if err := flags.Err(); err != nil {
		return search.SearchOptions{}, false, "", err
	}
	if maxTokens < 0 {
		return search.SearchOptions{}, false, "", fmt.Errorf("--max-tokens must be >= 0 (got %d)", maxTokens)
	}
	cgOpts, err := parseCallGraphOptions(cmd)
	if err != nil {
		return search.SearchOptions{}, false, "", err
	}
	if err := validateGrepSummaryFlags(filesWithMatches, countMode, cgOpts.Mode); err != nil {
		return search.SearchOptions{}, false, "", err
	}
	if compact && (strings.TrimSpace(format) == "" || strings.EqualFold(strings.TrimSpace(format), "lines")) {
		format = "compact"
	}

	refsChanged := cmd.Flags().Changed("refs")
	if cgOpts.Mode != callGraphModeNone && refsChanged {
		return search.SearchOptions{}, false, "", fmt.Errorf("%s cannot be combined with --refs", cgOpts.Mode)
	}
	refsSymbol = strings.TrimSpace(refsSymbol)
	if refsChanged && refsSymbol == "" {
		return search.SearchOptions{}, false, "", fmt.Errorf("symbol name required for --refs (e.g. %s)", paths.CLIUsage("grep --refs Engine"))
	}

	fileExts, extErr := collectGrepExtensions(rawExts, rawLangs)
	if extErr != nil {
		return search.SearchOptions{}, false, "", extErr
	}
	includePatterns := collectGrepGlobs(rawIncludes)
	excludePatterns := collectGrepGlobs(rawExcludes)

	query, searchPath, targetErr := resolveGrepTarget(args, pathFlag, cgOpts.Mode, refsChanged, astMode, astKind, astReceiver, reindex)
	if targetErr != nil {
		return search.SearchOptions{}, false, "", targetErr
	}

	mode, effectiveMaxTokens, normalizedFormat := resolveGrepModeAndTokens(refsChanged, astMode, astKind, astReceiver, maxTokens, format)

	opts := search.SearchOptions{
		Query:            query,
		Path:             searchPath,
		Mode:             mode,
		CaseInsensitive:  ignoreCase,
		Regex:            useRegex,
		WordMatch:        wordRegexp,
		ASTKind:          astKind,
		ASTReceiver:      astReceiver,
		RefsSymbol:       refsSymbol,
		FileExtensions:   fileExts,
		IncludePatterns:  includePatterns,
		ExcludePatterns:  excludePatterns,
		MaxMatches:       maxCount,
		MaxTokens:        effectiveMaxTokens,
		ContextLines:     contextLines,
		IncludeHidden:    includeHidden,
		NoIgnore:         noIgnore,
		IncludeVendor:    includeVendor,
		FilesWithMatches: filesWithMatches,
		Count:            countMode,
		UseIndex:         useIndex,
		OutputFormat:     normalizedFormat,
	}

	return opts, reindex, format, nil
}

func resolveGrepModeAndTokens(refsChanged, astMode bool, astKind, astReceiver string, maxTokens int, format string) (search.Mode, int, string) {
	mode := search.ModeText
	switch {
	case refsChanged:
		mode = search.ModeRefs
	case astMode || astKind != "" || astReceiver != "":
		mode = search.ModeAST
	}
	effectiveMaxTokens := maxTokens
	normalizedFormat := strings.ToLower(strings.TrimSpace(format))
	if effectiveMaxTokens <= 0 && (normalizedFormat == "compact" || normalizedFormat == "json" || normalizedFormat == "jsonl") {
		effectiveMaxTokens = search.DefaultMaxTokens
	}
	return mode, effectiveMaxTokens, normalizedFormat
}

func validateGrepSummaryFlags(filesWithMatches, countMode bool, cgMode callGraphMode) error {
	if filesWithMatches && countMode {
		return fmt.Errorf("-l/--files-with-matches and -c/--count cannot be combined; choose one")
	}
	if filesWithMatches && cgMode != callGraphModeNone {
		return fmt.Errorf("%s cannot be combined with -l/--files-with-matches", cgMode)
	}
	if countMode && cgMode != callGraphModeNone {
		return fmt.Errorf("%s cannot be combined with -c/--count", cgMode)
	}
	return nil
}

func collectGrepExtensions(rawExts, rawLangs []string) ([]string, error) {
	var fileExts []string
	for _, e := range rawExts {
		for _, part := range strings.Split(e, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				fileExts = append(fileExts, part)
			}
		}
	}
	langExts, err := extensionsForLanguages(rawLangs)
	if err != nil {
		return nil, err
	}
	return append(fileExts, langExts...), nil
}

func collectGrepGlobs(rawPatterns []string) []string {
	var patterns []string
	for _, entry := range rawPatterns {
		for _, part := range strings.Split(entry, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				patterns = append(patterns, part)
			}
		}
	}
	return patterns
}

func resolveGrepTarget(args []string, pathFlag string, cgMode callGraphMode, refsChanged, astMode bool, astKind, astReceiver string, reindex bool) (string, string, error) {
	switch {
	case cgMode != callGraphModeNone:
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return "", "", fmt.Errorf("symbol name required for %s (e.g. %s)", cgMode, paths.CLIUsage(fmt.Sprintf("grep %s Start", cgMode)))
		}
		searchPath := defaultSearchPath(pathFlag)
		if pathFlag == "" && len(args) > 1 {
			searchPath = args[1]
		}
		return strings.TrimSpace(args[0]), searchPath, nil
	case refsChanged:
		searchPath := defaultSearchPath(pathFlag)
		if pathFlag == "" && len(args) > 0 {
			searchPath = args[0]
		}
		return "", searchPath, nil
	default:
		query, searchPath := resolveQueryAndPath(args, pathFlag, astMode, astKind, astReceiver, reindex)
		if query == "" && pathFlag == "" && !astMode && astKind == "" && astReceiver == "" && !reindex {
			return "", "", fmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(errQueryRequired))
		}
		return query, searchPath, nil
	}
}

func resolveQueryAndPath(args []string, pathFlag string, astMode bool, astKind, astReceiver string, reindex bool) (string, string) {
	searchPath := defaultSearchPath(pathFlag)
	if len(args) == 0 {
		return "", searchPath
	}

	if len(args) == 1 {
		if isDirOrPathTarget(args[0], astMode, astKind, astReceiver, reindex) && pathFlag == "" {
			return "", args[0]
		}
		return args[0], searchPath
	}

	if pathFlag == "" {
		searchPath = args[1]
	}
	return args[0], searchPath
}

func defaultSearchPath(pathFlag string) string {
	if pathFlag != "" {
		return pathFlag
	}
	return "."
}

func isDirOrPathTarget(target string, astMode bool, astKind, astReceiver string, reindex bool) bool {
	isStructural := astMode || astKind != "" || astReceiver != "" || reindex
	isDir := fileutil.Exists(target) && !fileutil.IsRegularFile(target)
	hasSlash := strings.Contains(target, "/")
	return (isStructural || isDir) && (fileutil.Exists(target) || hasSlash)
}

func runGrepROI(cmd *cobra.Command, args []string) error {
	var roiFlags clipkg.FlagBag
	format := roiFlags.String(cmd, "format")
	pathFlag := roiFlags.String(cmd, "path")
	if err := roiFlags.Err(); err != nil {
		return err
	}
	minCompliance, err := cmd.Flags().GetFloat64("min-compliance")
	if err != nil {
		return err
	}
	if minCompliance < 0 || minCompliance > 100 {
		return fmt.Errorf("--min-compliance must be between 0 and 100 (got %.2f)", minCompliance)
	}
	repos, err := cmd.Flags().GetStringSlice("repos")
	if err != nil {
		return err
	}
	sinceRaw, err := cmd.Flags().GetString("since")
	if err != nil {
		return err
	}
	sinceTime, err := interceptor.ParseSinceWindow(sinceRaw, time.Now())
	if err != nil {
		return err
	}
	var (
		summary         interceptor.ComplianceSummary
		displayRoot     string
		telemetrySource string
	)
	if len(repos) > 0 {
		summary, err = interceptor.SummarizeComplianceMultiSince(repos, sinceTime)
		if err != nil {
			return fmt.Errorf("failed computing multi-repo zgrep ROI compliance summary: %w", err)
		}
		displayRoot = fmt.Sprintf("%d repositories (%s)", len(repos), strings.Join(repos, ", "))
		telemetrySource = fmt.Sprintf("multi-repo rollup (%d repositories)", len(repos))
	} else {
		projectRoot := resolveROIProjectRoot(pathFlag, args)
		summary, err = interceptor.SummarizeComplianceSince(projectRoot, sinceTime)
		if err != nil {
			return fmt.Errorf("failed computing zgrep ROI compliance summary: %w", err)
		}
		displayRoot = projectRoot
		telemetrySource = interceptor.ComplianceLogPath(projectRoot)
	}
	if err := renderComplianceROI(cmd.OutOrStdout(), format, displayRoot, telemetrySource, summary); err != nil {
		return err
	}
	if minCompliance > 0 && summary.TotalSearchInvocations > 0 && summary.ComplianceRatioPct < minCompliance {
		return fmt.Errorf("zgrep compliance %.1f%% is below required --min-compliance threshold %.1f%%", summary.ComplianceRatioPct, minCompliance)
	}
	return nil
}

func runGrepReindex(out io.Writer, engine *search.Engine, opts search.SearchOptions, format string) (bool, error) {
	stats, idxErr := engine.BuildTrigramIndexStats(opts)
	if idxErr != nil {
		return false, fmt.Errorf("failed rebuilding trigram index: %w", idxErr)
	}
	if opts.Query == "" && opts.Mode != search.ModeAST && opts.ASTKind == "" && opts.ASTReceiver == "" {
		switch strings.ToLower(strings.TrimSpace(format)) {
		case "json":
			return true, cli.WriteJSON(out, stats)
		case "yaml":
			return true, cli.WriteYAML(out, stats)
		default:
			fmt.Fprintln(out, strutil.GlyphSuccess+" Trigram index successfully rebuilt and cached.")
			return true, nil
		}
	}
	fmt.Fprintln(out, strutil.GlyphSuccess+" Trigram index successfully rebuilt and cached.")
	return false, nil
}

func runGrepExecution(cmd *cobra.Command, args []string) error {
	var modeFlags clipkg.FlagBag
	roiMode := modeFlags.Bool(cmd, "roi")
	statsMode := modeFlags.Bool(cmd, "stats")
	if err := modeFlags.Err(); err != nil {
		return err
	}
	cgOpts, err := parseCallGraphOptions(cmd)
	if err != nil {
		return err
	}
	if roiMode && cgOpts.Mode != callGraphModeNone {
		return fmt.Errorf("%s cannot be combined with --roi", cgOpts.Mode)
	}
	if statsMode && cgOpts.Mode != callGraphModeNone {
		return fmt.Errorf("%s cannot be combined with --stats", cgOpts.Mode)
	}
	if statsMode && roiMode {
		return fmt.Errorf("--stats cannot be combined with --roi")
	}
	if statsMode && cmd.Flags().Changed("refs") {
		return fmt.Errorf("--stats cannot be combined with --refs")
	}
	if roiMode {
		return runGrepROI(cmd, args)
	}
	if statsMode {
		return runGrepStats(cmd, args)
	}

	opts, reindex, format, err := parseGrepOptions(cmd, args)
	if err != nil {
		return err
	}
	benchMode, err := cmd.Flags().GetBool("bench")
	if err != nil {
		return err
	}

	projectRoot := paths.ResolveProjectRoot(".")
	if projectRoot == "" {
		projectRoot = "."
	}
	engineRoot := projectRoot
	if opts.Path != "" && filepath.IsAbs(opts.Path) {
		engineRoot = opts.Path
	}
	engine := search.NewEngine(engineRoot)

	if benchMode {
		benchOpts := opts
		if !cmd.Flags().Changed("format") && !cmd.Flags().Changed("compact") {
			benchOpts.OutputFormat = "compact"
		}
		report, benchErr := engine.RunSelfBench(cmd.Context(), benchOpts)
		if benchErr != nil {
			return benchErr
		}
		return renderBenchReport(cmd.OutOrStdout(), format, report)
	}

	if reindex {
		done, idxErr := runGrepReindex(cmd.OutOrStdout(), engine, opts, format)
		if idxErr != nil || done {
			return idxErr
		}
	}

	if cgOpts.Mode != callGraphModeNone {
		return runGrepCallGraph(cmd.Context(), cmd.OutOrStdout(), engine, engineRoot, opts, cgOpts, format)
	}

	result, err := engine.Search(cmd.Context(), opts)
	if err != nil {
		return err
	}

	recordGrepCompliance(cmd.Context(), engineRoot, opts, callGraphModeNone, result.TotalMatches, countShownGrepItems(opts, result), result.EstimatedTokens)

	if opts.FilesWithMatches {
		return renderFilesWithMatchesResult(cmd.OutOrStdout(), format, result)
	}
	if opts.Count {
		return renderCountResult(cmd.OutOrStdout(), format, result)
	}

	return renderGrepResult(cmd.OutOrStdout(), format, result)
}

func countShownGrepItems(opts search.SearchOptions, result *search.SearchResult) int {
	if result == nil {
		return 0
	}
	switch {
	case opts.FilesWithMatches:
		return len(result.Files)
	case opts.Count:
		return len(result.FileCounts)
	default:
		return len(result.Matches)
	}
}

func buildGrepComplianceCommandLine(opts search.SearchOptions, cgMode callGraphMode) string {
	modeFlag := string(cgMode)
	if modeFlag == "" && opts.Mode == search.ModeAST {
		modeFlag = "--ast"
	}
	return interceptor.FormatSearchComplianceCommandLine(
		interceptor.ComplianceToolZqkGrep,
		modeFlag,
		opts.ASTKind,
		opts.ASTReceiver,
		opts.RefsSymbol,
		opts.Query,
		opts.Path,
	)
}

func recordGrepCompliance(ctx context.Context, engineRoot string, opts search.SearchOptions, cgMode callGraphMode, totalMatches, shownMatches, estimatedTokens int) {
	complianceRoot := interceptor.ResolveInitializedProjectRoot(engineRoot, opts.Path)
	if complianceRoot == "" {
		return
	}
	ev := interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 interceptor.ComplianceToolZqkGrep,
		Compliant:            true,
		CommandLine:          buildGrepComplianceCommandLine(opts, cgMode),
		EstimatedTokensSaved: interceptor.EstimateComplianceTokensSaved(totalMatches, shownMatches, estimatedTokens),
	}
	if err := interceptor.RecordComplianceAndRefreshRollup(complianceRoot, ev); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Debug("best-effort zgrep compliance telemetry failed").WithError(err).Log()
	}
}

func renderFilesWithMatchesResult(out io.Writer, format string, result *search.SearchResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.WriteJSON(out, search.ToFilesWithMatchesResult(result))

	case "yaml":
		return cli.WriteYAML(out, search.ToFilesWithMatchesResult(result))

	case "table":
		if result == nil || len(result.Files) == 0 {
			return nil
		}
		rows := make([][]string, len(result.Files))
		for i, f := range result.Files {
			rows[i] = tableCells(f)
		}
		return strutil.Table{Headers: filesTableHeaders, Rows: rows}.Render(out)

	default:
		_, err := io.WriteString(out, search.FormatFilesWithMatches(result))
		return err
	}
}

func renderCountResult(out io.Writer, format string, result *search.SearchResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.WriteJSON(out, search.ToCountResult(result))

	case "yaml":
		return cli.WriteYAML(out, search.ToCountResult(result))

	case "table":
		if result == nil || len(result.FileCounts) == 0 {
			return nil
		}
		rows := make([][]string, len(result.FileCounts))
		for i, fc := range result.FileCounts {
			rows[i] = tableCells(fc.File, strconv.Itoa(fc.Count))
		}
		return strutil.Table{Headers: countTableHeaders, Rows: rows}.Render(out)

	default:
		_, err := io.WriteString(out, search.FormatFileCounts(result))
		return err
	}
}

func renderGrepResult(out io.Writer, format string, result *search.SearchResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "compact":
		_, err := io.WriteString(out, search.FormatCompact(result))
		return err

	case "table":
		return renderTableMatches(out, result)

	case "json":
		return cli.WriteJSON(out, result)

	case "yaml":
		return cli.WriteYAML(out, result)

	default:
		return renderTextMatches(out, result)
	}
}

func renderBenchReport(out io.Writer, format string, report search.BenchReport) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.WriteJSON(out, report)
	case "yaml":
		return cli.WriteYAML(out, report)
	case "markdown", "md":
		hint := paths.CLIUsage("init --lite --with-mcp --with-hooks")
		_, err := fmt.Fprint(out, search.FormatBenchMarkdown(report, hint))
		return err
	default:
		hint := paths.CLIUsage("init --lite --with-mcp --with-hooks")
		_, err := fmt.Fprint(out, search.FormatBenchTable(report, hint))
		return err
	}
}

func renderTextMatches(out io.Writer, result *search.SearchResult) error {
	for _, m := range result.Matches {
		for _, before := range m.ContextBefore {
			fmt.Fprintf(out, "%s- %s\n", m.File, before)
		}

		renderTextMatchLine(out, m)

		for _, after := range m.ContextAfter {
			fmt.Fprintf(out, "%s+ %s\n", m.File, after)
		}
	}
	if result.Truncated {
		if _, err := io.WriteString(out, search.FormatTruncationFooter(result)); err != nil {
			return err
		}
	}

	return nil
}

func renderTextMatchLine(out io.Writer, m search.Match) {
	switch {
	case m.RefRole == search.RefRoleDefinition:
		kindPart := m.SymbolKind
		if kindPart == "" {
			kindPart = "symbol"
		}
		recvPart := ""
		if m.Receiver != "" {
			recvPart = fmt.Sprintf("(%s) ", m.Receiver)
		}
		fmt.Fprintf(out, "%s:%d:%d: [definition %s] %s%s: %s\n",
			m.File, m.Line, m.Column, kindPart, recvPart, m.SymbolName, strings.TrimSpace(m.LineContent))
	case m.RefRole != "":
		enclosingPart := ""
		if m.EnclosingSymbol != "" {
			enclosingPart = fmt.Sprintf("(in %s) ", m.EnclosingSymbol)
		}
		fmt.Fprintf(out, "%s:%d:%d: [reference] %s%s\n",
			m.File, m.Line, m.Column, enclosingPart, strings.TrimSpace(m.LineContent))
	case m.SymbolKind != "":
		recvPart := ""
		if m.Receiver != "" {
			recvPart = fmt.Sprintf("(%s) ", m.Receiver)
		}
		fmt.Fprintf(out, fmtTextSymbol,
			m.File, m.Line, m.Column, m.SymbolKind, recvPart, m.SymbolName, strings.TrimSpace(m.LineContent))
	default:
		fmt.Fprintf(out, fmtTextNormal, m.File, m.Line, m.Column, m.LineContent)
	}
}

func renderTableMatches(out io.Writer, result *search.SearchResult) error {
	if result == nil || len(result.Matches) == 0 {
		return nil
	}

	if result.Matches[0].RefRole != "" {
		rows := make([][]string, len(result.Matches))
		for i, m := range result.Matches {
			rows[i] = tableCells(m.RefRole, m.File, strconv.Itoa(m.Line), refContextCell(m), strings.TrimSpace(m.LineContent))
		}
		return strutil.Table{Headers: refMatchTableHeaders, Rows: rows}.Render(out)
	}
	rows := make([][]string, len(result.Matches))
	for i, m := range result.Matches {
		rows[i] = tableCells(m.File, strconv.Itoa(m.Line), strconv.Itoa(m.Column), symbolCell(m), strings.TrimSpace(m.LineContent))
	}
	return strutil.Table{Headers: matchTableHeaders, Rows: rows}.Render(out)
}

func refContextCell(m search.Match) string {
	if m.RefRole == search.RefRoleDefinition {
		kindPart := m.SymbolKind
		if kindPart == "" {
			kindPart = "symbol"
		}
		if m.Receiver != "" {
			return fmt.Sprintf("%s (%s)", kindPart, m.Receiver)
		}
		return kindPart
	}
	if m.EnclosingSymbol != "" {
		return "in " + m.EnclosingSymbol
	}
	return "-"
}

func symbolCell(m search.Match) string {
	switch {
	case m.SymbolKind == "":
		return "-"
	case m.Receiver != "":
		return fmt.Sprintf("[%s] (%s) %s", m.SymbolKind, m.Receiver, m.SymbolName)
	default:
		return fmt.Sprintf("[%s] %s", m.SymbolKind, m.SymbolName)
	}
}

func resolveROIProjectRoot(pathFlag string, args []string) string {
	if strings.TrimSpace(pathFlag) != "" {
		return strings.TrimSpace(pathFlag)
	}
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		return strings.TrimSpace(args[0])
	}
	if root := paths.ResolveProjectRoot("."); root != "" {
		return root
	}
	return "."
}

func formatTopInterceptedText(top []interceptor.InterceptedToolStat) string {
	parts := make([]string, 0, len(top))
	for _, stat := range top {
		parts = append(parts, fmt.Sprintf("%s (%d)", stat.Tool, stat.Count))
	}
	return strings.Join(parts, ", ")
}

func renderComplianceROIMarkdown(out io.Writer, projectRoot, telemetrySource string, summary interceptor.ComplianceSummary) error {
	fmt.Fprintf(out, "## zgrep Pilot ROI Scorecard\n\n")
	fmt.Fprintf(out, "- **Repository:** `%s`\n", projectRoot)
	fmt.Fprintf(out, "- **Telemetry Source:** `%s`\n\n", telemetrySource)
	fmt.Fprintf(out, "| Metric | Value |\n")
	fmt.Fprintf(out, "|---|---:|\n")
	fmt.Fprintf(out, "| Total Search Invocations | %d |\n", summary.TotalSearchInvocations)
	fmt.Fprintf(out, "| zgrep Compliant Invocations | %d |\n", summary.ZgrepCompliantCount)
	fmt.Fprintf(out, "| Raw Shell Searches Intercepted | %d |\n", summary.RawSearchNonCompliantCount)
	fmt.Fprintf(out, "| **zgrep Compliance Ratio** | **%.1f%%** |\n", summary.ComplianceRatioPct)
	fmt.Fprintf(out, "| **Estimated Context Tokens Saved** | **%d** |\n", summary.EstimatedTokensSaved)
	if len(summary.TopIntercepted) > 0 {
		fmt.Fprintf(out, "\n### Top Intercepted Legacy Tools\n\n")
		fmt.Fprintf(out, "| Tool | Intercepted Count |\n")
		fmt.Fprintf(out, "|---|---:|\n")
		for _, stat := range summary.TopIntercepted {
			fmt.Fprintf(out, "| `%s` | %d |\n", stat.Tool, stat.Count)
		}
	}
	return nil
}

func renderComplianceROIText(out io.Writer, projectRoot, telemetrySource string, summary interceptor.ComplianceSummary) error {
	fmt.Fprintf(out, "zgrep Pilot ROI Scorecard (%s)\n", projectRoot)
	fmt.Fprintf(out, "------------------------------------------------------------\n")
	fmt.Fprintf(out, "Total Search Invocations:      %d\n", summary.TotalSearchInvocations)
	fmt.Fprintf(out, "zgrep Compliant Invocations:   %d\n", summary.ZgrepCompliantCount)
	fmt.Fprintf(out, "Raw Shell Search Intercepted:  %d\n", summary.RawSearchNonCompliantCount)
	fmt.Fprintf(out, "zgrep Compliance Ratio:        %.1f%%\n", summary.ComplianceRatioPct)
	fmt.Fprintf(out, "Estimated Tokens Saved:        %d\n", summary.EstimatedTokensSaved)
	if len(summary.TopIntercepted) > 0 {
		fmt.Fprintf(out, "Top Intercepted Legacy Tools:  %s\n", formatTopInterceptedText(summary.TopIntercepted))
	}
	fmt.Fprintf(out, "Telemetry Log:                 %s\n", telemetrySource)
	return nil
}

func renderComplianceROI(out io.Writer, format, projectRoot, telemetrySource string, summary interceptor.ComplianceSummary) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.WriteJSON(out, summary)
	case "yaml":
		return cli.WriteYAML(out, summary)
	case "markdown", "md":
		return renderComplianceROIMarkdown(out, projectRoot, telemetrySource, summary)
	default:
		return renderComplianceROIText(out, projectRoot, telemetrySource, summary)
	}
}
