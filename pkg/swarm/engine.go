package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/strutil"
)

var globalActiveMCPToolCalls atomic.Int32

// PreserveToolSchemas disables provider-profile schema compression.
// A 4KiB cap exceeded a 13-tool allowlist (~4.5KiB) and stripped every
// description, after which AgentX invented CLI names (zqk_agent_orchestrate,
// zqk_feed_status) that are not MCP tools and aborted at max steps.
const PreserveToolSchemas = 0

// maxMutationNoToolCorrections is how many empty completions replay
// write-now guidance before the run parks. Models often need a second
// or third nudge after an initial status-only turn or dropped invalid probe.
const maxMutationNoToolCorrections = 3

// Engine defines the cognitive run loop bridging LLM and MCP Executor.
type Engine struct {
	client                     llm.Client
	executor                   Executor
	maxSteps                   int
	maxToolSchemaSize          int
	engineID                   string
	sessionID                  string
	taskID                     string
	minSuccessfulToolCalls     int
	requiredAnySuccessfulTools []string
	completionVerifier         CompletionVerifier
	hooks                      []AgentHook
	maxCompletionRepairs       int
	toolAllowlist              []string
	extraSystem                string
	lastRunUsage               llm.TokenUsage
	OnStep                     func(ctx context.Context, stepLog string) error
}

// CompletionVerifier inspects a run's tool calls when the model stops calling
// tools. A non-empty feedback string rejects the completion and is replayed to
// the model as another turn, so it can repair work that a tool-name check
// cannot judge — code that was written but does not compile.
type CompletionVerifier func(ctx context.Context, history []ToolCallRecord) (feedback string, err error)

// DefaultHooks returns the baseline supervisory hooks for swarm engine runs.
func DefaultHooks() []AgentHook {
	return []AgentHook{
		NewToolDenialGuard(),
		NewHallucinationCircuitBreaker(),
		NewCatastrophicErrorGuard(),
	}
}

func NewEngine(client llm.Client, executor Executor, maxToolSchemaSize int, engineID string) *Engine {
	maxSteps := 30
	if envMax := config.SwarmMaxSteps().OrDefault(0); envMax > 0 {
		maxSteps = envMax
	}
	return &Engine{
		client:            client,
		executor:          executor,
		maxSteps:          maxSteps,
		maxToolSchemaSize: maxToolSchemaSize,
		engineID:          engineID,
		hooks:             DefaultHooks(),
	}
}

// WithHooks appends hooks to the engine.
func (e *Engine) WithHooks(hooks ...AgentHook) *Engine {
	e.hooks = append(e.hooks, hooks...)
	return e
}

// SetHooks overrides hooks on the engine.
func (e *Engine) SetHooks(hooks ...AgentHook) *Engine {
	e.hooks = hooks
	return e
}

// Hooks returns the engine's current hooks.
func (e *Engine) Hooks() []AgentHook {
	return e.hooks
}

// RequireSuccessfulToolCalls makes narrative-only completion fail closed until
// the run has executed at least min MCP calls successfully.
func (e *Engine) RequireSuccessfulToolCalls(min int) *Engine {
	if min > 0 {
		e.minSuccessfulToolCalls = min
	}
	return e
}

// RequireAnySuccessfulTools fail-closes completion until at least one successful
// MCP call matches any of the listed tool names (exact match after normalization).
// Use for coding seats where status/list probes must not count as work evidence.
func (e *Engine) RequireAnySuccessfulTools(names ...string) *Engine {
	for _, name := range names {
		name = strings.ReplaceAll(strings.TrimSpace(name), " ", "_")
		if name == "" {
			continue
		}
		e.requiredAnySuccessfulTools = append(e.requiredAnySuccessfulTools, name)
	}
	return e
}

// VerifyCompletionWith fail-closes completion on an outcome check rather than a
// tool-name check. The model gets up to maxRepairs extra turns to act on the
// verifier's feedback before the run fails.
// RestrictTools keeps only the named MCP tools on the wire. Empty means
// the executor's full eager set. Used for code-draft models.
func (e *Engine) RestrictTools(names ...string) *Engine {
	e.toolAllowlist = e.toolAllowlist[:0]
	for _, name := range names {
		name = strings.ReplaceAll(strings.TrimSpace(name), " ", "_")
		if name != "" {
			e.toolAllowlist = append(e.toolAllowlist, name)
		}
	}
	return e
}

// WithExtraSystem appends guidance after the caller system prompt (and
// before the Available Tools suffix).
func (e *Engine) WithExtraSystem(s string) *Engine {
	e.extraSystem = strings.TrimSpace(s)
	return e
}

func (e *Engine) VerifyCompletionWith(verify CompletionVerifier, maxRepairs int) *Engine {
	if verify == nil {
		return e
	}
	e.completionVerifier = verify
	if maxRepairs < 0 {
		maxRepairs = 0
	}
	e.maxCompletionRepairs = maxRepairs
	return e
}

// MutationEvidenceTools returns write_code / write_file names under the brand
// tool prefix — interim ATK completion evidence for seat-worker coding seats.
// A successful write is not proof of work: it accepts code that does not
// compile, and seats have looped rewriting a broken file to satisfy it.
// completion gate replaces tool-name evidence (POL-AGENT-COMMS-CHECK-001).
func MutationEvidenceTools() []string {
	return mutationEvidenceNames(DefaultToolPrefix(), brand.ProductNamespacePrefix(brand.NamespacePrefix())+"_")
}

