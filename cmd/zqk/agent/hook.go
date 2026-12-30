package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
)

var (
	atkRegex  = regexp.MustCompile(`\bATK-[A-Za-z0-9_-]+`)
	bliRegex  = regexp.MustCompile(`\bBLI-[A-Za-z0-9_-]+`)
	priRegex  = regexp.MustCompile(`\bPRI-[A-Za-z0-9_-]+`)
	reqRegex  = regexp.MustCompile(`\bREQ-[A-Za-z0-9_-]+`)
	tdeRegex  = regexp.MustCompile(`\b(?:TDE|TD)-[A-Za-z0-9_-]+`)
	tstRegex  = regexp.MustCompile(`\bTST-[A-Za-z0-9_-]+`)
	goalRegex = regexp.MustCompile(`\bGOAL-[A-Za-z0-9_-]+`)
	epcRegex  = regexp.MustCompile(`\bEPC-[A-Za-z0-9_-]+`)
	msRegex   = regexp.MustCompile(`\bMS-[A-Za-z0-9_-]+`)
	critRegex = regexp.MustCompile(`\bCRIT-[A-Za-z0-9_-]+`)
)

func extractKernelTaskID(prompt string) string {
	for _, re := range []*regexp.Regexp{
		atkRegex,
		bliRegex,
		priRegex,
		reqRegex,
		tdeRegex,
		tstRegex,
		goalRegex,
		epcRegex,
		msRegex,
		critRegex,
	} {
		if m := re.FindString(prompt); m != "" {
			return m
		}
	}
	return ""
}

// NewAgentHookCmd returns the parent command for vendor and kernel lifecycle hook integrations.
func NewAgentHookCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookCommandBuilder(), &cobra.Command{})
	cmd.AddCommand(newPreSubagentHookCmd())
	cmd.AddCommand(newSessionStartHookCmd())
	cmd.AddCommand(newPreEditHookCmd())
	cmd.AddCommand(newContinuationHookCmd())
	cmd.AddCommand(NewPreCommandHookCmd())
	cmd.AddCommand(newHostHookCmds()...)
	return cmd
}

func newPreSubagentHookCmd() *cobra.Command {
	var vendor string
	var explain bool
	var templateID string
	var maxTokens int
	var updatedInput bool
	var rawOutput bool
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookPreSubagentCommandBuilder(), &cobra.Command{
		RunE: withHookProcessor(func(cmd *cobra.Command, proc *cli.Processor, in io.Reader, out io.Writer, sec *pkgctx.SecurityContext) error {
			opts := preSubagentHookOpts{
				templateID:   strings.TrimSpace(templateID),
				maxTokens:    maxTokens,
				updatedInput: updatedInput,
				rawOutput:    rawOutput,
			}
			if explain {
				return runPreSubagentHookExplainWithOpts(proc.OperationContext(), sec, proc.Storage(), proc.ProjectRoot(), vendor, opts, in, out)
			}
			return runPreSubagentHookWithOpts(proc.OperationContext(), sec, proc.Storage(), proc.ProjectRoot(), vendor, opts, in, out)
		}),
	})
	if cmd.Flags().Lookup("vendor") == nil {
		cmd.Flags().StringVar(&vendor, "vendor", "antigravity", "Target agent host vendor format (antigravity, claude_code, cursor, generic)")
	}
	if cmd.Flags().Lookup("explain") == nil {
		cmd.Flags().BoolVar(&explain, "explain", false, "Print which kernel objects/blocks contributed to the composed context, their precedence, and why")
	}
	if cmd.Flags().Lookup("template") == nil {
		cmd.Flags().StringVar(&templateID, "template", "", "Optional active CAS prompt_template ID (PROMPT-*) to compose (fails closed if missing or archived)")
	}
	if cmd.Flags().Lookup("max-tokens") == nil {
		cmd.Flags().IntVar(&maxTokens, "max-tokens", 0, "Optional fail-closed token budget ceiling for composed context")
	}
	if cmd.Flags().Lookup("updated-input") == nil {
		cmd.Flags().BoolVar(&updatedInput, "updated-input", false, "claude_code PreToolUse: deliver kernel context in tool_input.prompt (updatedInput) for every launch, not only kernel-task prompts")
	}
	ensureClaudeCodeRawOutputFlag(cmd, &rawOutput)
	return cmd
}

