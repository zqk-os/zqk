package agent

import (
	stdcontext "context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/storage"
)

func NewPrepareContextCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentPrepareContextCommandBuilder()
	if cmd.Flags().Lookup("host") == nil {
		cmd.Flags().String("host", "", "Target agent host (claude_code, antigravity, cursor, generic; auto-detected when omitted)")
	}
	if cmd.Flags().Lookup("tier") == nil {
		cmd.Flags().String("tier", "", "Optional model routing tier override (fast, standard, heavy, local, inherit)")
	}
	if cmd.Flags().Lookup("model") == nil {
		cmd.Flags().String("model", "", "Optional explicit model alias or identifier override (takes precedence over --tier)")
	}
	if cmd.Flags().Lookup("scope") == nil {
		cmd.Flags().String("scope", "", "Context breadth profile (narrow, standard, broad; default: standard)")
	}
	if cmd.Flags().Lookup("breadth") == nil {
		cmd.Flags().String("breadth", "", "Alias for --scope (narrow, standard, broad)")
	}
	if cmd.Flags().Lookup("template") == nil {
		cmd.Flags().String("template", "", "Optional active CAS prompt_template ID (PROMPT-*) to compose (fails closed if missing or archived)")
	}
	if cmd.Flags().Lookup("max-tokens") == nil {
		cmd.Flags().Int("max-tokens", 0, "Optional fail-closed token budget ceiling for composed context")
	}
	if cmd.Flags().Lookup("compact") == nil {
		cmd.Flags().Bool("compact", false, "Emit a compact brief (skill refs/paths only, without inlining full linked skill bodies)")
	}
	if cmd.Flags().Lookup("read-only") == nil {
		cmd.Flags().Bool("read-only", false, "Assemble a read-only brief (omits mandatory mutation steps and mutation-only skills)")
	}
	if cmd.Flags().Lookup("no-kernel-write") == nil {
		cmd.Flags().Bool("no-kernel-write", false, "Assemble a clone-worker brief that omits kernel mutation mandates and instructs the worker not to write to the kernel")
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if _, err := cli.RequireInitializedProjectRoot(cmd); err != nil {
			return err
		}
		return cli.WithProcessor(runPrepareContext)(cmd, args)
	}
	return cmd
}

func runPrepareContext(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	return withProcStorage(proc, func(ctx stdcontext.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) error {
		input, err := parsePrepareContextInput(cmd, args, proc.ProjectRoot())
		if err != nil {
			return err
		}
		prepared, err := AssemblePreparedContext(ctx, sec, sp, input)
		if err != nil {
			return err
		}

		if cli.GetFormat(cmd) == cli.FormatAgentPrompt {
			return cli.WriteOutput(cmd, []byte(prepared.Prompt+"\n"))
		}

		payload := buildPrepareContextOutputPayload(proc.ProjectRoot(), prepared)
		return cli.FormatOutput(cmd, payload)
	})
}

func parsePrepareContextInput(cmd *cobra.Command, args []string, projectRoot string) (PreparedContextInput, error) {
	var flags clipkg.FlagBag
	personaRef := flags.String(cmd, "persona-ref")
	taskDesc := flags.String(cmd, "description")
	includeTDD := flags.Bool(cmd, "tdd")
	depth := flags.Int(cmd, "depth")
	taskFlag := flags.String(cmd, "task")
	taskIDFlag := flags.String(cmd, "task-id")
	hostFlag := flags.String(cmd, "host")
	tierFlag := flags.String(cmd, "tier")
	modelFlag := flags.String(cmd, "model")
	scopeFlag := flags.String(cmd, "scope")
	breadthFlag := flags.String(cmd, "breadth")
	templateFlag := flags.String(cmd, "template")
	maxTokensFlag := flags.Int(cmd, "max-tokens")
	compactFlag := flags.Bool(cmd, "compact")
	readOnlyFlag := flags.Bool(cmd, "read-only")
	noKernelWriteFlag := flags.Bool(cmd, "no-kernel-write")
	if err := flags.Err(); err != nil {
		return PreparedContextInput{}, err
	}
	if err := agentprompt.ValidatePromptHost(hostFlag); err != nil {
		return PreparedContextInput{}, err
	}
	if trimmedTier := strings.TrimSpace(tierFlag); trimmedTier != "" {
		if _, ok := router.ParseModelTier(trimmedTier); !ok {
			return PreparedContextInput{}, errfmt.Errorf("unsupported --tier %q: expected one of fast, standard, heavy, local, inherit", tierFlag)
		}
	}
	resolvedScope, err := resolvePrepareContextScope(scopeFlag, breadthFlag)
	if err != nil {
		return PreparedContextInput{}, err
	}
	if compactFlag && strings.TrimSpace(scopeFlag) == "" && strings.TrimSpace(breadthFlag) == "" {
		resolvedScope = agentprompt.ContextScopeNarrow
	}
	taskID, err := resolvePrepareContextTaskID(args, taskFlag, taskIDFlag)
	if err != nil {
		return PreparedContextInput{}, err
	}
	var constraints agentprompt.SeatConstraints
	var workClass agentprompt.WorkClass
	if readOnlyFlag {
		constraints.ReadOnly = true
		workClass = agentprompt.WorkClassReadOnly
	}
	if noKernelWriteFlag {
		constraints.NoKernelWrites = true
	}
	return PreparedContextInput{
		TaskID:              taskID,
		Persona:             strings.TrimSpace(personaRef),
		Description:         strings.TrimSpace(taskDesc),
		ProjectRoot:         projectRoot,
		Depth:               depth,
		IncludeTDD:          includeTDD,
		Host:                strings.TrimSpace(hostFlag),
		Tier:                strings.TrimSpace(tierFlag),
		Model:               strings.TrimSpace(modelFlag),
		Scope:               resolvedScope,
		WorkClass:           workClass,
		CompactContext:      compactFlag,
		OmitMutationMandate: noKernelWriteFlag,
		Constraints:         constraints,
		TemplateID:          strings.TrimSpace(templateFlag),
		MaxTokens:           maxTokensFlag,
		RequirePersona:      true,
	}, nil
}