// IsMutationEvidenceTool reports whether name is a write_code / write_file tool
// under any brand or channel prefix (zqk_write_file and zqk-stable_write_file
// both count). MCP strips -stable from the child process; seat-workers that
// still namespace as zqk-stable must not drop a successful write.
func IsMutationEvidenceTool(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(n, "_write_code") || strings.HasSuffix(n, "_write_file") ||
		n == "write_code" || n == "write_file"
}

func mutationEvidenceNames(prefixes ...string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 4)
	for _, p := range prefixes {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasSuffix(p, "_") {
			p += "_"
		}
		for _, suffix := range []string{"write_code", "write_file"} {
			name := p + suffix
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	return out
}

func toolNameAllowed(name string, allow []string) bool {
	if IsMutationEvidenceTool(name) {
		for _, want := range allow {
			if IsMutationEvidenceTool(want) {
				return true
			}
		}
	}
	for _, want := range allow {
		if name == want {
			return true
		}
	}
	return false
}

// LastRunUsage returns the cumulative token usage observed across all LLM steps
// in the most recent Run call.
func (e *Engine) LastRunUsage() llm.TokenUsage {
	if e == nil {
		return llm.TokenUsage{}
	}
	return e.lastRunUsage
}

type engineRunState struct {
	messages                 []llm.Message
	toolCallHistory          []ToolCallRecord
	successfulToolCalls      int
	matchedRequiredToolCalls int
	noToolCorrections        int
	completionRepairs        int
	markdownRecoveries       int
	lookupNudgeSent          bool
}

// Run executes the cognitive loop until the LLM produces a final string result without tool calls.
func (e *Engine) Run(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	e.lastRunUsage = llm.TokenUsage{}
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	logging.FluentEvent(logger).Info("Swarm engine run loop started").
		WithFields(e.fields(ctx,
			logging.Int("maxSteps", e.maxSteps),
			logging.Int("userPromptLength", len(userPrompt)),
		)...).
		Log()

	tools, err := e.executor.GetTools(ctx)
	if err != nil {
		return "", errfmt.Newf("failed to get tools initially").Wrap(err)
	}
	tools = filterToolsByAllowlist(tools, e.toolAllowlist)

	var toolNames []string
	for _, t := range tools {
		toolNames = append(toolNames, t.Name)
	}
	injectedSystemPrompt := systemPrompt
	if e.extraSystem != "" {
		injectedSystemPrompt += "\n\n" + e.extraSystem
	}
	injectedSystemPrompt += FormatAvailableToolsSuffix(toolNames, DefaultToolPrefix())

	state := &engineRunState{
		messages: []llm.Message{
			{Role: "system", Content: injectedSystemPrompt},
			{Role: "user", Content: userPrompt},
		},
	}

	for step := 0; step < e.maxSteps; step++ {
		done, finalContent, err := e.runStep(ctx, logger, step, state)
		if err != nil {
			return "", err
		}
		if done {
			return finalContent, nil
		}
	}

	if (e.minSuccessfulToolCalls == 0 || state.successfulToolCalls >= e.minSuccessfulToolCalls) &&
		(len(e.requiredAnySuccessfulTools) == 0 || state.matchedRequiredToolCalls > 0) {
		logging.FluentEvent(logger).Info("Swarm run loop completed at max steps with satisfied evidence").
			WithFields(e.fields(ctx, logging.Int("successfulToolCalls", state.successfulToolCalls), logging.Int("matchedRequired", state.matchedRequiredToolCalls))...).Log()
		return "Execution completed: required mutation evidence satisfied.", nil
	}

	logging.FluentEvent(logger).Warn("Swarm run loop aborted: exceeded max steps").
		WithFields(e.fields(ctx)...).Log()
	return "", errfmt.Errorf("exceeded max steps (%d)", e.maxSteps)
}

func (e *Engine) runStep(ctx context.Context, logger *logging.EventLogger, step int, state *engineRunState) (bool, string, error) {
	tools, needEvidence, err := e.prepareStepTools(ctx, logger, state)
	if err != nil {
		return false, "", err
	}

	logging.FluentEvent(logger).Debug(fmt.Sprintf("Swarm step %d: Requesting LLM completion", step)).
		WithFields(e.fields(ctx, logging.Int("toolCount", len(tools)))...).
		Log()

	if err := e.enforceTokenBudget(ctx, logger, step, state, tools); err != nil {
		return false, "", err
	}

	tools = e.compressAndLogTools(ctx, logger, tools)
	prompt := state.messages

	resp, choice, choiceFn, err := e.requestStepLLM(ctx, logger, step, state, tools, needEvidence)
	if err != nil {
		return false, "", err
	}

	nativeCalls := append([]llm.ToolCall(nil), resp.ToolCalls...)
	stepContent := resp.Content
	recoveredMarkdown, droppedRecovered := e.applyToolCallRecovery(ctx, logger, &resp, choice, needEvidence, state)

	writeLLMTrace(llmTraceRecord{
		EngineID:           e.engineID,
		Step:               step,
		ToolChoice:         choice,
		ToolChoiceFunction: choiceFn,
		ToolNames:          toolDefinitionNames(tools),
		Prompt:             prompt,
		RawContent:         stepContent,
		NativeToolCalls:    nativeCalls,
		RecoveredMarkdown:  recoveredMarkdown,
		ExecutedToolCalls:  resp.ToolCalls,
		DroppedToolNames:   droppedRecovered,
	})

	// Append after recovery so the transcript carries native tool_calls,
	// not the prose JSON that taught the 7B the wrong convention.
	state.messages = append(state.messages, llm.Message{
		Role:      "assistant",
		Content:   resp.Content,
		ToolCalls: resp.ToolCalls,
	})

	e.notifyStepOutput(ctx, logger, step, stepContent, resp.ToolCalls)

	if len(resp.ToolCalls) == 0 {
		return e.handleEmptyToolCalls(ctx, logger, stepContent, state)
	}

	cycleTripped, cyclePeriod, err := e.recordAndCheckLoopBreakers(ctx, logger, step, resp.ToolCalls, state)
	if err != nil {
		return false, "", err
	}

	if err := e.executeStepToolCalls(ctx, logger, state, tools, resp.ToolCalls, needEvidence, cycleTripped, cyclePeriod); err != nil {
		return false, "", err
	}
	if recoveredMarkdown {
		state.messages = append(state.messages, llm.Message{Role: "user", Content: MarkdownToolCallConventionGuidance()})
	}
	return false, "", nil
}

func (e *Engine) prepareStepTools(ctx context.Context, logger *logging.EventLogger, state *engineRunState) ([]llm.ToolDefinition, bool, error) {
	tools, err := e.executor.GetTools(ctx)
	if err != nil {
		return nil, false, errfmt.Newf("failed to get tools").Wrap(err)
	}
	tools = filterToolsByAllowlist(tools, e.toolAllowlist)

	needEvidence := (e.minSuccessfulToolCalls > 0 && state.successfulToolCalls < e.minSuccessfulToolCalls) ||
		(len(e.requiredAnySuccessfulTools) > 0 && state.matchedRequiredToolCalls == 0)
	wroteEvidence := len(e.requiredAnySuccessfulTools) > 0 && state.matchedRequiredToolCalls > 0

	if needEvidence {
		switch {
		case ShouldForceWriteOnly(true, state.toolCallHistory):
			tools = filterToolsByAllowlist(tools, MutationEvidenceTools())
		case ShouldNarrowToWriteMenu(true, state.toolCallHistory):
			tools = filterToolsByAllowlist(tools, CodeDraftToolNames(DefaultToolPrefix()))
		}
		if ShouldNarrowToWriteMenu(true, state.toolCallHistory) && !state.lookupNudgeSent {
			state.lookupNudgeSent = true
			state.messages = append(state.messages, llm.Message{Role: "user", Content: unpaidLookupNudge()})
			logging.FluentEvent(logger).Warn("Unpaid lookup budget spent; narrowing tool menu to write").
				WithFields(e.fields(ctx,
					logging.Int("unpaidLookupStreak", UnpaidLookupStreak(state.toolCallHistory)),
					logging.Int("toolCount", len(tools)),
				)...).Log()
		}
	} else if wroteEvidence {
		// Keep write/read/test only so the next turn is vet, not another kernel list.
		tools = filterToolsByAllowlist(tools, CodeDraftToolNames(DefaultToolPrefix()))
	}
	return tools, needEvidence, nil
}

func (e *Engine) enforceTokenBudget(ctx context.Context, logger *logging.EventLogger, step int, state *engineRunState, tools []llm.ToolDefinition) error {
	contextWindow := zqkenv.LLMContextWindowSize().IntOrDefault(32768)
	tracker := NewTokenTracker(contextWindow, 0.9)

	promptTokens, historyTokens, totalTokens := tracker.EstimateTokens(state.messages, tools)
	logging.FluentEvent(logger).Info("Swarm step token budget check").
		WithFields(e.fields(ctx,
			logging.Int("step", step),
			logging.Int("promptTokens", promptTokens),
			logging.Int("historyTokens", historyTokens),
			logging.Int("totalTokens", totalTokens),
			logging.Int("contextWindowLimit", contextWindow),
		)...).
		Log()

	if tracker.ValidateBudget(totalTokens) {
		return nil
	}

	logging.FluentEvent(logger).Info("Token budget exceeded limit, compacting history").
		WithFields(e.fields(ctx,
			logging.Int("oldTotalTokens", totalTokens),
			logging.Int("messageCount", len(state.messages)),
		)...).
		Log()

	compacted, ok := tracker.CompactHistory(state.messages, tools)
	if !ok {
		logging.FluentEvent(logger).Error("Swarm run loop aborted: prompt size exceeds context budget limit", nil).
			WithFields(e.fields(ctx)...).Log()
		return errfmt.Errorf("prompt size exceeds context budget limit: %d tokens", totalTokens)
	}
	state.messages = compacted

	_, _, totalTokens = tracker.EstimateTokens(state.messages, tools)
	logging.FluentEvent(logger).Info("Token budget after history compaction").
		WithFields(e.fields(ctx,
			logging.Int("newTotalTokens", totalTokens),
			logging.Int("messageCount", len(state.messages)),
		)...).
		Log()
	return nil
}

func marshalToolDefinitionsLength(tools []llm.ToolDefinition) int {
	tb, err := json.Marshal(tools)
	if err != nil {
		logging.LogSwallowedError(err)
		return 0
	}
	return len(tb)
}

func (e *Engine) compressAndLogTools(ctx context.Context, logger *logging.EventLogger, tools []llm.ToolDefinition) []llm.ToolDefinition {
	if e.maxToolSchemaSize > 0 {
		if origLen := marshalToolDefinitionsLength(tools); origLen > e.maxToolSchemaSize {
			logging.FluentEvent(logger).Warn("Tool schema exceeded provider limit; compressing schema.").
				WithFields(e.fields(ctx, logging.Int("originalSize", origLen), logging.Int("maxSize", e.maxToolSchemaSize))...).Log()

			compressed := make([]llm.ToolDefinition, len(tools))
			for ti, t := range tools {
				compressed[ti] = t
				compressed[ti].Description = ""
			}
			tools = compressed
		}
	}

	jsonLen := marshalToolDefinitionsLength(tools)
	logging.FluentEvent(logger).Debug("Total LLM Tools and JSON length").
		WithFields(e.fields(ctx, logging.Int("toolCount", len(tools)), logging.Int("jsonLength", jsonLen))...).
		Log()
	return tools
}

func (e *Engine) requestStepLLM(ctx context.Context, logger *logging.EventLogger, step int, state *engineRunState, tools []llm.ToolDefinition, needEvidence bool) (llm.StructuredCompletionResponse, string, string, error) {
	pinTool := ""
	if needEvidence && len(e.requiredAnySuccessfulTools) > 0 {
		pinTool = e.requiredAnySuccessfulTools[0]
	}
	choiceState := toolChoiceState{
		ToolsPresent:          len(tools) > 0,
		NeedExecutionEvidence: needEvidence,
		MarkdownRecoveries:    state.markdownRecoveries,
		NoToolCorrections:     state.noToolCorrections,
		PinTool:               pinTool,
	}
	choice := nextToolChoice(choiceState)
	choiceFn := nextToolChoiceFunction(choiceState)

	resp, err := llm.StructuredCompletion(ctx, e.client, state.messages, tools, llm.StructuredCompletionOptions{
		ToolChoice:         choice,
		ToolChoiceFunction: choiceFn,
	})
	if err != nil {
		logging.FluentEvent(logger).Error("LLM generation failed", err).WithFields(e.fields(ctx, logging.Int("step", step))...).Log()
		return llm.StructuredCompletionResponse{}, "", "", errfmt.Newf("LLM generation failed").Wrap(err)
	}
	if llm.IsMockFallback(resp.Content) && len(resp.ToolCalls) == 0 {
		mockErr := errfmt.Errorf("LLM generation failed (endpoint unreachable / mock fallback returned): %s", strings.TrimSpace(resp.Content))
		logging.FluentEvent(logger).Error("LLM endpoint unreachable (mock fallback returned)", mockErr).WithFields(e.fields(ctx, logging.Int("step", step))...).Log()
		return llm.StructuredCompletionResponse{}, "", "", mockErr
	}

	e.lastRunUsage.PromptTokens += resp.Usage.PromptTokens
	e.lastRunUsage.CompletionTokens += resp.Usage.CompletionTokens
	if resp.Usage.TotalTokens > 0 {
		e.lastRunUsage.TotalTokens += resp.Usage.TotalTokens
	} else {
		e.lastRunUsage.TotalTokens += resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	process.TouchMeaningfulActivity()

	logging.FluentEvent(logger).Info(fmt.Sprintf("Swarm step %d: LLM response received", step)).
		WithFields(e.fields(ctx,
			logging.Int("contentLength", len(resp.Content)),
			logging.Int("toolCalls", len(resp.ToolCalls)),
			logging.String("toolChoice", choice),
			logging.String("toolChoiceFunction", choiceFn),
		)...).
		Log()
	return resp, choice, choiceFn, nil
}

func (e *Engine) applyToolCallRecovery(ctx context.Context, logger *logging.EventLogger, resp *llm.StructuredCompletionResponse, choice string, needEvidence bool, state *engineRunState) (bool, []string) {
	recoveredMarkdown := recoverMarkdownToolCalls(resp)
	var droppedRecovered []string
	if recoveredMarkdown {
		state.markdownRecoveries++
		resp.ToolCalls, droppedRecovered = filterRecoveredToolCalls(true, e.requiredAnySuccessfulTools, resp.ToolCalls)
		logging.FluentEvent(logger).Warn("Intercepted hallucinated tool calls from markdown content").
			WithFields(e.fields(ctx,
				logging.CountField(len(resp.ToolCalls)),
				logging.Int("markdownRecoveries", state.markdownRecoveries),
				logging.Int("droppedRecovered", len(droppedRecovered)),
				logging.String("toolChoice", choice),
			)...).Log()
	}
	if needEvidence {
		filtered, droppedNative := filterUnpaidLookupCalls(true, state.toolCallHistory, resp.ToolCalls)
		if len(filtered) > 0 && len(droppedNative) > 0 {
			resp.ToolCalls = filtered
			droppedRecovered = append(droppedRecovered, droppedNative...)
			logging.FluentEvent(logger).Warn("Dropped native lookup tools while write pin is unpaid").
				WithFields(e.fields(ctx,
					logging.Int("droppedNative", len(droppedNative)),
					logging.Int("unpaidLookupStreak", UnpaidLookupStreak(state.toolCallHistory)),
				)...).Log()
		} else if len(filtered) > 0 {
			resp.ToolCalls = filtered
		}
	}
	return recoveredMarkdown, droppedRecovered
}

func (e *Engine) notifyStepOutput(ctx context.Context, logger *logging.EventLogger, step int, stepContent string, calls []llm.ToolCall) {
	if e.OnStep != nil {
		if stepErr := e.OnStep(ctx, fmt.Sprintf("Step %d:\n%s", step, stepContent)); stepErr != nil {
			logging.LogSwallowedError(stepErr)
		}
	}
	logging.FluentEvent(logger).Debug(fmt.Sprintf("LLM STEP %d", step)).
		WithFields(e.fields(ctx, logging.String("content", stepContent))...).
		Log()
	for _, call := range calls {
		logging.FluentEvent(logger).Debug(fmt.Sprintf("TOOL CALL: %s", call.Name)).
			WithFields(e.fields(ctx)...).Log()
	}
}

func (e *Engine) handleEmptyToolCalls(ctx context.Context, logger *logging.EventLogger, stepContent string, state *engineRunState) (bool, string, error) {
	needCount := state.successfulToolCalls < e.minSuccessfulToolCalls
	needNamed := len(e.requiredAnySuccessfulTools) > 0 && state.matchedRequiredToolCalls == 0
	if needCount || needNamed {
		if state.noToolCorrections >= maxMutationNoToolCorrections {
			if needNamed {
				return false, "", errfmt.Errorf(
					"required mutation tool evidence not met: need one of %v (matched %d)",
					e.requiredAnySuccessfulTools,
					state.matchedRequiredToolCalls,
				)
			}
			return false, "", errfmt.Errorf(
				"minimum successful tool calls not met: got %d, want %d",
				state.successfulToolCalls,
				e.minSuccessfulToolCalls,
			)
		}
		state.noToolCorrections++
		guidance := fmt.Sprintf(
			"Your narrative is not execution evidence. You have completed %d successful tool calls; at least %d are required.",
			state.successfulToolCalls,
			e.minSuccessfulToolCalls,
		)
		if needNamed {
			guidance = fmt.Sprintf(
				"Status/list probes are not task evidence. You must successfully invoke one of these mutation tools before completing: %s. Do not claim files, tests, commits, or completion without those tool results.",
				strings.Join(e.requiredAnySuccessfulTools, ", "),
			)
		} else {
			guidance += " Invoke an exact tool from Available Tools now via the native function-calling API. Do not write JSON in your message."
		}
		state.messages = append(state.messages, llm.Message{Role: "user", Content: guidance})
		return false, "", nil
	}
	if e.completionVerifier != nil {
		feedback, verifyErr := e.completionVerifier(ctx, state.toolCallHistory)
		if verifyErr != nil {
			return false, "", errfmt.Newf("completion verification failed").Wrap(verifyErr)
		}
		if feedback != "" {
			if state.completionRepairs >= e.maxCompletionRepairs {
				return false, "", errfmt.Errorf(
					"completion rejected after %d repair attempt(s): %s",
					state.completionRepairs,
					feedback,
				)
			}
			state.completionRepairs++
			logging.FluentEvent(logger).Warn("Swarm completion rejected; replaying verifier feedback").
				WithFields(e.fields(ctx, logging.Int("repair", state.completionRepairs))...).Log()
			state.messages = append(state.messages, llm.Message{Role: "user", Content: feedback})
			return false, "", nil
		}
	}
	logging.FluentEvent(logger).Info("Swarm run loop completed successfully (no tool calls).").
		WithFields(e.fields(ctx)...).Log()
	return true, stepContent, nil
}

func (e *Engine) recordAndCheckLoopBreakers(ctx context.Context, logger *logging.EventLogger, step int, calls []llm.ToolCall, state *engineRunState) (bool, int, error) {
	for _, call := range calls {
		state.toolCallHistory = append(state.toolCallHistory, ToolCallRecord{
			Turn:      step,
			Name:      call.Name,
			Arguments: call.Arguments,
		})
	}
	if tripped, reason := detectRepeatingPattern(state.toolCallHistory); tripped {
		logging.FluentEvent(logger).Warn("Swarm run loop aborted: circuit breaker tripped").
			WithFields(e.fields(ctx, logging.String("reason", reason))...).Log()
		return false, 0, errfmt.Errorf("circuit breaker tripped: %s", reason)
	}

	cycleTripped, cyclePeriod := DetectRepeatingCycle(state.toolCallHistory)
	if cycleTripped {
		for i := 0; i < len(state.toolCallHistory)-len(calls); i++ {
			if state.toolCallHistory[i].SoftBlocked {
				logging.FluentEvent(logger).Warn("Swarm run loop aborted: cycle circuit breaker tripped").
					WithFields(e.fields(ctx, logging.PeriodField(cyclePeriod))...).Log()
				return false, 0, errfmt.Errorf("cycle circuit breaker tripped: repeating cycle detected after guidance")
			}
		}
	}
	return cycleTripped, cyclePeriod, nil
}

func (e *Engine) executeStepToolCalls(ctx context.Context, logger *logging.EventLogger, state *engineRunState, tools []llm.ToolDefinition, calls []llm.ToolCall, needEvidence, cycleTripped bool, cyclePeriod int) error {
	for callIdx, call := range calls {
		originalName := call.Name
		call.Name = strings.ReplaceAll(strings.TrimSpace(call.Name), " ", "_")
		historyIdx := len(state.toolCallHistory) - len(calls) + callIdx

		activeCnt := globalActiveMCPToolCalls.Add(1)
		if blockedMsg, blocked := checkPreExecutionBlock(ctx, logger, e, state, call, needEvidence, cycleTripped, cyclePeriod); blocked {
			markHistorySoftBlocked(state.toolCallHistory, historyIdx)
			globalActiveMCPToolCalls.Add(-1)
			state.messages = append(state.messages, llm.Message{
				Role:       "tool",
				Content:    blockedMsg,
				ToolCallID: call.ID,
				Name:       call.Name,
			})
			continue
		}

		result, err := e.dispatchToolInvocation(ctx, logger, state, tools, call, originalName, historyIdx, activeCnt)
		globalActiveMCPToolCalls.Add(-1)
		if err != nil {
			return err
		}

		clipped, truncated := clipSwarmToolResult(call.Name, result)
		if truncated {
			logging.FluentEvent(logger).Warn("Truncating massive tool response").
				WithFields(e.fields(ctx,
					logging.ToolNameField(call.Name),
					logging.Int("originalLength", len(result)),
				)...).Log()
			result = clipped
			markHistorySoftBlocked(state.toolCallHistory, historyIdx)
		}

		state.messages = append(state.messages, llm.Message{
			Role:       "tool",
			Content:    result,
			ToolCallID: call.ID,
			Name:       call.Name,
		})
	}
	return nil
}

func markHistorySoftBlocked(history []ToolCallRecord, idx int) {
	if idx >= 0 && idx < len(history) {
		history[idx].SoftBlocked = true
	}
}

func checkPreExecutionBlock(ctx context.Context, logger *logging.EventLogger, e *Engine, state *engineRunState, call llm.ToolCall, needEvidence, cycleTripped bool, cyclePeriod int) (string, bool) {
	switch {
	case DetectConsecutiveDuplicate(state.toolCallHistory, ToolCallRecord{Name: call.Name, Arguments: call.Arguments}):
		logging.FluentEvent(logger).Warn("Consecutive duplicate tool call detected (pre-circuit-breaker guidance injected)").
			WithFields(e.fields(ctx, logging.ToolNameField(call.Name))...).
			Log()
		return DuplicateCallGuidanceMessage(call.Name), true

	case IsContextGatheringTool(call.Name) && DetectContextGatheringLoop(state.toolCallHistory):
		logging.FluentEvent(logger).Warn("Context-gathering loop detected (guidance injected)").
			WithFields(e.fields(ctx, logging.ToolNameField(call.Name))...).
			Log()
		return ContextGatheringLoopGuidance(), true

	case cycleTripped:
		logging.FluentEvent(logger).Warn("Repeating multi-tool cycle detected (guidance injected)").
			WithFields(e.fields(ctx, logging.ToolNameField(call.Name), logging.PeriodField(cyclePeriod))...).
			Log()
		return RepeatingCycleGuidance(cyclePeriod), true

	case ShouldForceWriteOnly(needEvidence, state.toolCallHistory) && !IsMutationEvidenceTool(call.Name):
		result := "Code exploration budget spent. You must invoke write_code or write_file to implement the solution."
		if tripped, reason := CheckReadLoopWatchdog(state.toolCallHistory); tripped && reason != "" {
			result = reason
		}
		logging.FluentEvent(logger).Warn("Non-mutation tool called during force-write mode (guidance injected)").
			WithFields(e.fields(ctx, logging.ToolNameField(call.Name))...).
			Log()
		return result, true
	}
	return "", false
}

func findToolMatch(tools []llm.ToolDefinition, callName string) (exists bool, closest string, minDist int) {
	minDist = 9999
	for _, t := range tools {
		if t.Name == callName {
			return true, "", 0
		}
		if dist := levenshtein(callName, t.Name); dist < minDist {
			minDist = dist
			closest = t.Name
		}
	}
	return false, closest, minDist
}

func (e *Engine) dispatchToolInvocation(ctx context.Context, logger *logging.EventLogger, state *engineRunState, tools []llm.ToolDefinition, call llm.ToolCall, originalName string, historyIdx int, activeCnt int32) (string, error) {
	toolExists, closestMatch, minDist := findToolMatch(tools, call.Name)
	steerMsg, steered := guardSwarmToolCall(call)

	switch {
	case steered:
		logging.FluentEvent(logger).Info("Steered invented or restricted swarm tool").
			WithFields(e.fields(ctx,
				logging.ToolNameField(originalName),
				logging.NormalizedNameField(call.Name),
			)...).
			Log()
		return steerMsg, nil

	case !toolExists && minDist > 3:
		notFoundErr := fmt.Errorf("tool '%s' not found", originalName)
		if closestMatch != "" {
			notFoundErr = fmt.Errorf("tool '%s' not found. Did you mean: %s? Use exact names", originalName, closestMatch)
		}
		logging.FluentEvent(logger).Warn("Tool not found (feedback loop injected)").
			WithFields(e.fields(ctx,
				logging.ToolNameField(originalName),
				logging.NormalizedNameField(call.Name),
			)...).
			Log()
		return notFoundErr.Error(), nil

	case call.Name == ExecuteBashToolName() && ShouldSoftBlockBashTool(call.Arguments):
		return e.softBlockBashTool(ctx, logger, state, call, historyIdx)

	default:
		return e.invokeExecutorWithHooks(ctx, logger, state, call, activeCnt)
	}
}

func (e *Engine) softBlockBashTool(ctx context.Context, logger *logging.EventLogger, state *engineRunState, call llm.ToolCall, historyIdx int) (string, error) {
	result := "Soft-blocked: " + BashSoftBlockGuidanceMessage()
	logging.FluentEvent(logger).Warn("Soft-blocked execute_bash call (steering toward specific tools)").
		WithFields(e.fields(ctx,
			logging.ToolNameField(call.Name),
			logging.ArgumentsField(call.Arguments),
		)...).
		Log()
	markHistorySoftBlocked(state.toolCallHistory, historyIdx)

	for _, hook := range e.hooks {
		if _, hErr := hook.PostTool(ctx, call, result, nil); hErr != nil {
			logging.FluentEvent(logger).Error("Swarm loop aborted by PostTool hook", hErr).WithFields(e.fields(ctx)...).Log()
			return "", hErr
		}
	}
	return result, nil
}

func (e *Engine) invokeExecutorWithHooks(ctx context.Context, logger *logging.EventLogger, state *engineRunState, call llm.ToolCall, activeCnt int32) (string, error) {
	for _, hook := range e.hooks {
		if hErr := hook.PreTool(ctx, call); hErr != nil {
			logging.FluentEvent(logger).Error("Swarm loop aborted by PreTool hook", hErr).WithFields(e.fields(ctx)...).Log()
			return "", hErr
		}
	}

	logging.FluentEvent(logger).Info("Executing MCP Tool").
		WithFields(e.fields(ctx,
			logging.ToolNameField(call.Name),
			logging.ToolCallIDField(call.ID),
			logging.ActiveInstancesField(int(activeCnt)),
		)...).
		Log()

	result, execErr := e.executor.ExecuteToolCall(ctx, call)
	process.TouchMeaningfulActivity()

	var steeringPrompt string
	for _, hook := range e.hooks {
		steer, hErr := hook.PostTool(ctx, call, result, execErr)
		if hErr != nil {
			logging.FluentEvent(logger).Error("Swarm loop aborted by PostTool hook", hErr).WithFields(e.fields(ctx)...).Log()
			return "", hErr
		}
		if steer != "" {
			steeringPrompt = steer
		}
	}

	if execErr != nil {
		result = fmt.Sprintf("Error executing tool %s: %v", call.Name, execErr)
	}
	if steeringPrompt != "" {
		result = result + "\n\n" + steeringPrompt
	}

	if execErr != nil {
		logging.FluentEvent(logger).Warn("MCP Tool execution returned error").
			WithFields(e.fields(ctx,
				logging.ToolNameField(call.Name),
				logging.ErrorTextField(execErr.Error()),
			)...).
			Log()
		return result, nil
	}

	state.successfulToolCalls++
	if toolNameAllowed(call.Name, e.requiredAnySuccessfulTools) {
		state.matchedRequiredToolCalls++
	}
	logging.FluentEvent(logger).Debug("MCP Tool execution successful").
		WithFields(e.fields(ctx,
			logging.ToolNameField(call.Name),
			logging.Int("resultLength", len(result)),
		)...).
		Log()

	for _, hook := range e.hooks {
		h := hook
		c := call
		r := result
		goroutinelabels.NewGoroutine("ambient_success_trigger", "ambient workspace check").StartSimple(func() {
			h.OnSuccess(context.Background(), c, r)
		})
	}
	return result, nil
}

type ToolCallRecord struct {
	Turn        int
	Name        string
	Arguments   string
	SoftBlocked bool
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func levenshtein(s, t string) int {
	return strutil.LevenshteinDistance(s, t)
}

func detectRepeatingPattern(history []ToolCallRecord) (bool, string) {
	n := len(history)
	// We check periods P from 1 to 4
	for p := 1; p <= 4; p++ {
		// To detect 3 consecutive repetitions of period P, we need at least 3 * P elements
		minLen := 3 * p
		if n < minLen {
			continue
		}

		// Check if the last 3 chunks of length P are identical
		match := true
		hasSoftBlocked := false
		for i := 0; i < p; i++ {
			idx1 := n - p + i
			idx2 := n - 2*p + i
			idx3 := n - 3*p + i
			if history[idx1].Name != history[idx2].Name || history[idx1].Arguments != history[idx2].Arguments ||
				history[idx1].Name != history[idx3].Name || history[idx1].Arguments != history[idx3].Arguments {
				match = false
				break
			}
			if history[idx2].SoftBlocked || history[idx3].SoftBlocked {
				hasSoftBlocked = true
			}
		}
		if match && hasSoftBlocked {
			patternDesc := ""
			for i := 0; i < p; i++ {
				patternDesc += history[n-3*p+i].Name + " "
			}
			return true, fmt.Sprintf("detected repeating pattern of period %d: [%s] repeating 3 times consecutively after guidance", p, strings.TrimSpace(patternDesc))
		}
	}
	return false, ""
}

// recoverMarkdownToolCalls fills ToolCalls from assistant prose when the model
// skipped the native tools API. Clears Content so the transcript does not teach
// JSON-in-markdown as the calling convention.
func recoverMarkdownToolCalls(resp *llm.StructuredCompletionResponse) bool {
	if resp == nil || len(resp.ToolCalls) > 0 || strings.TrimSpace(resp.Content) == "" {
		return false
	}
	parsed, err := extractHallucinatedToolCalls(resp.Content)
	if err != nil || len(parsed) == 0 {
		return false
	}
	resp.ToolCalls = parsed
	resp.Content = ""
	return true
}

func extractHermesToolCalls(content string) []llm.ToolCall {
	const open = "<tool_call>"
	const close = "</tool_call>"
	var calls []llm.ToolCall
	rest := content
	for {
		start := strings.Index(rest, open)
		if start == -1 {
			return calls
		}
		rest = rest[start+len(open):]
		end := strings.Index(rest, close)
		if end == -1 {
			return calls
		}
		inner := strings.TrimSpace(rest[:end])
		rest = rest[end+len(close):]
		parsed, err := extractHallucinatedToolCalls(inner)
		if err != nil || len(parsed) == 0 {
			continue
		}
		calls = append(calls, parsed...)
	}
}

func marshalToolArguments(args any) string {
	b, err := json.Marshal(args)
	if err != nil {
		logging.LogSwallowedError(err)
		return ""
	}
	return string(b)
}

func extractHallucinatedToolCalls(content string) ([]llm.ToolCall, error) {
	if hermes := extractHermesToolCalls(content); len(hermes) > 0 {
		return hermes, nil
	}

	var toolCalls []llm.ToolCall

	// First check if it's just raw JSON wrapped in extra braces or standard braces
	cleanContent := strings.TrimSpace(content)
	if strings.HasPrefix(cleanContent, "{{") && strings.HasSuffix(cleanContent, "}}") {
		cleanContent = cleanContent[1 : len(cleanContent)-1]
	}

	jsonContent := cleanContent

	// If it contains a markdown block, extract it
	startIdx := strings.Index(content, "```json")
	if startIdx == -1 {
		startIdx = strings.Index(content, "```")
		if startIdx != -1 {
			endIdx := strings.Index(content[startIdx+3:], "```")
			if endIdx != -1 {
				jsonContent = content[startIdx+3 : startIdx+3+endIdx]
			}
		}
	} else {
		endIdx := strings.Index(content[startIdx+7:], "```")
		if endIdx != -1 {
			jsonContent = content[startIdx+7 : startIdx+7+endIdx]
		}
	}

	type ToolCallParse struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}

	lines := strings.Split(jsonContent, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var parsed ToolCallParse
		if err := json.Unmarshal([]byte(line), &parsed); err == nil && parsed.Name != "" {
			toolCalls = append(toolCalls, llm.ToolCall{
				ID:        fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), len(toolCalls)),
				Name:      parsed.Name,
				Arguments: marshalToolArguments(parsed.Arguments),
			})
		}
	}

	if len(toolCalls) > 0 {
		return toolCalls, nil
	}

	// Fallback to single block unmarshal if JSON lines didn't work (e.g. pretty-printed JSON)
	var parsed ToolCallParse
	if err := json.Unmarshal([]byte(jsonContent), &parsed); err != nil {
		// Some local models explain the next action and then emit an unfenced,
		// pretty-printed tool object. Decode from the first object boundary so
		// prose does not turn an executable request into a false final answer.
		objectStart := strings.Index(jsonContent, "{")
		if objectStart == -1 {
			if bashCalls := extractBashCodeBlockToolCalls(content); len(bashCalls) > 0 {
				return bashCalls, nil
			}
			return nil, err
		}
		if decodeErr := json.NewDecoder(strings.NewReader(jsonContent[objectStart:])).Decode(&parsed); decodeErr != nil {
			if bashCalls := extractBashCodeBlockToolCalls(content); len(bashCalls) > 0 {
				return bashCalls, nil
			}
			return nil, decodeErr
		}
	}
	if parsed.Name == "" {
		return nil, errfmt.Errorf("tool call name is empty")
	}

	toolCalls = append(toolCalls, llm.ToolCall{
		ID:        fmt.Sprintf("call_%d", time.Now().UnixNano()),
		Name:      parsed.Name,
		Arguments: marshalToolArguments(parsed.Arguments),
	})

	return toolCalls, nil
}

func extractBashCodeBlockToolCalls(content string) []llm.ToolCall {
	startIdx := strings.Index(content, "```bash")
	prefixLen := 7
	if startIdx == -1 {
		startIdx = strings.Index(content, "```sh")
		prefixLen = 5
	}
	if startIdx == -1 {
		return nil
	}
	endIdx := strings.Index(content[startIdx+prefixLen:], "```")
	if endIdx == -1 {
		return nil
	}
	script := strings.TrimSpace(content[startIdx+prefixLen : startIdx+prefixLen+endIdx])
	if script == "" {
		return nil
	}
	return []llm.ToolCall{
		{
			ID:        fmt.Sprintf("call_bash_%d", time.Now().UnixNano()),
			Name:      DefaultToolPrefix() + "execute_bash",
			Arguments: marshalToolArguments(map[string]any{"command": script}),
		},
	}
}

// WithMaxSteps overrides the default or configured maximum steps for this engine run.
// Use this to right-size the run duration based on task complexity (e.g., estimated effort or step count).
func (e *Engine) WithMaxSteps(steps int) *Engine {
	if steps > 0 {
		e.maxSteps = steps
	}
	return e
}