type hookHandler func(cmd *cobra.Command, proc *cli.Processor, in io.Reader, out io.Writer, sec *pkgctx.SecurityContext) error

func withHookProcessor(handler hookHandler) func(*cobra.Command, []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		in, out := commandIO(cmd)
		sec := procSecurity(proc)
		return handler(cmd, proc, in, out, sec)
	})
}

type antigravityHookInput struct {
	ToolCall struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
	WorkspacePaths []string `json:"workspacePaths"`
	ConversationID string   `json:"conversationId"`
}

type antigravityHookOutput struct {
	Decision  string         `json:"decision"`
	Reason    string         `json:"reason,omitempty"`
	Overwrite map[string]any `json:"overwrite,omitempty"`
}

type claudeCodeHookInput struct {
	SessionID      string         `json:"session_id"`
	ConversationID string         `json:"conversation_id"`
	GenerationID   string         `json:"generation_id"`
	HookEventName  string         `json:"hook_event_name"`
	ToolName       string         `json:"tool_name"`
	ToolInput      map[string]any `json:"tool_input"`
	Cwd            string         `json:"cwd"`
	WorkspaceRoots []string       `json:"workspace_roots"`
	AgentID        string         `json:"agent_id"`
	AgentType      string         `json:"agent_type"`
}

type claudeCodePreToolUseOutput struct {
	SystemMessage      string                       `json:"systemMessage,omitempty"`
	SuppressOutput     bool                         `json:"suppressOutput,omitempty"`
	HookSpecificOutput claudeCodePreToolUseSpecific `json:"hookSpecificOutput"`
}

type claudeCodePreToolUseSpecific struct {
	HookEventName     string         `json:"hookEventName"`
	AdditionalContext string         `json:"additionalContext,omitempty"`
	UpdatedInput      map[string]any `json:"updatedInput,omitempty"`
}

type cursorPreToolUseOutput struct {
	Decision          string         `json:"decision"`
	Reason            string         `json:"reason,omitempty"`
	AdditionalContext string         `json:"additional_context,omitempty"`
	UpdatedInput      map[string]any `json:"updated_input,omitempty"`
}

type preSubagentHookOpts struct {
	templateID   string
	maxTokens    int
	updatedInput bool
	rawOutput    bool
}

func isCursorHookVendor(vendor string) bool {
	return strings.EqualFold(strings.TrimSpace(vendor), "cursor")
}

func isCursorSubagentTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "task", "subagent", "agent", "invoke_subagent":
		return true
	default:
		return false
	}
}

func extractTemplateIDFromArgs(args map[string]any, fallback string) string {
	if trimmed := strings.TrimSpace(fallback); trimmed != "" {
		return trimmed
	}
	if args == nil {
		return ""
	}
	for _, key := range []string{"template", "template_id", "prompt_template", "PromptTemplate"} {
		if val := strings.TrimSpace(objects.GetString(args, key)); val != "" {
			return val
		}
	}
	return ""
}

