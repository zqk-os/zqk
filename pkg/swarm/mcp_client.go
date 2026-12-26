package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/telemetry"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// MCPExecutor handles starting the native MCP server and routing LLM tool calls to it.
type MCPExecutor struct {
	cmd        *exec.Cmd
	client     *mcp.Client
	tools      []llm.ToolDefinition
	allTools   map[string]llm.ToolDefinition
	lazyTools  []llm.ToolDefinition
	cancel     context.CancelFunc
	stderrFile *fileutil.File
	tracker    telemetry.Tracker
	personaID  string
}

// SetTelemetryContext configures the telemetry tracker and persona for skill invocations.
func (e *MCPExecutor) SetTelemetryContext(personaID string, tracker telemetry.Tracker) {
	e.personaID = personaID
	e.tracker = tracker
	if e.client != nil {
		e.client.SetTracker(tracker)
	}
}

// NewMCPExecutor starts the product MCP server and initializes the MCP client.
func NewMCPExecutor(ctx context.Context, mcpPath string) (*MCPExecutor, error) {
	return NewMCPExecutorAt(ctx, mcpPath, "")
}

// NewMCPExecutorAt starts MCP with cwd and AGENT_WORKTREE_ROOT bound to workDir
// when set. PROJECT_ROOT stays the studio kernel so session/object auth still
// resolves (ZQK-8326-class failures). File writes use the worktree sandbox.
func NewMCPExecutorAt(ctx context.Context, mcpPath, workDir string) (*MCPExecutor, error) {
	ctx, cancel := context.WithCancel(ctx)

	parts := strings.Fields(mcpPath)
	if len(parts) == 0 {
		cancel()
		return nil, fmt.Errorf("invalid mcp path")
	}
	cmd := execwrap.CommandContext(ctx, parts[0], parts[1:]...)
	setMCPProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return killMCPProcessGroup(cmd)
	}
	cmd.WaitDelay = 3 * time.Second

	workDir = strings.TrimSpace(workDir)
	if workDir != "" {
		cmd.Dir = workDir
	}
	traceFile, stderrFile := resolveMCPLogPaths(getProjectRoot())

	cmd.Env = mcpChildEnviron(os.Environ(), workDir)
	cmd.Env = append(cmd.Env, zqkenv.MCPTrace().Name()+"=true", zqkenv.MCPTraceFile().Name()+"="+traceFile)

	f, openErr := fileutil.OpenFile(stderrFile, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if openErr != nil {
		logging.LogSwallowedError(openErr)
	} else if f != nil {
		cmd.Stderr = f
	}

	var client *mcp.Client
	success := false
	defer func() {
		if !success {
			closeMCPResources(client, cancel, cmd, f, cmd.Process != nil)
		}
	}()

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errfmt.Newf("failed to get stdin pipe").Wrap(err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errfmt.Newf("failed to get stdout pipe").Wrap(err)
	}

	if err := cmd.Start(); err != nil {
		return nil, errfmt.Newf("failed to start mcp server").Wrap(err)
	}

	client = mcp.NewClient(stdout, stdin, mcp.NewDefaultTransport())
	if err := initializeMCPClient(ctx, client); err != nil {
		return nil, err
	}

	success = true
	return &MCPExecutor{
		cmd:        cmd,
		client:     client,
		cancel:     cancel,
		stderrFile: f,
	}, nil
}

func resolveMCPLogPaths(projectRoot string) (traceFile, stderrFile string) {
	if projectRoot != "" {
		logsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir)
		if err := fileutil.EnsureDir(logsDir); err != nil {
			logging.LogSwallowedError(err)
		}
		return filepath.Join(logsDir, "mcp-trace.log"), filepath.Join(logsDir, "mcp-stderr.log")
	}
	tmpLogsDir, mkErr := fileutil.MkdirTemp("", "zqk-mcp-logs-*")
	if mkErr != nil {
		tmpLogsDir = fileutil.TempDir()
	}
	return filepath.Join(tmpLogsDir, "mcp_trace.log"), filepath.Join(tmpLogsDir, "mcp_stderr.log")
}

