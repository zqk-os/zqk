package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kindnames"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	coreToolWhatsNext       = "whats_next"
	coreToolGrep            = "grep"
	coreToolPrepareContext  = "prepare_context"
	coreToolFeedRead        = "feed_read"
	coreToolFeedWake        = "feed_wake"
	coreToolTestRun         = "test_run"
	coreToolQuery           = "query"
	coreToolDefaultTimeout  = 60 * time.Second
	coreToolTestRunTimeout  = 120 * time.Second
	coreToolFeedWakeTimeout = 30 * time.Second
	coreToolGrepMaxTokens   = 2000
	coreToolGrepMaxMatches  = 100
	coreToolFeedReadLimit   = 20
)

// RegisterCoreSurfaceTools registers the lean, high-signal ADR-0049 core MCP tools
// (whats_next, grep, prepare_context, feed_read, feed_wake, test_run, query).
// Together with the existing 11 built-in minimal tools, these form the 18-tool core surface.
func RegisterCoreSurfaceTools(server *Server) {
	registerWhatsNextTool(server)
	registerGrepTool(server)
	registerPrepareContextTool(server)
	registerFeedReadTool(server)
	registerFeedWakeTool(server)
	registerTestRunTool(server)
	registerQueryTool(server)
}

func registerWhatsNextTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolWhatsNext),
		fmt.Sprintf("Orientation and work-selection command: returns the active priority plan, backlog counts, ambient kernel signals (open issues, stale daemons, stale specs), correspondence, and next action. Equivalent to '%s'.", paths.CLIInvocation("workflow whats-next")),
	).
		AddBooleanPropertyWithDefault("skip_measure", "Skip slow measurement subprocess during orientation", true).
		AddStringProperty(objects.FieldKeyAgentID, "Optional agent seat ID for correspondence context").
		AddStringProperty("persona_ref", "Optional kernel persona ID (e.g., 'PER-*') for correspondence context").
		AddJSONYAMLFormatProperty().
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleWhatsNext(ctx, server, args)
		})
}

func registerGrepTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolGrep),
		"In-process trigram and polyglot AST code search with token budgeting (Go, TypeScript/JS, Python, Rust, Java, C#, C/C++, PHP, Kotlin, Shell, Ruby). Prefer this over raw shell grep/find for fast, token-budgeted symbol and text search.",
	).
		AddStringProperty("query", "Search pattern or symbol substring (optional when ast=true with kind/recv)").
		AddStringProperty(objects.FieldKeyPath, "Optional relative path within project root to scope search (default '.')").
		AddBooleanPropertyWithDefault("ast", "Enable polyglot AST structural symbol search", false).
		AddStringProperty(objects.FieldKeyKind, "AST declaration kind filter (func, method, struct, interface, type, class, enum, trait, var, const)").
		AddStringProperty("recv", "AST receiver or class filter (e.g., 'Server')").
		AddBooleanPropertyWithDefault("ignore_case", "Case-insensitive search", false).
		AddBooleanPropertyWithDefault("regex", "Treat query as a regular expression", false).
		AddArrayProperty("ext", "Optional file extensions filter (e.g., ['.go', '.ts'])", "string").
		AddArrayProperty("include", "Optional glob patterns to include (e.g., ['*_test.go', 'pkg/**/*.go'])", "string").
		AddArrayProperty("exclude", "Optional glob patterns to exclude (e.g., ['*_test.go', 'vendor/**'])", "string").
		AddNumberPropertyWithDefault("max_count", "Maximum number of matches to return", coreToolGrepMaxMatches).
		AddNumberPropertyWithDefault("max_tokens", "Token budget cap for output (default 2000)", coreToolGrepMaxTokens).
		AddFormatProperty([]string{"json", "compact"}, "json").
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleGrep(ctx, server, args)
		})
}

func registerPrepareContextTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolPrepareContext),
		fmt.Sprintf("Assemble lean, role-bounded context and prompt envelope for a task or subagent, including coding standards, breadth profile, and model tier recommendation. Equivalent to '%s'.", paths.CLIInvocation("agent prepare-context")),
	).
		AddStringProperty("task_id", "Optional task, backlog item, or priority plan ID (e.g., 'BLI-123')").
		AddStringProperty("persona_ref", "Optional kernel persona ref (e.g., 'PER-*')").
		AddStringProperty(objects.FieldKeyDescription, "Optional task description when no task_id is provided").
		AddNumberProperty("depth", "Optional graph traversal depth for related context").
		AddBooleanPropertyWithDefault("tdd", "Include TDD verification guidance in prepared context", false).
		AddStringProperty("host", "Optional target host adapter identifier (auto-detected when omitted)").
		AddJSONYAMLFormatProperty().
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandlePrepareContext(ctx, server, args)
		})
}

func registerFeedReadTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolFeedRead),
		fmt.Sprintf("Read pending agent-feed correspondence (unacked inbox items and outbox items awaiting peer ack) for a swarm seat. Equivalent to '%s'.", paths.CLIInvocation("feed pending")),
	).
		AddStringProperty(objects.FieldKeyAgentID, "Agent seat ID (defaults to active MCP caller account ID if omitted)").
		AddStringProperty("persona_ref", "Optional kernel persona ID (e.g., 'PER-*')").
		AddNumberPropertyWithDefault(mcpToolArgKeyLimit, "Maximum number of correspondence items to return", coreToolFeedReadLimit).
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleFeedRead(ctx, server, args)
		})
}

func registerFeedWakeTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolFeedWake),
		fmt.Sprintf("Send a doer-safe notify/wake signal to a peer agent seat on the agent feed. Equivalent to '%s'.", paths.CLIInvocation("feed wake")),
	).
		AddStringProperty("message", "Wake message to deliver to the target agent seat").
		MarkRequired("message").
		AddStringProperty(objects.FieldKeyAgentID, "Sender agent seat ID (defaults to active MCP caller account ID if omitted)").
		AddStringProperty("to_agent_id", "Optional target peer agent seat ID").
		AddBooleanPropertyWithDefault("await_peer_ack", "Register callback awaiting peer ack", false).
		AddBooleanPropertyWithDefault("no_wake", "Append event without triggering host wake notification", false).
		AddJSONYAMLFormatProperty().
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleFeedWake(ctx, server, args)
		})
}

func registerTestRunTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolTestRun),
		fmt.Sprintf("Run one or more Knowledge Kernel test_case objects (or all active test cases) for VDS criteria verification. Equivalent to '%s'.", paths.CLIInvocation("test run")),
	).
		AddArrayProperty("ids", "Test case IDs to execute (e.g., ['TST-001'])", "string").
		AddBooleanPropertyWithDefault("all", "Run all active test cases when ids is omitted", false).
		AddBooleanPropertyWithDefault("dry_run", "Preview test cases without executing commands", false).
		AddBooleanPropertyWithDefault("verbose", "Emit verbose test execution output", false).
		AddStringProperty("timeout", "Optional execution timeout duration (e.g., '2m')").
		AddArrayProperty("criteria", "Optional criteria IDs to filter test execution", "string").
		AddBooleanPropertyWithDefault("batch", "Execute test cases in batch mode", false).
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleTestRun(ctx, server, args)
		})
}

func registerQueryTool(server *Server) {
	NewToolBuilder(
		GetToolName(coreToolQuery),
		fmt.Sprintf("Execute a declarative ZPARQL graph query across the Knowledge Kernel (single-call multi-hop traversal, WHERE filtering, projections, aggregations). Equivalent to '%s'.", paths.CLIInvocation("query")),
	).
		AddStringProperty("query", "Declarative ZPARQL query string (e.g., MATCH (b:backlog_item) WHERE b.status == 'planned' RETURN b.id, b.title;)").
		MarkRequired("query").
		AddFormatProperty([]string{"json", "table"}, "json").
		Register(server, func(ctx context.Context, args map[string]any) (any, error) {
			return HandleQuery(ctx, server, args)
		})
}