func cloneMapShallow(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// commandIO resolves standard input and output streams for a command, falling back to os.Stdin/os.Stdout.
func commandIO(cmd *cobra.Command) (io.Reader, io.Writer) {
	if cmd != nil {
		return cmd.InOrStdin(), cmd.OutOrStdout()
	}
	return os.Stdin, os.Stdout
}

func ensureHookVendorAndProjectRootFlags(cmd *cobra.Command, vendor, projectRoot *string, defaultVendor string) {
	if cmd.Flags().Lookup("vendor") == nil {
		cmd.Flags().StringVar(vendor, "vendor", defaultVendor, "Target agent host vendor format (claude_code, cursor, generic)")
	}
	if cmd.Flags().Lookup("project-root") == nil {
		cmd.Flags().StringVar(projectRoot, "project-root", "", "Project root directory override")
	}
}

func resolveHookVendorAndProjectRoot(cmd *cobra.Command, fallbackVendor, fallbackRoot string) (string, string) {
	v, err := cmd.Flags().GetString("vendor")
	if err != nil || v == "" {
		v = fallbackVendor
	}
	pr, err := cmd.Flags().GetString("project-root")
	if err != nil || pr == "" {
		pr = fallbackRoot
	}
	return v, pr
}

func parseClaudeCodeHookInput(in io.Reader, hookLabel string) (claudeCodeHookInput, bool) {
	inputBytes, err := safeDrainInput(in)
	if err != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return claudeCodeHookInput{}, false
	}
	var hookIn claudeCodeHookInput
	if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn(hookLabel + " hook failed to parse input JSON").WithError(err).Log()
		return claudeCodeHookInput{}, false
	}
	return hookIn, true
}

func runPreSubagentHook(cmd *cobra.Command, proc *cli.Processor, vendor string) error {
	in, out := commandIO(cmd)
	return runPreSubagentHookWithDeps(proc.OperationContext(), procSecurity(proc), proc.Storage(), proc.ProjectRoot(), vendor, in, out)
}

func runPreSubagentHookWithDeps(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, in io.Reader, out io.Writer) error {
	return runPreSubagentHookWithOpts(ctx, sec, sp, projectRoot, vendor, preSubagentHookOpts{}, in, out)
}

func runPreSubagentHookWithOpts(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, hookOpts preSubagentHookOpts, in io.Reader, out io.Writer) error {
	if strings.EqualFold(strings.TrimSpace(vendor), "claude_code") {
		return runClaudeCodePreSubagentHookWithOpts(ctx, sec, sp, projectRoot, hookOpts, in, out)
	}
	if isCursorHookVendor(vendor) {
		return runCursorPreSubagentHook(ctx, sec, sp, projectRoot, hookOpts, in, out)
	}

	if sp == nil {
		if strings.TrimSpace(hookOpts.templateID) != "" {
			return emitHookDecisionWithReason(out, "deny", fmt.Sprintf("prompt template %q cannot be resolved: storage unavailable (fail-closed)", hookOpts.templateID), nil)
		}
		// Output allow and exit gracefully if storage is unreachable
		return emitHookDecision(out, "allow", nil)
	}

	inputBytes, err := safeDrainInput(in)
	if err != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return emitHookDecision(out, "allow", nil)
	}

	var hookIn antigravityHookInput
	if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("pre-subagent hook failed to parse input JSON").WithError(err).Log()
		return emitHookDecision(out, "allow", nil)
	}

	if hookIn.ToolCall.Name != "invoke_subagent" {
		return emitHookDecision(out, "allow", nil)
	}

	// Case 1: Antigravity direct Prompt string in Args
	if rawPrompt := objects.GetString(hookIn.ToolCall.Args, "Prompt"); strings.TrimSpace(rawPrompt) != "" {
		return handleAntigravityDirectPrompt(ctx, sec, sp, projectRoot, vendor, hookOpts, hookIn.ToolCall.Args, rawPrompt, out)
	}

	// Case 2: Subagents slice in Args
	rawSubagents, ok := hookIn.ToolCall.Args["Subagents"]
	if !ok {
		return emitHookDecision(out, "allow", nil)
	}
	return handleAntigravitySubagentsList(ctx, sec, sp, projectRoot, vendor, hookOpts, rawSubagents, out)
}

func handleAntigravityDirectPrompt(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, vendor string,
	hookOpts preSubagentHookOpts,
	args map[string]any,
	rawPrompt string,
	out io.Writer,
) error {
	hOpts := hydratePromptOpts{
		vendor:       vendor,
		subagentType: objects.GetString(args, "Role"),
		hostModel:    extractHostModelFromArgs(args),
		constraints:  agentprompt.ParseSeatConstraints(args),
		templateID:   extractTemplateIDFromArgs(args, hookOpts.templateID),
		maxTokens:    hookOpts.maxTokens,
	}
	enriched, changed, failErr := hydrateSinglePromptStrict(ctx, sec, sp, projectRoot, rawPrompt, hOpts)
	if failErr != nil {
		return emitHookDecisionWithReason(out, "deny", failErr.Error(), nil)
	}
	if changed {
		return emitHookDecision(out, "allow", map[string]any{"Prompt": enriched})
	}
	return emitHookDecision(out, "allow", nil)
}

