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
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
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
	return cmd
}

func newPreSubagentHookCmd() *cobra.Command {
	var vendor string
	var explain bool
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookPreSubagentCommandBuilder(), &cobra.Command{
		RunE: withHookProcessor(func(cmd *cobra.Command, proc *cli.Processor, in io.Reader, out io.Writer, sec *pkgctx.SecurityContext) error {
			if explain {
				return runPreSubagentHookExplain(proc.OperationContext(), sec, proc.Storage(), proc.ProjectRoot(), vendor, in, out)
			}
			return runPreSubagentHookWithDeps(proc.OperationContext(), sec, proc.Storage(), proc.ProjectRoot(), vendor, in, out)
		}),
	})
	if cmd.Flags().Lookup("vendor") == nil {
		cmd.Flags().StringVar(&vendor, "vendor", "antigravity", "Target agent host vendor format (antigravity, claude_code, generic)")
	}
	if cmd.Flags().Lookup("explain") == nil {
		cmd.Flags().BoolVar(&explain, "explain", false, "Print which kernel objects/blocks contributed to the composed context, their precedence, and why")
	}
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
	SessionID     string         `json:"session_id"`
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name"`
	ToolInput     map[string]any `json:"tool_input"`
	Cwd           string         `json:"cwd"`
}

type claudeCodePreToolUseOutput struct {
	HookSpecificOutput claudeCodePreToolUseSpecific `json:"hookSpecificOutput"`
}

type claudeCodePreToolUseSpecific struct {
	HookEventName     string         `json:"hookEventName"`
	AdditionalContext string         `json:"additionalContext,omitempty"`
	UpdatedInput      map[string]any `json:"updatedInput,omitempty"`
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
		cmd.Flags().StringVar(vendor, "vendor", defaultVendor, "Target agent host vendor format (claude_code, generic)")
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
		logging.FluentEvent(logging.GetLogger()).Warn(hookLabel + " hook failed to parse input JSON").WithError(err).Log()
		return claudeCodeHookInput{}, false
	}
	return hookIn, true
}

func runPreSubagentHook(cmd *cobra.Command, proc *cli.Processor, vendor string) error {
	in, out := commandIO(cmd)
	return runPreSubagentHookWithDeps(proc.OperationContext(), procSecurity(proc), proc.Storage(), proc.ProjectRoot(), vendor, in, out)
}

func runPreSubagentHookWithDeps(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, in io.Reader, out io.Writer) error {
	if strings.EqualFold(strings.TrimSpace(vendor), "claude_code") {
		return runClaudeCodePreSubagentHook(ctx, sec, sp, projectRoot, in, out)
	}

	if sp == nil {
		// Output allow and exit gracefully if storage is unreachable
		return emitHookDecision(out, "allow", nil)
	}

	inputBytes, err := safeDrainInput(in)
	if err != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return emitHookDecision(out, "allow", nil)
	}

	var hookIn antigravityHookInput
	if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
		logging.FluentEvent(logging.GetLogger()).Warn("pre-subagent hook failed to parse input JSON").WithError(err).Log()
		return emitHookDecision(out, "allow", nil)
	}

	if hookIn.ToolCall.Name != "invoke_subagent" {
		return emitHookDecision(out, "allow", nil)
	}

	// Case 1: Antigravity direct Prompt string in Args
	if rawPrompt, ok := hookIn.ToolCall.Args["Prompt"].(string); ok && strings.TrimSpace(rawPrompt) != "" {
		subType, _ := hookIn.ToolCall.Args["Role"].(string)
		if enriched, changed := hydrateSinglePromptWithOpts(ctx, sec, sp, projectRoot, rawPrompt, hydratePromptOpts{
			vendor:       vendor,
			subagentType: subType,
			hostModel:    extractHostModelFromArgs(hookIn.ToolCall.Args),
			constraints:  agentprompt.ParseSeatConstraints(hookIn.ToolCall.Args),
		}); changed {
			overwrite := map[string]any{
				"Prompt": enriched,
			}
			return emitHookDecision(out, "allow", overwrite)
		}
		return emitHookDecision(out, "allow", nil)
	}

	// Case 2: Subagents slice in Args
	rawSubagents, ok := hookIn.ToolCall.Args["Subagents"]
	if !ok {
		return emitHookDecision(out, "allow", nil)
	}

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
		prompt, _ := sub["Prompt"].(string)
		subType, _ := sub["Role"].(string)
		if enriched, changed := hydrateSinglePromptWithOpts(ctx, sec, sp, projectRoot, prompt, hydratePromptOpts{
			vendor:       vendor,
			subagentType: subType,
			hostModel:    extractHostModelFromArgs(sub),
			constraints:  agentprompt.ParseSeatConstraints(sub),
		}); changed {
			subagents[i]["Prompt"] = enriched
			modified = true
		}
	}

	if !modified {
		return emitHookDecision(out, "allow", nil)
	}

	overwrite := map[string]any{
		"Subagents": subagents,
	}
	return emitHookDecision(out, "allow", overwrite)
}