// HandleWhatsNext handles the zqk_whats_next built-in tool.
func HandleWhatsNext(ctx context.Context, server *Server, args map[string]any) (any, error) {
	cmdArgs := map[string]any{
		"_command_path":        GetCommandPath(workflowCmdWhatsNext),
		objects.FieldKeyFormat: coreToolFormatArg(args, workflowFormatJSON),
	}
	skipMeasure := true
	if v, ok := args["skip_measure"].(bool); ok {
		skipMeasure = v
	}
	if skipMeasure {
		cmdArgs["skip_measure"] = true
	}
	if agentID, ok := args[objects.FieldKeyAgentID].(string); ok && strings.TrimSpace(agentID) != emptyValue {
		cmdArgs[objects.FieldKeyAgentID] = strings.TrimSpace(agentID)
	}
	if personaRef, ok := args["persona_ref"].(string); ok && strings.TrimSpace(personaRef) != emptyValue {
		cmdArgs["persona_ref"] = strings.TrimSpace(personaRef)
	}
	return execCLIWithTimeout(ctx, server, coreToolDefaultTimeout, cmdArgs)
}

// HandleGrep executes in-process trigram/AST code search rooted safely within the project root.
func HandleGrep(ctx context.Context, server *Server, args map[string]any) (any, error) {
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	astMode, _ := args["ast"].(bool)
	astKind, _ := args[objects.FieldKeyKind].(string)
	astKind = strings.TrimSpace(astKind)
	astRecv, _ := args["recv"].(string)
	astRecv = strings.TrimSpace(astRecv)

	if query == emptyValue && !astMode && astKind == emptyValue && astRecv == emptyValue {
		return nil, NewElicitationError(
			"Missing search criteria: provide query or enable ast with kind/recv",
			[]ElicitationParam{
				ElicitParamWithExample("query", "Search pattern or symbol substring", "string", true, "RegisterCoreSurfaceTools"),
			},
		)
	}

	root := resolveCoreToolProjectRoot(server)
	relPath := "."
	if rawPath, ok := args[objects.FieldKeyPath].(string); ok && strings.TrimSpace(rawPath) != emptyValue {
		cleaned, err := sanitizeCoreGrepPath(root, strings.TrimSpace(rawPath))
		if err != nil {
			return nil, err
		}
		relPath = cleaned
	}

	mode := search.ModeText
	if astMode || astKind != emptyValue || astRecv != emptyValue {
		mode = search.ModeAST
	}

	ignoreCase, _ := args["ignore_case"].(bool)
	useRegex, _ := args["regex"].(bool)
	maxMatches := coreToolIntArg(args, "max_count", coreToolGrepMaxMatches)
	if maxMatches <= 0 || maxMatches > 1000 {
		maxMatches = coreToolGrepMaxMatches
	}
	maxTokens := coreToolIntArg(args, "max_tokens", coreToolGrepMaxTokens)
	if maxTokens < 0 || maxTokens > 100000 {
		maxTokens = coreToolGrepMaxTokens
	}

	format := strings.ToLower(coreToolFormatArg(args, workflowFormatJSON))

	opts := search.SearchOptions{
		Query:           query,
		Path:            relPath,
		Mode:            mode,
		CaseInsensitive: ignoreCase,
		Regex:           useRegex,
		ASTKind:         astKind,
		ASTReceiver:     astRecv,
		FileExtensions:  coreToolStringSliceArg(args, "ext"),
		IncludePatterns: coreToolStringSliceArg(args, "include"),
		ExcludePatterns: coreToolStringSliceArg(args, "exclude"),
		MaxMatches:      maxMatches,
		MaxTokens:       maxTokens,
		UseIndex:        mode == search.ModeText,
		OutputFormat:    format,
	}

	engine := search.NewEngine(root)
	res, err := engine.Search(EnsureContext(ctx), opts)
	if err != nil {
		return nil, errfmt.Newf("grep search failed").Wrap(err)
	}
	recordCoreGrepCompliance(EnsureContext(ctx), root, opts, res)
	if format == "compact" {
		return map[string]any{
			"output":           search.FormatCompact(res),
			"total_matches":    res.TotalMatches,
			"files_searched":   res.FilesSearched,
			"estimated_tokens": res.EstimatedTokens,
			"truncated":        res.Truncated,
			"truncate_reason":  res.TruncateReason,
		}, nil
	}
	return res, nil
}