func handleAntigravitySubagentsList(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, vendor string,
	hookOpts preSubagentHookOpts,
	rawSubagents any,
	out io.Writer,
) error {
	subagentsJSON, err := json.Marshal(rawSubagents)
	if err != nil {
		return emitHookDecision(out, "allow", nil)
	}

	var subagents []map[string]any
	if err := json.Unmarshal(subagentsJSON, &subagents); err != nil {
		return emitHookDecision(out, "allow", nil)
	}

	modified := false
	for i, sub := range subagents {
		prompt := objects.GetString(sub, "Prompt")
		hOpts := hydratePromptOpts{
			vendor:       vendor,
			subagentType: objects.GetString(sub, "Role"),
			hostModel:    extractHostModelFromArgs(sub),
			constraints:  agentprompt.ParseSeatConstraints(sub),
			templateID:   extractTemplateIDFromArgs(sub, hookOpts.templateID),
			maxTokens:    hookOpts.maxTokens,
		}
		enriched, changed, failErr := hydrateSinglePromptStrict(ctx, sec, sp, projectRoot, prompt, hOpts)
		if failErr != nil {
			return emitHookDecisionWithReason(out, "deny", failErr.Error(), nil)
		}
		if changed {
			subagents[i]["Prompt"] = enriched
			modified = true
		}
	}

	if !modified {
		return emitHookDecision(out, "allow", nil)
	}

	return emitHookDecision(out, "allow", map[string]any{"Subagents": subagents})
}

func extractHostModelFromArgs(args map[string]any) string {
	if args == nil {
		return ""
	}
	for _, key := range []string{"model", "Model"} {
		if m := strings.TrimSpace(objects.GetString(args, key)); m != "" {
			return m
		}
	}
	return ""
}

type hydratePromptOpts struct {
	vendor           string
	subagentType     string
	hostModel        string
	skipAuditPersist bool
	constraints      agentprompt.SeatConstraints
	templateID       string
	maxTokens        int
}

type preSubagentExplainOutput struct {
	Vendor           string                                `json:"vendor"`
	SubagentType     string                                `json:"subagent_type,omitempty"`
	WorkClass        agentprompt.WorkClass                 `json:"work_class"`
	Scope            agentprompt.ContextScope              `json:"scope"`
	ContextHash      string                                `json:"context_hash"`
	RecommendedTier  router.ModelTier                      `json:"recommended_tier,omitempty"`
	RecommendedModel string                                `json:"recommended_model,omitempty"`
	RoutingSource    router.ModelRoutingSource             `json:"routing_source,omitempty"`
	HostModel        string                                `json:"host_model,omitempty"`
	SeatConstraints  agentprompt.SeatConstraints           `json:"seat_constraints"`
	ContextSize      agentprompt.ContextSizeReport         `json:"context_size"`
	Blocks           []agentprompt.ContextBlockAttribution `json:"blocks"`
}

