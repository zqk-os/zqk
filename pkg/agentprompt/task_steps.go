package agentprompt

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/objects"
)

// FormatTaskStepsPromptSection formats task steps into explicit sequential Markdown instructions.
// If stepsRaw is empty or nil and workClass requires coding/implementation, it synthesizes
// structured default execution steps to prevent compact LLMs from falling into unguided read loops.
func FormatTaskStepsPromptSection(stepsRaw any, workClass WorkClass) string {
	return FormatTaskStepsPromptSectionForHost(stepsRaw, workClass, HostAuto, "")
}

// FormatTaskStepsPromptSectionForHost formats task steps with host-appropriate tool and
// verification guidance (e.g. native file-edit tools and language-aware test commands for Claude Code).
// For read-only/audit work classes, mutation steps are never emitted; concise read-only verification
// guidance is returned instead.
func FormatTaskStepsPromptSectionForHost(stepsRaw any, workClass WorkClass, host, projectRoot string) string {
	return FormatTaskStepsPromptSectionWithConstraints(stepsRaw, workClass, host, projectRoot, SeatConstraints{})
}

// FormatTaskStepsPromptSectionWithConstraints formats task steps while honoring explicit
// parent seat constraints (read_only, no_kernel_writes, no_external_writes) (Issue #2718).
func FormatTaskStepsPromptSectionWithConstraints(stepsRaw any, workClass WorkClass, host, projectRoot string, constraints SeatConstraints) string {
	if constraints.ReadOnly || workClass.IsReadOnly() {
		return strings.TrimSpace(`## Read-Only Verification Mode
- Inspect and verify only; do not modify files, kernel objects, or repository state.
- Report findings with concrete file paths, line references, or verification output.`)
	}
	if workClass.IsProcessAdmin() {
		exe := brand.ExecutableName()
		if constraints.NoKernelWrites {
			return strings.TrimSpace(`## Planning Proposal Mode (No Kernel Writes)
- Parent constraint (` + "`no_kernel_writes`" + `) is active: do NOT create, update, link, or promote Knowledge Kernel objects.
- Inspect current kernel state read-only and return a concrete proposal to the parent session.
- Do NOT directly edit application source files.`)
		}
		return strings.TrimSpace(fmt.Sprintf(`## Process-Admin Mandate (TPM Altitude)
- Operate at the process-admin altitude (`+"`POL-AGENT-TPM-PROCESS-ADMIN-001`"+`): strategy, planning, grooming, kernel object administration, and peer orchestration.
- You ARE authorized and expected to mint, update, link, and promote Knowledge Kernel objects via the `+"`%s`"+` CLI (e.g. `+"`%s new`"+`, `+"`%s object update`"+`, `+"`%s object promote`"+`, `+"`%s workflow whats-next`"+`, `+"`%s feed`"+`).
- Maintain the 3-plan execution runway (`+"`POL-AGENT-THREE-PLAN-RUNWAY-001`"+`, `+"`POL-AGENT-TPM-GROOM-AHEAD-001`"+`), honor `+"`CAP_LOOP_CONTRACT`"+` (`+"`%s explain CAP_LOOP_CONTRACT`"+`), enforce plan-scoped branches/PRs (`+"`POL-CODE-BRANCH-001`"+`, `+"`POL-WORKFLOW-002`"+`), and track directed peer handoffs with hourglass ack (`+"`POL-AGENT-ORCH-HOURGLASS-001`"+`).
- Do NOT directly edit application source files, write production code, or claim peer implementation BLIs; delegate code mutations to isolated peer craftsmen.`, exe, exe, exe, exe, exe, exe, exe))
	}
	if workClass.IsPlanning() {
		if constraints.NoKernelWrites {
			return strings.TrimSpace(`## Planning Proposal Mode (No Kernel Writes)
- Produce a clear planning or architectural proposal for the parent session.
- Parent constraint (` + "`no_kernel_writes`" + `) is active: do NOT create, update, link, or promote Knowledge Kernel objects.
- Code-change steps and test-suite mutation gates do not apply.`)
		}
		return strings.TrimSpace(`## Planning & Design Execution
- Analyze the task, requirements, and linked skills to produce the requested plan, design, or specification.
- Code-change steps and test-suite mutation gates do not apply unless explicitly requested.`)
	}

	var steps []map[string]any
	switch s := stepsRaw.(type) {
	case []map[string]any:
		steps = s
	case []any:
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				steps = append(steps, m)
			}
		}
	}

	if len(steps) == 0 {
		if !workClass.IsCode() {
			return ""
		}
		if constraints.NoKernelWrites {
			return strings.TrimSpace(`## Clone Worker Mode (No Kernel Writes)
- Parent constraint (` + "`no_kernel_writes`" + `) is active: do NOT mutate ` + "`.zqk/process`" + ` or kernel CAS objects from this clone.
- Ignore kernel mutation/evidence-persistence mandates; implement and test your changes in this working tree/clone and return changed paths, commit SHAs, and test output to the orchestrator.`)
		}
		return formatDefaultCodeTaskSteps(host, projectRoot)
	}

	return formatExplicitTaskSteps(steps, workClass)
}