func recordCoreGrepCompliance(ctx context.Context, root string, opts search.SearchOptions, res *search.SearchResult) {
	complianceRoot := interceptor.ResolveInitializedProjectRoot(root, opts.Path)
	if complianceRoot == "" || res == nil {
		return
	}
	modeFlag := ""
	if opts.Mode == search.ModeAST {
		modeFlag = "--ast"
	}
	cmdLine := interceptor.FormatSearchComplianceCommandLine(
		interceptor.ComplianceToolZqkGrepMCP,
		modeFlag,
		opts.ASTKind,
		opts.ASTReceiver,
		opts.RefsSymbol,
		opts.Query,
		opts.Path,
	)
	ev := interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 interceptor.ComplianceToolZqkGrepMCP,
		Compliant:            true,
		CommandLine:          cmdLine,
		EstimatedTokensSaved: interceptor.EstimateComplianceTokensSaved(res.TotalMatches, len(res.Matches), res.EstimatedTokens),
	}
	if err := interceptor.RecordComplianceAndRefreshRollup(complianceRoot, ev); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Debug("best-effort zqk_grep compliance telemetry failed").WithError(err).Log()
	}
}

// HandlePrepareContext handles the zqk_prepare_context built-in tool.
func HandlePrepareContext(ctx context.Context, server *Server, args map[string]any) (any, error) {
	cmdArgs := map[string]any{
		"_command_path":        GetCommandPath("agent prepare-context"),
		objects.FieldKeyFormat: coreToolFormatArg(args, workflowFormatJSON),
	}
	if taskID, ok := args["task_id"].(string); ok && strings.TrimSpace(taskID) != emptyValue {
		cmdArgs["task_id"] = strings.TrimSpace(taskID)
	}
	if personaRef, ok := args["persona_ref"].(string); ok && strings.TrimSpace(personaRef) != emptyValue {
		cmdArgs["persona_ref"] = strings.TrimSpace(personaRef)
	}
	if desc, ok := args[objects.FieldKeyDescription].(string); ok && strings.TrimSpace(desc) != emptyValue {
		cmdArgs[objects.FieldKeyDescription] = strings.TrimSpace(desc)
	}
	if depth := coreToolIntArg(args, "depth", 0); depth > 0 {
		cmdArgs["depth"] = depth
	}
	if tdd, ok := args["tdd"].(bool); ok && tdd {
		cmdArgs["tdd"] = true
	}
	if host, ok := args["host"].(string); ok && strings.TrimSpace(host) != emptyValue {
		cmdArgs["host"] = strings.TrimSpace(host)
	}
	return execCLIWithTimeout(ctx, server, coreToolDefaultTimeout, cmdArgs)
}

