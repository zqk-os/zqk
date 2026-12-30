package agent

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	claudeCodePreToolUseEvent    = "PreToolUse"
	claudeCodeSubagentStartEvent = "SubagentStart"
	// Claude Code replaces any hook additionalContext longer than 10,000 characters with a
	// file path and a short preview it never asks the model to read. Bytes bound UTF-16 length.
	claudeCodeAdditionalContextLimit = 10000
)

// runClaudeCodeSubagentStartHook answers a Claude Code SubagentStart event. Its
// additionalContext is injected into the subagent's own conversation before its first
// prompt. The event carries agent_type but not the delegated prompt, so this is the
// standing context only; task context rides on the PreToolUse updatedInput. SubagentStart
// cannot block a launch, so strict composition failures return an error (non-zero exit).
func runClaudeCodeSubagentStartHook(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string, hookOpts preSubagentHookOpts, hookIn claudeCodeHookInput, out io.Writer) error {
	templateID := strings.TrimSpace(hookOpts.templateID)
	strict := templateID != "" || hookOpts.maxTokens > 0
	if sp == nil {
		if templateID != "" {
			return errfmt.Errorf("prompt template %q cannot be resolved: storage unavailable (fail-closed)", templateID)
		}
		return nil
	}
	agentType := strings.TrimSpace(hookIn.AgentType)
	if agentprompt.IsReadOnlyUtilitySubagent(agentType) && !strict {
		return nil
	}

	prepared, err := AssemblePreparedContext(ctx, sec, sp, PreparedContextInput{
		SubagentType:         agentType,
		Description:          standingContextDescription(agentType),
		ProjectRoot:          projectRoot,
		IncludeTDD:           true,
		Host:                 agentprompt.HostClaudeCode,
		CompactContext:       true,
		SkipAuditPersist:     true,
		Scope:                agentprompt.ContextScopeNarrow,
		OmitMutationMandate:  true,
		OmitTaskSteps:        true,
		IncludeProjectIntent: true,
		TemplateID:           templateID,
		MaxTokens:            hookOpts.maxTokens,
		StrictTokenBudget:    hookOpts.maxTokens > 0,
	})
	if err != nil {
		if strict {
			return err
		}
		return nil
	}
	if strings.TrimSpace(prepared.Prompt) == "" {
		return nil
	}
	payload := claudeCodePreToolUseOutput{
		HookSpecificOutput: claudeCodePreToolUseSpecific{
			HookEventName:     claudeCodeSubagentStartEvent,
			AdditionalContext: clipClaudeCodeAdditionalContext(prepared.Prompt),
		},
	}
	if !hookOpts.rawOutput {
		payload.SystemMessage = claudeCodeSystemMessage(standingContextDescription(agentType), "zqk: injected standing kernel context")
		payload.SuppressOutput = true
	}
	return encodeHookJSON(out, payload)
}

func standingContextDescription(agentType string) string {
	if agentType == "" {
		agentType = "delegated"
	}
	return fmt.Sprintf("Standing kernel context for the %s subagent; the delegated task is the prompt you received", agentType)
}

func clipClaudeCodeAdditionalContext(s string) string {
	if len(s) <= claudeCodeAdditionalContextLimit {
		return s
	}
	footer := fmt.Sprintf("\n\n... [standing context truncated at the Claude Code hook limit; run `%s agent prepare-context` for the full bundle]\n", brand.ExecutableName())
	cut := claudeCodeAdditionalContextLimit - len(footer)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + footer
}