func initializeMCPClient(ctx context.Context, client *mcp.Client) error {
	initParams := mcp.InitializeParams{
		ProtocolVersion: "2024-11-05",
		Capabilities:    map[string]any{},
	}

	if clientID := zqkenv.APIKey().Get(); clientID != "" {
		initParams.Capabilities[objects.FieldKeyClientID] = clientID
	}
	initParams.ClientInfo.Name = "IDE"
	initParams.ClientInfo.Version = "1.0.0"

	if _, err := client.Initialize(ctx, initParams); err != nil {
		return errfmt.Newf("failed to initialize mcp client").Wrap(err)
	}
	if err := client.Initialized(ctx); err != nil {
		return errfmt.Newf("failed to send initialized notification").Wrap(err)
	}
	return nil
}

func closeMCPResources(client *mcp.Client, cancel context.CancelFunc, cmd *exec.Cmd, f *fileutil.File, waitForProcess bool) {
	if client != nil {
		if err := client.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil && waitForProcess {
		if err := cmd.Wait(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	if f != nil {
		if err := f.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

// Close shuts down the MCP client and server process.
func (e *MCPExecutor) Close() error {
	closeMCPResources(e.client, e.cancel, e.cmd, e.stderrFile, e.cmd != nil)
	return nil
}

// GetTools queries the MCP server for available tools and maps them to LLM ToolDefinitions.
func (e *MCPExecutor) GetTools(ctx context.Context) ([]llm.ToolDefinition, error) {
	if len(e.tools) > 0 {
		return e.tools, nil
	}
	toolsList, err := e.client.ListTools(ctx)
	if err != nil {
		return nil, errfmt.Newf("failed to list tools").Wrap(err)
	}

	var llmTools []llm.ToolDefinition
	for _, t := range toolsList.Tools {
		// Map input schema to parameters map
		var params map[string]any
		if t.InputSchema != nil {
			schemaBytes, err := json.Marshal(t.InputSchema)
			if err == nil {
				if uErr := json.Unmarshal(schemaBytes, &params); uErr != nil {
					logging.LogSwallowedError(uErr)
				} else {
					compressSchema(params)
				}
			}
		} else {
			params = map[string]any{}
		}

		llmTools = append(llmTools, llm.ToolDefinition{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  params,
		})
	}

	sort.Slice(llmTools, func(i, j int) bool {
		return llmTools[i].Name < llmTools[j].Name
	})

	e.allTools = make(map[string]llm.ToolDefinition)
	var eagerTools []llm.ToolDefinition
	var lazyTools []llm.ToolDefinition

	for _, t := range llmTools {
		e.allTools[t.Name] = t
		if isEagerTool(t.Name) {
			eagerTools = append(eagerTools, t)
		} else {
			lazyTools = append(lazyTools, t)
		}
	}
	e.lazyTools = lazyTools

	// Inject meta-tools for lazy loading
	eagerTools = append(eagerTools, llm.ToolDefinition{
		Name:        DefaultToolPrefix() + "mcp_list_tools",
		Description: "List all available lazy-loaded tools in the system. Use this to discover specialized tools.",
		Parameters: map[string]any{
			objects.FieldKeyType: "object",
			"properties":         map[string]any{},
		},
	})
	eagerTools = append(eagerTools, llm.ToolDefinition{
		Name:        DefaultToolPrefix() + "mcp_get_tool_schema",
		Description: "Get the JSON schema for a specific lazy-loaded tool by its name.",
		Parameters: map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				"tool_name": map[string]any{objects.FieldKeyType: "string"},
			},
			"required": []string{"tool_name"},
		},
	})
	eagerTools = append(eagerTools, llm.ToolDefinition{
		Name:        DefaultToolPrefix() + "mcp_call_tool",
		Description: "Call a lazy-loaded tool by its name and arguments.",
		Parameters: map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				"tool_name": map[string]any{objects.FieldKeyType: "string"},
				"arguments": map[string]any{objects.FieldKeyType: "object"},
			},
			"required": []string{"tool_name", "arguments"},
		},
	})

	e.tools = eagerTools
	return eagerTools, nil
}

var eagerToolSuffixes = []string{
	"read_file", "write_file", "read_code", "write_code", "execute_bash", "help",
	"object_create", "object_update", "object_delete", "object_get", "object_list", "object_fields",
	"system_status", "observer_search",
}

func isEagerTool(name string) bool {
	for _, suffix := range eagerToolSuffixes {
		if toolSuffixIs(name, suffix) {
			return true
		}
	}
	return false
}

// mcpChildEnviron keeps studio PROJECT_ROOT, points file I/O at workDir,
// ensures SESSION is auto-injected in worker subprocess environments (REQ-SWARM-SESSION-AUTO-INJECT-001),
// and defaults ZQK_MCP_PROFILE=full when unset so internal executor subprocesses expose
// mutation tools (write_code, write_file, execute_bash) while external hosts retain DefaultToolProfile=minimal.
func mcpChildEnviron(parent []string, workDir string) []string {
	workDir = strings.TrimSpace(workDir)
	wtKey := zqkenv.AgentWorktreeRoot().Name() + "="
	var out []string

	var hasSession bool
	var hasSessionID bool
	var hasMCPProfile bool
	sessKey := zqkenv.Session().Name() + "="
	sessIDKey := zqkenv.SessionID().Name() + "="
	profileKey := zqkenv.MCPProfile().Name() + "="

	for _, e := range parent {
		if workDir != "" && strings.HasPrefix(e, wtKey) {
			continue
		}
		if strings.HasPrefix(e, profileKey) {
			if strings.TrimSpace(strings.TrimPrefix(e, profileKey)) == "" {
				continue
			}
			hasMCPProfile = true
		}
		if strings.HasPrefix(e, sessKey) {
			hasSession = true
		}
		if strings.HasPrefix(e, sessIDKey) {
			hasSessionID = true
		}
		out = append(out, e)
	}
	if workDir != "" {
		out = append(out, wtKey+workDir)
	}
	if !hasMCPProfile {
		out = append(out, profileKey+mcp.ToolProfileFull)
	}

	if !hasSession || !hasSessionID {
		sessionVal := strings.TrimSpace(zqkenv.SessionID().Get())
		if sessionVal == "" {
			sessionVal = strings.TrimSpace(zqkenv.Session().Get())
		}
		if sessionVal == "" {
			projectRoot := getProjectRoot()
			if projectRoot != "" {
				statePath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "session")
				if b, err := fileutil.ReadFile(statePath); err == nil {
					sessionVal = strings.TrimSpace(string(b))
				}
			}
		}
		if sessionVal == "" {
			sessionVal = fmt.Sprintf("ZQK-SES-SWARM-%d", time.Now().UnixNano())
		}
		if !hasSession {
			out = append(out, sessKey+sessionVal)
		}
		if !hasSessionID {
			out = append(out, sessIDKey+sessionVal)
		}
	}
	return out
}