// HandleFeedRead reads pending agent-feed correspondence for a seat directly in-process.
func HandleFeedRead(_ context.Context, server *Server, args map[string]any) (any, error) {
	agentID := resolveCoreToolAgentID(server, args)
	if agentID == emptyValue {
		return nil, NewElicitationError(
			"Missing required parameter: agent_id",
			[]ElicitationParam{
				ElicitParamWithExample(objects.FieldKeyAgentID, "Agent seat ID to read correspondence for", "string", true, "agent-seat-1"),
			},
		)
	}

	personaRef, _ := args["persona_ref"].(string)
	limit := coreToolIntArg(args, mcpToolArgKeyLimit, coreToolFeedReadLimit)
	if limit <= 0 || limit > 200 {
		limit = coreToolFeedReadLimit
	}

	root := resolveCoreToolProjectRoot(server)
	snap, err := agentfeed.LoadCorrespondence(root, agentfeed.Seat{
		AgentID:    agentID,
		PersonaRef: strings.TrimSpace(personaRef),
	}, limit)
	if err != nil {
		return nil, errfmt.Newf("feed read failed").Wrap(err)
	}
	return map[string]any{
		objects.FieldKeyStatus:          "success",
		agentfeed.JSONFieldPersonaID:    snap.PersonaID,
		agentfeed.JSONFieldAgentID:      snap.AgentID,
		agentfeed.JSONFieldInboxUnacked: snap.InboxUnacked,
		agentfeed.JSONFieldOutboxAwait:  snap.OutboxAwaitingPeerAck,
		objects.FieldKeyNextActionHint:  snap.NextActionHint,
		agentfeed.JSONFieldSkipReason:   snap.SkipReason,
	}, nil
}

// HandleFeedWake sends a doer-safe wake signal via `feed wake`.
func HandleFeedWake(ctx context.Context, server *Server, args map[string]any) (any, error) {
	message, _ := args["message"].(string)
	message = strings.TrimSpace(message)
	if message == emptyValue {
		return nil, NewElicitationError(
			"Missing required parameter: message",
			[]ElicitationParam{
				ElicitParamWithExample("message", "Wake message to send", "string", true, "Task ready for review"),
			},
		)
	}

	cmdArgs := map[string]any{
		"_command_path":        GetCommandPath("feed wake"),
		"message":              message,
		objects.FieldKeyFormat: coreToolFormatArg(args, workflowFormatJSON),
	}
	if agentID := resolveCoreToolAgentID(server, args); agentID != emptyValue {
		cmdArgs[objects.FieldKeyAgentID] = agentID
	}
	if toAgentID, ok := args["to_agent_id"].(string); ok && strings.TrimSpace(toAgentID) != emptyValue {
		cmdArgs["to_agent_id"] = strings.TrimSpace(toAgentID)
	}
	if awaitAck, ok := args["await_peer_ack"].(bool); ok && awaitAck {
		cmdArgs["await_peer_ack"] = true
	}
	if noWake, ok := args["no_wake"].(bool); ok && noWake {
		cmdArgs["no_wake"] = true
	}
	return execCLIWithTimeout(ctx, server, coreToolFeedWakeTimeout, cmdArgs)
}

// HandleTestRun executes `test run` for specified test_case IDs or --all.
func HandleTestRun(ctx context.Context, server *Server, args map[string]any) (any, error) {
	ids := coreToolStringSliceArg(args, "ids")
	runAll, _ := args["all"].(bool)
	if len(ids) == 0 && !runAll {
		return nil, NewElicitationError(
			"Specify one or more test_case IDs via ids or set all=true",
			[]ElicitationParam{
				ElicitParamWithExample("ids", "Test case IDs to execute", "array", false, "TST-001"),
			},
		)
	}

	cmdArgs := map[string]any{
		"_command_path": GetCommandPath("test run"),
	}
	if len(ids) > 0 {
		idsAny := make([]any, len(ids))
		for i, id := range ids {
			idsAny[i] = id
		}
		cmdArgs["ids"] = idsAny
	}
	if runAll {
		cmdArgs["all"] = true
	}
	if dryRun, ok := args["dry_run"].(bool); ok && dryRun {
		cmdArgs["dry_run"] = true
	}
	if verbose, ok := args["verbose"].(bool); ok && verbose {
		cmdArgs["verbose"] = true
	}
	if timeoutStr, ok := args["timeout"].(string); ok && strings.TrimSpace(timeoutStr) != emptyValue {
		cmdArgs["timeout"] = strings.TrimSpace(timeoutStr)
	}
	if criteria := coreToolStringSliceArg(args, "criteria"); len(criteria) > 0 {
		cmdArgs["criteria"] = criteria
	}
	if batch, ok := args["batch"].(bool); ok && batch {
		cmdArgs["batch"] = true
	}
	return execCLIWithTimeout(ctx, server, coreToolTestRunTimeout, cmdArgs)
}