func buildHookPreparedContextStrict(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string, opts hydratePromptOpts) (PreparedContext, bool, error) {
	strictFailClosed := strings.TrimSpace(opts.templateID) != "" || opts.maxTokens > 0
	if strings.TrimSpace(prompt) == "" {
		return PreparedContext{}, false, nil
	}
	// Pass through built-in utility subagents without file-edit tools untouched so
	// host hooks (e.g. Claude Code auto mode) do not rewrite or reject docs/fetch lookups.
	if agentprompt.IsReadOnlyUtilitySubagent(opts.subagentType) && !strictFailClosed {
		return PreparedContext{}, false, nil
	}

	subagentType := strings.TrimSpace(opts.subagentType)
	req := PreparedContextInput{
		SubagentType:      subagentType,
		DelegationPrompt:  prompt,
		ProjectRoot:       projectRoot,
		IncludeTDD:        true,
		Host:              agentprompt.NormalizePromptHost(opts.vendor),
		HostModel:         strings.TrimSpace(opts.hostModel),
		CompactContext:    true,
		SkipAuditPersist:  opts.skipAuditPersist,
		Constraints:       opts.constraints,
		TemplateID:        strings.TrimSpace(opts.templateID),
		MaxTokens:         opts.maxTokens,
		StrictTokenBudget: opts.maxTokens > 0,
	}
	if targetID := extractKernelTaskID(prompt); targetID != "" {
		req.TaskID = targetID
		req.Depth = 1
		req.Scope = agentprompt.ContextScopeStandard
		// Only emit synthesized mutation-mandate steps when dispatching an explicit kernel
		// task to a non-generic persona; keep generic subagents strictly declarative.
		req.OmitMutationMandate = agentprompt.IsGenericSubagent(subagentType)
	} else {
		// Enrich built-in / ad-hoc subagent spawns (general-purpose, Explore, Plan, etc.)
		// with declarative kernel context only — never inject imperative mutation steps.
		req.Description = compactDescription(prompt, 240)
		req.Depth = 0
		req.Scope = agentprompt.ContextScopeNarrow
		req.OmitMutationMandate = true
	}

	prepared, prepErr := AssemblePreparedContext(ctx, sec, sp, req)
	if prepErr != nil {
		if strictFailClosed {
			return PreparedContext{}, false, prepErr
		}
		return PreparedContext{}, false, nil
	}
	if prepared.Prompt != "" {
		return prepared, true, nil
	}
	return PreparedContext{}, false, nil
}

func runPreSubagentHookExplain(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, in io.Reader, out io.Writer) error {
	return runPreSubagentHookExplainWithOpts(ctx, sec, sp, projectRoot, vendor, preSubagentHookOpts{}, in, out)
}

func runPreSubagentHookExplainWithOpts(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, hookOpts preSubagentHookOpts, in io.Reader, out io.Writer) error {
	var rawPrompt, subagentType, hostModel, templateID string
	var constraints agentprompt.SeatConstraints

	if strings.EqualFold(strings.TrimSpace(vendor), "claude_code") || isCursorHookVendor(vendor) {
		hookIn, ok := parseClaudeCodeHookInput(in, "pre-subagent explain")
		if !ok || hookIn.ToolInput == nil {
			return encodeHookJSON(out, preSubagentExplainOutput{Vendor: vendor})
		}
		rawPrompt, _ = hookIn.ToolInput["prompt"].(string)
		if rawPrompt == "" {
			rawPrompt, _ = hookIn.ToolInput["Prompt"].(string)
		}
		subagentType, _ = hookIn.ToolInput["subagent_type"].(string)
		if subagentType == "" {
			subagentType, _ = hookIn.ToolInput["Role"].(string)
		}
		hostModel = extractHostModelFromArgs(hookIn.ToolInput)
		constraints = agentprompt.ParseSeatConstraints(hookIn.ToolInput)
		templateID = extractTemplateIDFromArgs(hookIn.ToolInput, hookOpts.templateID)
	} else {
		inputBytes, err := safeDrainInput(in)
		if err != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
			return encodeHookJSON(out, preSubagentExplainOutput{Vendor: vendor})
		}
		var hookIn antigravityHookInput
		if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
			return encodeHookJSON(out, preSubagentExplainOutput{Vendor: vendor})
		}
		rawPrompt, _ = hookIn.ToolCall.Args["Prompt"].(string)
		subagentType, _ = hookIn.ToolCall.Args["Role"].(string)
		hostModel = extractHostModelFromArgs(hookIn.ToolCall.Args)
		constraints = agentprompt.ParseSeatConstraints(hookIn.ToolCall.Args)
		templateID = extractTemplateIDFromArgs(hookIn.ToolCall.Args, hookOpts.templateID)
	}

	prepared, ok, err := buildHookPreparedContextStrict(ctx, sec, sp, projectRoot, rawPrompt, hydratePromptOpts{
		vendor:           vendor,
		subagentType:     subagentType,
		hostModel:        hostModel,
		skipAuditPersist: true,
		constraints:      constraints,
		templateID:       templateID,
		maxTokens:        hookOpts.maxTokens,
	})
	if err != nil {
		return err
	}
	if !ok {
		return encodeHookJSON(out, preSubagentExplainOutput{
			Vendor:       vendor,
			SubagentType: subagentType,
			HostModel:    hostModel,
		})
	}
	return encodeHookJSON(out, preSubagentExplainOutput{
		Vendor:           vendor,
		SubagentType:     subagentType,
		WorkClass:        prepared.WorkClass,
		Scope:            prepared.Scope,
		ContextHash:      prepared.ContextHash,
		RecommendedTier:  prepared.RecommendedTier,
		RecommendedModel: prepared.RecommendedModel,
		RoutingSource:    prepared.RoutingSource,
		HostModel:        hostModel,
		SeatConstraints:  prepared.Constraints,
		ContextSize:      prepared.SizeReport,
		Blocks:           prepared.Attributions,
	})
}