// compressSchema recursively strips large non-essential fields from JSON schemas
// to dramatically reduce the token payload sent to LLMs during tool definition.
func compressSchema(schema map[string]any) {
	if schema == nil {
		return
	}
	delete(schema, "examples")
	delete(schema, "additionalProperties")
	delete(schema, "patternProperties")
	delete(schema, "$schema")
	delete(schema, "format")
	delete(schema, "default")

	if props, ok := schema["properties"].(map[string]any); ok {
		for _, v := range props {
			if propMap, ok := v.(map[string]any); ok {
				compressSchema(propMap)
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		compressSchema(items)
	}
}

// ExecuteToolCall routes a ToolCall to the MCP client.
func (e *MCPExecutor) ExecuteToolCall(ctx context.Context, call llm.ToolCall) (string, error) {
	if toolSuffixIs(call.Name, "mcp_list_tools") {
		var summary []map[string]string
		for _, t := range e.lazyTools {
			summary = append(summary, map[string]string{
				objects.FieldKeyName:        t.Name,
				objects.FieldKeyDescription: t.Description,
			})
		}
		b, err := json.Marshal(summary)
		if err != nil {
			return "", errfmt.Newf("failed to marshal lazy tool summary").Wrap(err)
		}
		return string(b), nil
	}

	if toolSuffixIs(call.Name, "mcp_get_tool_schema") {
		var args map[string]any
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", errfmt.Newf("failed to parse arguments").Wrap(err)
		}
		toolName, _ := args["tool_name"].(string)
		if resolved, ok := e.resolveRegisteredToolName(toolName); ok {
			t := e.allTools[resolved]
			b, err := json.MarshalIndent(t, "", "  ")
			if err != nil {
				return "", errfmt.Newf("failed to marshal tool schema for %q", resolved).Wrap(err)
			}
			return string(b), nil
		}
		return "", errfmt.Errorf("tool '%s' not found", toolName)
	}

	if toolSuffixIs(call.Name, "mcp_call_tool") {
		var args map[string]any
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", errfmt.Newf("failed to parse arguments").Wrap(err)
		}
		toolName, _ := args["tool_name"].(string)
		toolName = strings.TrimSpace(toolName)
		if toolName == "" || strings.ContainsAny(toolName, " \t") {
			return "", errfmt.Errorf("not a tool name: %q. Use an exact Available Tools name.", toolName)
		}
		resolved, ok := e.resolveRegisteredToolName(toolName)
		if !ok {
			return "", errfmt.Errorf("lazy tool %q is not registered. Use an exact Available Tools name.", toolName)
		}
		innerArgs, _ := args["arguments"].(map[string]any)
		innerArgsBytes, err := json.Marshal(innerArgs)
		if err != nil {
			return "", errfmt.Newf("failed to marshal inner arguments for %q", resolved).Wrap(err)
		}
		call.Name = resolved
		call.Arguments = string(innerArgsBytes)
	}

	normalizedName, err := e.normalizeToolName(call.Name)
	if err != nil {
		return "", err
	}

	if normalizedName != call.Name {
		logger := logging.NewEventLogger(pkgctx.NewSystemContext())
		logging.FluentEvent(logger).Warn("Fuzzy matched tool name").
			WithFields(
				logging.String("original", call.Name),
				logging.String("normalized", normalizedName),
			).Log()
	}

	var args map[string]any
	if call.Arguments != "" {
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", errfmt.Newf("failed to unmarshal tool arguments").Wrap(err)
		}
	} else {
		args = map[string]any{}
	}

	start := time.Now()
	result, err := e.client.CallTool(ctx, normalizedName, args)
	duration := time.Since(start)

	if e.tracker != nil && e.personaID != "" {
		e.tracker.RecordPersonaSkillInvocation(ctx, e.personaID, normalizedName, duration, err == nil)
	}

	if err != nil {
		return "", err
	}

	return string(result), nil
}