// HandleQuery executes a declarative ZPARQL query against the Knowledge Kernel graph index.
// When the server has a StorageProvider attached, it populates the index from live kernel storage
// for the target kinds referenced by the query.
func HandleQuery(ctx context.Context, server *Server, args map[string]any) (any, error) {
	return executeZPARQLQueryTool(EnsureContext(ctx), server, args, true)
}

// executeZPARQLQueryTool parses and executes a ZPARQL query, optionally hydrating the
// graph index from the server's StorageProvider. Shared by HandleQuery and HandleQueryZPARQL.
func executeZPARQLQueryTool(ctx context.Context, server *Server, args map[string]any, hydrateFromStorage bool) (any, error) {
	queryStr, _ := args["query"].(string)
	queryStr = strings.TrimSpace(queryStr)
	if queryStr == emptyValue {
		return nil, NewElicitationError(
			"Missing required parameter: query",
			[]ElicitationParam{
				ElicitParamWithExample(
					"query",
					"The ZPARQL query string to execute (e.g., MATCH (b:backlog_item) WHERE b.status == 'planned' RETURN b.id, b.title;)",
					"string",
					true,
					"MATCH (b:backlog_item) WHERE b.status == 'planned' RETURN b.id, b.title;",
				),
			},
		)
	}

	ast, err := traversal.ParseZPARQL(queryStr)
	if err != nil {
		return map[string]any{
			"error": err.Error(),
			"query": queryStr,
		}, err
	}

	idx := traversal.NewGraphIndex()
	if hydrateFromStorage {
		populateQueryIndexFromServer(ctx, server, idx, ast)
	}

	executor := traversal.NewQueryExecutor(idx)
	result, err := executor.Execute(ctx, ast)
	if err != nil {
		return map[string]any{
			"error": err.Error(),
			"query": queryStr,
		}, err
	}

	return map[string]any{
		"headers": result.Headers,
		"rows":    result.Rows,
		"total":   result.Total,
	}, nil
}

func populateQueryIndexFromServer(ctx context.Context, server *Server, idx *traversal.GraphIndex, ast *traversal.QueryAST) {
	if server == nil || server.storageProvider == nil {
		return
	}
	secCtx := server.effectiveSecurityContext(ctx)
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	kinds := extractQueryTargetKinds(ast)
	if len(kinds) == 0 {
		kinds = defaultQueryIndexKinds()
		registry := objects.GetGlobalFieldRegistry()
		_ = registry.LoadFields()
		if allKinds, err := registry.GetAllKinds(); err == nil && len(allKinds) > 0 {
			kinds = allKinds
		}
	}

	storageCtx := pkgctx.NewStorageContext()
	for _, kind := range kinds {
		resAny, err := server.storageProvider.List(ctx, secCtx, storageCtx, map[string]any{
			objects.FieldKeyKind: kind,
		})
		if err != nil || resAny == nil {
			continue
		}
		adapter := AdaptStorageResult(resAny)
		for _, obj := range adapter.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			if id == emptyValue {
				continue
			}
			idx.AddNode(id, kind, obj)
			indexQueryObjectEdges(idx, id, obj)
		}
	}
}

func extractQueryTargetKinds(ast *traversal.QueryAST) []string {
	if ast == nil || len(ast.Patterns) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	for _, p := range ast.Patterns {
		for _, node := range p.Nodes {
			if node.Kind == "" {
				return nil
			}
			seen[node.Kind] = struct{}{}
		}
	}
	kinds := make([]string, 0, len(seen))
	for k := range seen {
		kinds = append(kinds, k)
	}
	return kinds
}