func extractHostModelFromArgs(args map[string]any) string {
	if args == nil {
		return ""
	}
	for _, key := range []string{"model", "Model"} {
		if m, ok := args[key].(string); ok && strings.TrimSpace(m) != "" {
			return strings.TrimSpace(m)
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

func hydrateSinglePrompt(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string) (string, bool) {
	return hydrateSinglePromptWithOpts(ctx, sec, sp, projectRoot, prompt, hydratePromptOpts{})
}

func buildHookPreparedContext(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string, opts hydratePromptOpts) (PreparedContext, bool) {
	if strings.TrimSpace(prompt) == "" {
		return PreparedContext{}, false
	}
	// Pass through built-in utility subagents without file-edit tools untouched so
	// host hooks (e.g. Claude Code auto mode) do not rewrite or reject docs/fetch lookups.
	if agentprompt.IsReadOnlyUtilitySubagent(opts.subagentType) {
		return PreparedContext{}, false
	}

	subagentType := strings.TrimSpace(opts.subagentType)
	req := PreparedContextInput{
		SubagentType:     subagentType,
		DelegationPrompt: prompt,
		ProjectRoot:      projectRoot,
		IncludeTDD:       true,
		Host:             agentprompt.NormalizePromptHost(opts.vendor),
		HostModel:        strings.TrimSpace(opts.hostModel),
		CompactContext:   true,
		SkipAuditPersist: opts.skipAuditPersist,
		Constraints:      opts.constraints,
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
	if prepErr == nil && prepared.Prompt != "" {
		return prepared, true
	}
	return PreparedContext{}, false
}

func buildHookKernelContext(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, prompt string, opts hydratePromptOpts) (string, bool) {
	prepared, ok := buildHookPreparedContext(ctx, sec, sp, projectRoot, prompt, opts)
	if !ok {
		return "", false
	}
	return prepared.Prompt, true
}

func runPreSubagentHookExplain(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot, vendor string, in io.Reader, out io.Writer) error {
	var rawPrompt, subagentType, hostModel string
	var constraints agentprompt.SeatConstraints

	if strings.EqualFold(strings.TrimSpace(vendor), "claude_code") {
		hookIn, ok := parseClaudeCodeHookInput(in, "pre-subagent explain")
		if !ok || hookIn.ToolInput == nil {
			return encodeHookJSON(out, preSubagentExplainOutput{Vendor: vendor})
		}
		rawPrompt, _ = hookIn.ToolInput["prompt"].(string)
		subagentType, _ = hookIn.ToolInput["subagent_type"].(string)
		hostModel = extractHostModelFromArgs(hookIn.ToolInput)
		constraints = agentprompt.ParseSeatConstraints(hookIn.ToolInput)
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
	}

	prepared, ok := buildHookPreparedContext(ctx, sec, sp, projectRoot, rawPrompt, hydratePromptOpts{
		vendor:           vendor,
		subagentType:     subagentType,
		hostModel:        hostModel,
		skipAuditPersist: true,
		constraints:      constraints,
	})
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
	const subagentInstructionsSep = "\n\n## Subagent Specific Instructions\n"
	// Idempotency without spoofability (Issue #1906): only suppress re-hydration when the
	// prompt's prefix before subagentInstructionsSep matches the exact kernel-assembled
	// context for the trailing inner prompt (untrusted headings or fake hashes cannot match).
	if idx := strings.Index(prompt, subagentInstructionsSep); idx > 0 {
		inner := prompt[idx+len(subagentInstructionsSep):]
		if expectedCtx, ok := buildHookKernelContext(ctx, sec, sp, projectRoot, inner, opts); ok && prompt[:idx] == expectedCtx {
			return prompt, false
		}
	}
	kernelCtx, ok := buildHookKernelContext(ctx, sec, sp, projectRoot, prompt, opts)
	if !ok {
		return prompt, false
	}
	return fmt.Sprintf("%s%s%s", kernelCtx, subagentInstructionsSep, prompt), true
}

func runClaudeCodePreSubagentHook(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, in io.Reader, out io.Writer) error {
	if sp == nil {
		return nil
	}

	hookIn, ok := parseClaudeCodeHookInput(in, "pre-subagent claude_code")
	if !ok {
		return nil
	}

	if hookIn.ToolName != "Agent" || hookIn.ToolInput == nil {
		return nil
	}

	rawPrompt, ok := hookIn.ToolInput["prompt"].(string)
	if !ok || strings.TrimSpace(rawPrompt) == "" {
		return nil
	}

	subagentType, _ := hookIn.ToolInput["subagent_type"].(string)
	kernelCtx, ok := buildHookKernelContext(ctx, sec, sp, projectRoot, rawPrompt, hydratePromptOpts{
		vendor:       agentprompt.HostClaudeCode,
		subagentType: subagentType,
		hostModel:    extractHostModelFromArgs(hookIn.ToolInput),
		constraints:  agentprompt.ParseSeatConstraints(hookIn.ToolInput),
	})
	if !ok {
		return nil
	}

	// Best-effort attribution recording so `zqk agent usage ingest` can correlate subagent
	// token spend back to target persona, context hash, and kernel object.
	if strings.TrimSpace(projectRoot) != "" {
		attr := swarm.ExtractKernelAttributionFromText(kernelCtx + "\n" + rawPrompt)
		attr.Vendor = swarm.UsageVendorClaudeCode
		attr.SessionID = strings.TrimSpace(hookIn.SessionID)
		attr.SubagentType = strings.TrimSpace(subagentType)
		if attr.KernelObjectID == "" {
			attr.KernelObjectID = extractKernelTaskID(rawPrompt)
		}
		if attr.ContextHash != "" || attr.Persona != "" || attr.KernelObjectID != "" || attr.SubagentType != "" {
			_ = swarm.AppendSubagentAttribution(projectRoot, attr)
		}
	}

	// Deliver ZQK kernel context via additionalContext without emitting updatedInput so
	// tool_input.prompt remains byte-identical (required by Claude Code auto mode).
	// Do NOT emit permissionDecision: leaving it unset preserves the operator's normal permission prompt.
	hookOut := claudeCodePreToolUseOutput{
		HookSpecificOutput: claudeCodePreToolUseSpecific{
			HookEventName:     "PreToolUse",
			AdditionalContext: kernelCtx,
		},
	}
	return encodeHookJSON(out, hookOut)
}

func emitHookDecision(out io.Writer, decision string, overwrite map[string]any) error {
	hookOut := antigravityHookOutput{
		Decision:  decision,
		Overwrite: overwrite,
	}
	return encodeHookJSON(out, hookOut)
}

func encodeHookJSON(out io.Writer, payload any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}