func formatDefaultCodeTaskSteps(host, projectRoot string) string {
	if NormalizePromptHost(host) == HostClaudeCode {
		exe := brand.ExecutableName()
		verifyStep := fmt.Sprintf("Run the project's test and lint suite (or `%s test discover` / `%s test run`) to confirm zero regressions and acceptance criteria pass.", exe, exe)
		if IsGoProject(projectRoot) {
			verifyStep = fmt.Sprintf("Run the Go test and lint suite (e.g. `go test ./...` or `%s test run`) to confirm zero regressions and acceptance criteria pass.", exe)
		}
		return strings.TrimSpace(fmt.Sprintf(`## Mandatory Execution Steps (Mutation Evidence Required)
Execute following steps in order to avoid read-looping and ensure mutation evidence:
1. **Scope & Existing Test Inspection**
   - Read target file(s) and existing tests to verify baseline behavior.
2. **Code Implementation & Mutation**
   - Apply necessary edits using your host's native file-edit tools satisfying requirements.
3. **Automated Verification & Regression Check**
   - %s
4. **Completion & Mutation Evidence Summary**
   - Provide concise completion summary referencing the modified paths.`, verifyStep))
	}
	// Synthesize mandatory execution steps for coding tasks without explicit task_steps
	return strings.TrimSpace(`## Mandatory Execution Steps (Mutation Evidence Required)
Execute following steps in order to avoid read-looping and ensure mutation evidence:
1. **Scope & Existing Test Inspection**
   - Read target file(s) and existing tests to verify baseline behavior.
2. **Code Implementation & Mutation**
   - Apply necessary edits via write_code or write_file satisfying requirements.
3. **Automated Verification & Regression Check**
   - Run tests to confirm zero regressions and acceptance criteria pass.
4. **Completion & Mutation Evidence Summary**
   - Provide concise completion summary referencing the modified paths.`)
}

func formatExplicitTaskSteps(steps []map[string]any, workClass WorkClass) string {
	var sb strings.Builder
	sb.WriteString("## Sequenced Task Steps (Mandatory Execution Order)\n")
	if workClass.IsCode() {
		sb.WriteString("Execute following steps in order to avoid read-looping and ensure mutation evidence:\n")
	} else {
		sb.WriteString("Execute the following steps in order:\n")
	}
	for idx, step := range steps {
		title, _ := step[objects.FieldKeyTitle].(string)
		desc, _ := step[objects.FieldKeyDescription].(string)
		status, _ := step[objects.FieldKeyStatus].(string)
		cmd, _ := step[objects.FieldKeyCommand].(string)
		if title == "" {
			title = fmt.Sprintf("Step %d", idx+1)
		}
		fmt.Fprintf(&sb, "%d. **%s**", idx+1, title)
		if status != "" {
			fmt.Fprintf(&sb, " [%s]", status)
		}
		sb.WriteString("\n")
		if desc != "" {
			fmt.Fprintf(&sb, "   - %s\n", desc)
		}
		if cmd != "" {
			fmt.Fprintf(&sb, "   - Verification Command: `%s`\n", cmd)
		}
	}
	return strings.TrimSpace(sb.String())
}