func defaultQueryIndexKinds() []string {
	return []string{
		kindnames.Goal,
		kindnames.Milestone,
		kindnames.PriorityPlan,
		kindnames.Workstream,
		kindnames.BacklogItem,
		kindnames.Criteria,
		kindnames.TestCase,
		kindnames.Policy,
		kindnames.Persona,
		kindnames.TechnicalDebt,
	}
}

func indexQueryObjectEdges(idx *traversal.GraphIndex, sourceID string, obj map[string]any) {
	for fieldName, fieldVal := range obj {
		switch {
		case fieldName == "depends_on":
			addQueryEdges(idx, sourceID, "depends_on", fieldVal)
		case strings.HasSuffix(fieldName, "_refs"):
			addQueryEdges(idx, sourceID, fieldName, fieldVal)
			if shortRel := strings.TrimSuffix(fieldName, "_refs"); shortRel != fieldName {
				addQueryEdges(idx, sourceID, shortRel, fieldVal)
			}
		case strings.HasSuffix(fieldName, "_ref"):
			addQueryEdges(idx, sourceID, fieldName, fieldVal)
			if shortRel := strings.TrimSuffix(fieldName, "_ref"); shortRel != fieldName {
				addQueryEdges(idx, sourceID, shortRel, fieldVal)
			}
		}
	}
}

func addQueryEdges(idx *traversal.GraphIndex, sourceID, relation string, val any) {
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

func coreToolFormatArg(args map[string]any, fallback string) string {
	if f, ok := args[objects.FieldKeyFormat].(string); ok && strings.TrimSpace(f) != emptyValue {
		return strings.TrimSpace(f)
	}
	return fallback
}

func resolveCoreToolAgentID(server *Server, args map[string]any) string {
	agentID, _ := args[objects.FieldKeyAgentID].(string)
	agentID = strings.TrimSpace(agentID)
	if agentID == emptyValue && server != nil {
		agentID = strings.TrimSpace(server.GetCallerAccountID())
	}
	return agentID
}

func resolveCoreToolProjectRoot(server *Server) string {
	if server != nil {
		if root := strings.TrimSpace(server.GetProjectRoot()); root != emptyValue {
			return root
		}
	}
	if cwd, err := fileutil.Getwd(); err == nil && strings.TrimSpace(cwd) != emptyValue {
		return cwd
	}
	return "."
}

func sanitizeCoreGrepPath(projectRoot, rawPath string) (string, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", errfmt.Newf("resolve project root").Wrap(err)
	}
	target := rawPath
	if !filepath.IsAbs(target) {
		target = filepath.Join(absRoot, target)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", errfmt.Newf("resolve search path").Wrap(err)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errfmt.Errorf("search path %q escapes project root", rawPath)
	}
	if !isContainedWithinRealRoot(absRoot, absTarget) {
		return "", errfmt.Errorf("search path %q escapes project root via symlink", rawPath)
	}
	return rel, nil
}

// isContainedWithinRealRoot verifies that absTarget (or its nearest existing ancestor
// when absTarget does not yet exist) resolves via symlinks to a path strictly within absRoot.
func isContainedWithinRealRoot(absRoot, absTarget string) bool {
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return false
	}
	candidate := absTarget
	for {
		realTarget, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr == nil {
			rel, relErr := filepath.Rel(realRoot, realTarget)
			return relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
		if !fileutil.IsNotExist(evalErr) {
			return false
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return false
		}
		candidate = parent
	}
}

func coreToolIntArg(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return fallback
	}
}

func coreToolStringSliceArg(args map[string]any, key string) []string {
	switch v := args[key].(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return []string{trimmed}
		}
		return nil
	default:
		return nil
	}
}