func hydrateSinglePromptWithOpts(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string, opts hydratePromptOpts) (string, bool) {
	enriched, changed, err := hydrateSinglePromptStrict(ctx, sec, sp, projectRoot, prompt, opts)
	if err != nil {
		return prompt, false
	}
	return enriched, changed
}

func hydrateSinglePromptStrict(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string, opts hydratePromptOpts) (string, bool, error) {
	const subagentInstructionsSep = "\n\n## Subagent Specific Instructions\n"
	// Idempotency without spoofability (Issue #1906): only suppress re-hydration when the
	// prompt's prefix before subagentInstructionsSep matches the exact kernel-assembled
	// context for the trailing inner prompt (untrusted headings or fake hashes cannot match).
	if idx := strings.Index(prompt, subagentInstructionsSep); idx > 0 {
		inner := prompt[idx+len(subagentInstructionsSep):]
		prepared, ok, err := buildHookPreparedContextStrict(ctx, sec, sp, projectRoot, inner, opts)
		if err != nil {
			return prompt, false, err
		}
		if ok && prompt[:idx] == prepared.Prompt {
			return prompt, false, nil
		}
	}
	prepared, ok, err := buildHookPreparedContextStrict(ctx, sec, sp, projectRoot, prompt, opts)
	if err != nil {
		return prompt, false, err
	}
	if !ok {
		return prompt, false, nil
	}
	return fmt.Sprintf("%s%s%s", prepared.Prompt, subagentInstructionsSep, prompt), true, nil
}

func runClaudeCodePreSubagentHook(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, in io.Reader, out io.Writer) error {
	return runClaudeCodePreSubagentHookWithOpts(ctx, sec, sp, projectRoot, preSubagentHookOpts{}, in, out)
}

