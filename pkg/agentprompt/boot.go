package agentprompt

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// One-signal TPM boot and subagent fan-out prompt_template IDs (kernel objects).
const (
	BootTPMOrchestratorTemplateID  = "PROMPT-BOOT-TPM-ORCHESTRATOR"
	FanoutSubagentWorkerTemplateID = "PROMPT-FANOUT-SUBAGENT-WORKER"

	PromptTemplateSourceCAS      = "cas"
	PromptTemplateSourceFallback = "fallback"

	PreSubagentHookSubcommand = "agent hook pre-subagent"
)

// PromptTemplateResolution captures the resolved prompt_template content and provenance.
type PromptTemplateResolution struct {
	TemplateID string `json:"template_id" yaml:"template_id"`
	Title      string `json:"title,omitempty" yaml:"title,omitempty"`
	Body       string `json:"body,omitempty" yaml:"body,omitempty"`
	Source     string `json:"source" yaml:"source"`
	Warning    string `json:"warning,omitempty" yaml:"warning,omitempty"`
}

// ResolvePromptTemplate loads a prompt_template object from CAS.
// When explicit is true, a missing or invalid template fails closed with an error.
// When explicit is false, a missing template falls back gracefully to a built-in
// contract with an explicit warning.
func ResolvePromptTemplate(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	templateID string,
	explicit bool,
) (PromptTemplateResolution, error) {
	id := strings.TrimSpace(templateID)
	if id == "" {
		if explicit {
			return PromptTemplateResolution{}, fmt.Errorf("prompt_template id is required when --template is specified")
		}
		id = BootTPMOrchestratorTemplateID
	}

	if err := validateTemplateID(id); err != nil {
		return PromptTemplateResolution{}, err
	}

	if sp != nil {
		obj, err := sp.Read(ctx, secCtx, id)
		if err == nil && obj != nil {
			kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
			if kind != "" && kind != objects.KindPromptTemplate {
				if explicit {
					return PromptTemplateResolution{}, fmt.Errorf("object %q has kind %q, expected %q", id, kind, objects.KindPromptTemplate)
				}
				return fallbackPromptResolution(id, fmt.Sprintf("object %s has kind %q instead of %s; using built-in fallback", id, kind, objects.KindPromptTemplate)), nil
			}
			body := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPromptBody))
			if body != "" {
				return PromptTemplateResolution{
					TemplateID: id,
					Title:      strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)),
					Body:       body,
					Source:     PromptTemplateSourceCAS,
				}, nil
			}
			if explicit {
				return PromptTemplateResolution{}, fmt.Errorf("prompt_template %q in CAS has empty %s", id, objects.FieldKeyPromptBody)
			}
			return fallbackPromptResolution(id, fmt.Sprintf("prompt_template %s in CAS has empty %s; using built-in fallback", id, objects.FieldKeyPromptBody)), nil
		}
	}

	if explicit {
		return PromptTemplateResolution{}, fmt.Errorf("prompt_template %q not found in CAS", id)
	}
	return fallbackPromptResolution(id, fmt.Sprintf("prompt_template %s not found in CAS; using built-in fallback (seed via `%s`)", id, paths.CLIInvocation("system upgrade"))), nil
}

func validateTemplateID(id string) error {
	if strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("malformed prompt_template id %q: must not contain whitespace", id)
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, `/\"'<>|&;$`+"`") {
		return fmt.Errorf("malformed prompt_template id %q: contains invalid characters", id)
	}
	return nil
}

func fallbackPromptResolution(id, warning string) PromptTemplateResolution {
	return PromptTemplateResolution{
		TemplateID: id,
		Title:      fallbackPromptTitle(id),
		Body:       fallbackPromptBody(id),
		Source:     PromptTemplateSourceFallback,
		Warning:    warning,
	}
}

func fallbackPromptTitle(id string) string {
	switch id {
	case BootTPMOrchestratorTemplateID:
		return "One-Signal TPM Orchestrator Boot Directive (Fallback)"
	case FanoutSubagentWorkerTemplateID:
		return "Subagent Worker Fan-Out Directive (Fallback)"
	default:
		return "Prompt Template Fallback: " + id
	}
}

func fallbackPromptBody(id string) string {
	switch id {
	case FanoutSubagentWorkerTemplateID:
		return paths.RewriteCanonicalCLIInvocations(
			"SUBAGENT WORKER FAN-OUT DIRECTIVE (`" + FanoutSubagentWorkerTemplateID + "`):\n" +
				"- Execute strictly inside your assigned isolated worktree/branch; never mutate the primary checkout.\n" +
				"- Honor the PreToolUse `" + paths.CLIInvocation(PreSubagentHookSubcommand) + "` hook boundary — NEVER bypass or suppress pre-subagent context injection.\n" +
				"- Follow strict TDD (`go test -race` on all touched packages) and verify zero regressions before reporting completion.\n" +
				"- Report concise mutation evidence (modified paths, commit SHA, PR URL, exact test output) back to the orchestrating TPM.",
		)
	case BootTPMOrchestratorTemplateID:
		return paths.RewriteCanonicalCLIInvocations(
			"ONE-SIGNAL TPM ORCHESTRATOR BOOT DIRECTIVE (`" + BootTPMOrchestratorTemplateID + "`):\n" +
				"- Operate at TPM process-admin altitude (`PER-COMMUNITY-TPM`): plan, groom, dispatch atomic BLIs, verify evidence, and maintain the 3-plan runway without editing application source files directly.\n" +
				"- Hydrate live state from `" + paths.CLIInvocation("workflow whats-next") + "` and pending correspondence from `" + paths.CLIInvocation("feed pending") + "`.\n" +
				"- Route subagents by model tier: `heavy` for TPM/architecture/security, `standard` for implementation craftsmen, `fast` for search/triage/scouts.\n" +
				"- Fan out worker subagents using `" + FanoutSubagentWorkerTemplateID + "` and `" + paths.CLIInvocation("agent prepare-context") + "` while strictly honoring the PreToolUse `" + paths.CLIInvocation(PreSubagentHookSubcommand) + "` hook boundary (NEVER bypass pre-subagent).\n" +
				"- Advance autonomously across milestone transitions without yielding to idle.",
		)
	default:
		return "Execute using kernel-grounded context and honor `" + paths.CLIInvocation(PreSubagentHookSubcommand) + "`."
	}
}