func resolvePrepareContextScope(scopeFlag, breadthFlag string) (agentprompt.ContextScope, error) {
	scopeFlag = strings.TrimSpace(scopeFlag)
	breadthFlag = strings.TrimSpace(breadthFlag)
	if scopeFlag != "" && breadthFlag != "" && !strings.EqualFold(scopeFlag, breadthFlag) {
		return "", errfmt.Errorf("conflicting flags: --scope=%q and --breadth=%q; specify only one breadth profile", scopeFlag, breadthFlag)
	}
	rawScope := scopeFlag
	if rawScope == "" {
		rawScope = breadthFlag
	}
	if err := agentprompt.ValidateContextScope(rawScope); err != nil {
		return "", err
	}
	return agentprompt.NormalizeContextScope(rawScope), nil
}

func resolvePrepareContextTaskID(args []string, taskFlag, taskIDFlag string) (string, error) {
	taskID := ""
	if len(args) > 0 {
		taskID = strings.TrimSpace(args[0])
	}
	taskFlag = strings.TrimSpace(taskFlag)
	taskIDFlag = strings.TrimSpace(taskIDFlag)

	// Negative adversarial boundary: detect conflicting flag invocations
	if taskFlag != "" && taskIDFlag != "" && taskFlag != taskIDFlag {
		return "", errfmt.Errorf("conflicting flags: --task=%q and --task-id=%q; specify only one task flag or supply a single positional argument", taskFlag, taskIDFlag)
	}

	// Negative adversarial boundary: reject malformed task identifiers across positional and flags
	for _, flagVal := range []string{taskFlag, taskIDFlag, taskID} {
		if flagVal == "" {
			continue
		}
		if strings.ContainsAny(flagVal, " \t\r\n") {
			return "", errfmt.Errorf("malformed task identifier %q: must not contain whitespace", flagVal)
		}
		if strings.Contains(flagVal, "..") || strings.ContainsAny(flagVal, `/\"'<>|&;$`+"`") {
			return "", errfmt.Errorf("malformed task identifier %q: contains invalid characters", flagVal)
		}
	}

	// Positional argument takes precedence or matches; if positional is empty, resolve from flags.
	if taskID == "" {
		if taskFlag != "" {
			taskID = taskFlag
		} else if taskIDFlag != "" {
			taskID = taskIDFlag
		}
	}
	return taskID, nil
}

func buildPrepareContextOutputPayload(root string, prepared PreparedContext) map[string]any {
	sov := nodesovereignty.Assess(root)
	payload := map[string]any{
		"prompt":                   prepared.Prompt,
		objects.FieldKeyPersonaRef: prepared.Persona,
		"task_id":                  prepared.TaskID,
		"host":                     prepared.Host,
		"scope":                    string(prepared.Scope),
		"context_hash":             prepared.ContextHash,
		"recommended_tier":         string(prepared.RecommendedTier),
		"recommended_model":        prepared.RecommendedModel,
		"routing_source":           string(prepared.RoutingSource),
		"dependency_count":         prepared.DependencyCount,
		"context_size":             prepared.SizeReport,
		"hint":                     "Paste prompt into subagent launch; do not cold-start without this context.",
		"seated_root":              root,
		"root_id":                  hostservice.RootID(root),
		"node_sovereignty":         sov,
	}
	if prepared.WorkClass != "" {
		payload["work_class"] = string(prepared.WorkClass)
	}
	if prepared.TemplateID != "" {
		payload["template_id"] = prepared.TemplateID
	}
	if prepared.Task != nil {
		payload["task_kind"] = prepared.Task[objects.FieldKeyKind]
	}
	if sov.Severity != nodesovereignty.SeverityOK && sov.ATTN != "" {
		payload["hint"] = sov.ATTN + " — " + payload["hint"].(string)
	}
	return payload
}