// runClaudeCodePreSubagentHookWithOpts serves both Claude Code events wired to pre-subagent.
// PreToolUse additionalContext is added to the parent session, so subagent context travels on
// SubagentStart (standing context) and on PreToolUse updatedInput (task context) instead.
func runClaudeCodePreSubagentHookWithOpts(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, hookOpts preSubagentHookOpts, in io.Reader, out io.Writer) error {
	hookIn, parsed := parseClaudeCodeHookInput(in, "pre-subagent claude_code")
	if parsed && strings.EqualFold(strings.TrimSpace(hookIn.HookEventName), claudeCodeSubagentStartEvent) {
		return runClaudeCodeSubagentStartHook(ctx, sec, sp, projectRoot, hookOpts, hookIn, out)
	}
	if sp == nil {
		if strings.TrimSpace(hookOpts.templateID) != "" {
			return emitClaudeCodePreEditDenyWithOptions(out, fmt.Sprintf("prompt template %q cannot be resolved: storage unavailable (fail-closed)", hookOpts.templateID), hookOpts.rawOutput)
		}
		return nil
	}
	if !parsed || hookIn.ToolName != "Agent" || hookIn.ToolInput == nil {
		return nil
	}

	rawPrompt := objects.GetString(hookIn.ToolInput, "prompt")
	if strings.TrimSpace(rawPrompt) == "" {
		return nil
	}

	// Only an explicit kernel task or per-call template is task context. Everything else is
	// standing context delivered by SubagentStart, so tool_input stays byte-identical and
	// Claude Code auto mode has nothing to re-review (#1612). --updated-input opts every
	// launch into prompt delivery for hosts or setups without a SubagentStart hook (#3571).
	carriesTask := hookOpts.updatedInput || extractKernelTaskID(rawPrompt) != "" || extractTemplateIDFromArgs(hookIn.ToolInput, "") != ""
	strict := strings.TrimSpace(hookOpts.templateID) != "" || hookOpts.maxTokens > 0
	if !carriesTask && !strict {
		return nil
	}

	subagentType := objects.GetString(hookIn.ToolInput, "subagent_type")
	hydrated, changed, err := hydrateSinglePromptStrict(ctx, sec, sp, projectRoot, rawPrompt, hydratePromptOpts{
		vendor:       agentprompt.HostClaudeCode,
		subagentType: subagentType,
		hostModel:    extractHostModelFromArgs(hookIn.ToolInput),
		constraints:  agentprompt.ParseSeatConstraints(hookIn.ToolInput),
		templateID:   extractTemplateIDFromArgs(hookIn.ToolInput, hookOpts.templateID),
		maxTokens:    hookOpts.maxTokens,
	})
	if err != nil {
		return emitClaudeCodePreEditDenyWithOptions(out, err.Error(), hookOpts.rawOutput)
	}
	if !carriesTask || !changed {
		return nil
	}

	// Best-effort attribution recording so `zqk agent usage ingest` can correlate subagent
	// token spend back to target persona, context hash, and kernel object.
	recordHookSubagentAttribution(projectRoot, swarm.UsageVendorClaudeCode, hookIn.SessionID, subagentType, hydrated, rawPrompt)

	// updatedInput replaces the whole tool input, so every caller field is carried over.
	// permissionDecision stays unset: "allow" would auto-approve the launch. In auto mode
	// Claude Code may deny the changed call once and re-send it; the re-sent prompt already
	// carries this exact context, so hydrateSinglePromptStrict reports no change and the
	// hook emits nothing.
	updatedInput := cloneMapShallow(hookIn.ToolInput)
	updatedInput["prompt"] = hydrated
	payload := claudeCodePreToolUseOutput{
		HookSpecificOutput: claudeCodePreToolUseSpecific{
			HookEventName: claudeCodePreToolUseEvent,
			UpdatedInput:  updatedInput,
		},
	}
	if !hookOpts.rawOutput {
		payload.SystemMessage = claudeCodePreToolUseSystemMessage(subagentType)
		payload.SuppressOutput = true
	}
	return encodeHookJSON(out, payload)
}