func getProjectRoot() string {
	return paths.ResolveProjectRoot(".")
}

// levenshteinDistance calculates the Levenshtein distance between two strings
func levenshteinDistance(s1, s2 string) int {
	return strutil.LevenshteinDistance(s1, s2)
}

// resolveRegisteredToolName maps IDE/channel-prefixed names (zqk-tip_observer_search)
// onto the registered MCP serve name (zqk_observer_search) by tool suffix identity.
func (e *MCPExecutor) resolveRegisteredToolName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || e.allTools == nil {
		return "", false
	}
	if _, ok := e.allTools[name]; ok {
		return name, true
	}
	want := mcpToolSuffix(name)
	if want == "" {
		return "", false
	}
	for registered := range e.allTools {
		if mcpToolSuffix(registered) == want {
			return registered, true
		}
	}
	return "", false
}

func mcpToolSuffix(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if i := strings.Index(n, "_"); i >= 0 && i+1 < len(n) {
		return n[i+1:]
	}
	return n
}

// normalizeToolName attempts to find the correct tool name, using exact match,
// underscore replacement, and fuzzy matching as fallbacks.
func (e *MCPExecutor) normalizeToolName(callName string) (string, error) {
	if resolved, ok := e.resolveRegisteredToolName(callName); ok {
		return resolved, nil
	}
	// First, check for exact match
	for _, t := range e.tools {
		if t.Name == callName {
			return callName, nil
		}
	}

	// Clean up the name: replace spaces with underscores
	cleanName := strings.ReplaceAll(callName, " ", "_")
	for _, t := range e.tools {
		if t.Name == cleanName {
			return cleanName, nil
		}
	}

	// Fuzzy match
	bestMatch := ""
	bestScore := 999
	for _, t := range e.tools {
		dist := levenshteinDistance(cleanName, t.Name)
		if dist < bestScore {
			bestScore = dist
			bestMatch = t.Name
		}
	}

	// Threshold for fuzzy match
	if bestScore <= 3 {
		return bestMatch, nil
	}

	// Not found
	return "", fmt.Errorf("tool not found: %q%s did you mean: %q%s Use exact tool names with underscores%s", callName, ".", bestMatch, "?", ".")
}