func runCursorPreSubagentHook(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, hookOpts preSubagentHookOpts, in io.Reader, out io.Writer) error {
	if sp == nil {
		if strings.TrimSpace(hookOpts.templateID) != "" {
			return emitCursorHookDecision(out, cursorPreToolUseOutput{
				Decision: "deny",
				Reason:   fmt.Sprintf("prompt template %q cannot be resolved: storage unavailable (fail-closed)", hookOpts.templateID),
			})
		}
		return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
	}

	hookIn, ok := parseClaudeCodeHookInput(in, "pre-subagent cursor")
	if !ok {
		return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
	}

	if !isCursorSubagentTool(hookIn.ToolName) || hookIn.ToolInput == nil {
		return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
	}

	promptKey := "prompt"
	rawPrompt := objects.GetString(hookIn.ToolInput, "prompt")
	if strings.TrimSpace(rawPrompt) == "" {
		if alt := objects.GetString(hookIn.ToolInput, "Prompt"); strings.TrimSpace(alt) != "" {
			rawPrompt = alt
			promptKey = "Prompt"
		}
	}
	if strings.TrimSpace(rawPrompt) == "" {
		return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
	}

	subagentType, _ := hookIn.ToolInput["subagent_type"].(string)
	if strings.TrimSpace(subagentType) == "" {
		subagentType, _ = hookIn.ToolInput["Role"].(string)
	}

	effectiveRoot := strings.TrimSpace(projectRoot)
	if effectiveRoot == "" {
		effectiveRoot = strings.TrimSpace(hookIn.Cwd)
	}
	if effectiveRoot == "" && len(hookIn.WorkspaceRoots) > 0 {
		effectiveRoot = strings.TrimSpace(hookIn.WorkspaceRoots[0])
	}

	hOpts := hydratePromptOpts{
		vendor:       agentprompt.HostCursor,
		subagentType: subagentType,
		hostModel:    extractHostModelFromArgs(hookIn.ToolInput),
		constraints:  agentprompt.ParseSeatConstraints(hookIn.ToolInput),
		templateID:   extractTemplateIDFromArgs(hookIn.ToolInput, hookOpts.templateID),
		maxTokens:    hookOpts.maxTokens,
	}

	prepared, ok, err := buildHookPreparedContextStrict(ctx, sec, sp, effectiveRoot, rawPrompt, hOpts)
	if err != nil {
		return emitCursorHookDecision(out, cursorPreToolUseOutput{
			Decision: "deny",
			Reason:   err.Error(),
		})
	}
	if !ok {
		return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
	}

	sessionID := strings.TrimSpace(hookIn.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(hookIn.ConversationID)
	}
	recordHookSubagentAttribution(effectiveRoot, swarm.UsageVendorCursor, sessionID, subagentType, prepared.Prompt, rawPrompt)

	const subagentInstructionsSep = "\n\n## Subagent Specific Instructions\n"
	hydratedPrompt := rawPrompt
	if idx := strings.Index(rawPrompt, subagentInstructionsSep); idx <= 0 || rawPrompt[:idx] != prepared.Prompt {
		hydratedPrompt = fmt.Sprintf("%s%s%s", prepared.Prompt, subagentInstructionsSep, rawPrompt)
	}
	updatedInput := cloneMapShallow(hookIn.ToolInput)
	updatedInput[promptKey] = hydratedPrompt

	return emitCursorHookDecision(out, cursorPreToolUseOutput{
		Decision:          "allow",
		AdditionalContext: prepared.Prompt,
		UpdatedInput:      updatedInput,
	})
}

func recordHookSubagentAttribution(projectRoot, vendor, sessionID, subagentType, kernelCtx, rawPrompt string) {
	if strings.TrimSpace(projectRoot) == "" {
		return
	}
	attr := swarm.ExtractKernelAttributionFromText(kernelCtx + "\n" + rawPrompt)
	attr.Vendor = vendor
	attr.SessionID = strings.TrimSpace(sessionID)
	attr.SubagentType = strings.TrimSpace(subagentType)
	if attr.KernelObjectID == "" {
		attr.KernelObjectID = extractKernelTaskID(rawPrompt)
	}
	if attr.ContextHash != "" || attr.Persona != "" || attr.KernelObjectID != "" || attr.SubagentType != "" {
		if err := swarm.AppendSubagentAttribution(projectRoot, attr); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
				Warn("failed to record hook subagent attribution").
				WithError(err).
				Log()
		}
	}
}

func emitHookDecision(out io.Writer, decision string, overwrite map[string]any) error {
	return emitHookDecisionWithReason(out, decision, "", overwrite)
}

func emitHookDecisionWithReason(out io.Writer, decision, reason string, overwrite map[string]any) error {
	hookOut := antigravityHookOutput{
		Decision:  decision,
		Reason:    reason,
		Overwrite: overwrite,
	}
	return encodeHookJSON(out, hookOut)
}

func emitCursorHookDecision(out io.Writer, payload cursorPreToolUseOutput) error {
	return encodeHookJSON(out, payload)
}

func encodeHookJSON(out io.Writer, payload any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}
