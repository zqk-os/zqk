package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/supervision"
)

// Every cognition entry (CLI prepare-context, seat-worker AgentX) must call
// AssemblePreparedContext. Do not rebuild a thinner prompt beside this.

var (
	errPreparedContextRequired = errfmt.Errorf("prepared context required: task_id or description")
	errPreparedContextStorage  = errfmt.Errorf("prepared context required: storage unavailable")
)

// ErrPersonaNotFound is matched with errors.Is when an explicit persona ref names no persona.
var ErrPersonaNotFound = errors.New("persona not found")

// PersonaNotFoundError reports an explicit PER-* persona ref that resolves to no persona object.
type PersonaNotFoundError struct {
	PersonaRef string
	Cause      error
}

func (e *PersonaNotFoundError) Error() string {
	return fmt.Sprintf("persona %q not found in this project (list personas with '%s object list persona')",
		e.PersonaRef, brand.ExecutableName())
}

func (e *PersonaNotFoundError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrPersonaNotFound}
	}
	return []error{ErrPersonaNotFound, e.Cause}
}

// isKernelPersonaRef reports whether ref is a kernel persona ID rather than a host roster
// alias (for example "zqk-tpm") or a free-form subagent type.
func isKernelPersonaRef(ref string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(ref)), "PER-")
}

// requireExistingPersona fails closed when ref is a kernel persona ID that is missing or
// resolves to a non-persona object.
func requireExistingPersona(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, ref string) (map[string]any, error) {
	ref = strings.TrimSpace(ref)
	if !isKernelPersonaRef(ref) {
		return nil, nil
	}
	obj, err := sp.Read(ctx, sec, ref)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) || strings.Contains(strings.ToLower(err.Error()), "object not found") {
			return nil, &PersonaNotFoundError{PersonaRef: ref, Cause: err}
		}
		return nil, errfmt.Newf("read persona %s", ref).Wrap(err)
	}
	if obj == nil || objects.GetString(obj, objects.FieldKeyKind) != objects.KindPersona {
		return nil, &PersonaNotFoundError{PersonaRef: ref}
	}
	return obj, nil
}

// Seat-worker attach caps. AssemblePreparedContext still builds the full
// kernel bundle (CLI prepare-context stays rich); only the 7B user message
// is clipped so a 33KB dump cannot eat a third of the 32k window.
// prompts stay under ~8KB without this clip, or the 7B window grows.
const (
	seatWorkerSteerCap          = 4000
	seatWorkerPreparedPromptCap = 8000
)

func clipSeatWorkerPromptPart(s string, capBytes int, label string, class agentprompt.WorkClass) string {
	if capBytes <= 0 || len(s) <= capBytes {
		return s
	}
	return s[:capBytes] + "\n\n" + seatWorkerPromptTruncationFooter(label, class)
}

func seatWorkerPromptTruncationFooter(label string, class agentprompt.WorkClass) string {
	p := brand.NamespacePrefix() + "_"
	var next string
	switch {
	case class.IsDocsEval():
		next = fmt.Sprintf(
			"Use %sread_file or %sread_code on documentation or evaluation paths named in the task, "+
				"then use %swrite_file to save outputs.",
			p, p, p,
		)
	case class.IsProcessAdmin():
		next = fmt.Sprintf(
			"Use the %s CLI to inspect, mint, update, or promote planning objects and coordinate peers without editing application source files.",
			brand.ExecutableName(),
		)
	case class.IsReadOnly():
		next = fmt.Sprintf(
			"Use %sread_file or %sread_code to inspect paths named in the task and report read-only findings without modifying files.",
			p, p,
		)
	default:
		next = fmt.Sprintf(
			"Use %sobserver_search or %sread_file on existing paths named in the remaining context, "+
				"then use %swrite_code or %swrite_file to make changes.",
			p, p, p, p,
		)
	}
	return fmt.Sprintf(
		"... [%s TRUNCATED FOR WINDOW] Full text remains in task objects. %s",
		label, next,
	)
}

// PreparedContextInput is the shared warm-start contract for agent cognition.
type PreparedContextInput struct {
	TaskID              string
	Persona             string
	SubagentType        string
	Description         string
	DelegationPrompt    string
	ProjectRoot         string
	Depth               int
	IncludeTDD          bool
	Host                string
	Tier                string
	Model               string
	HostModel           string
	Complexity          string
	Scope               agentprompt.ContextScope
	WorkClass           agentprompt.WorkClass
	CompactContext      bool
	OmitMutationMandate bool
	SkipAuditPersist    bool
	Supervision         *supervision.SupervisionEnvelope
	Constraints         agentprompt.SeatConstraints
	TemplateID          string
	MaxTokens           int
	StrictTokenBudget   bool
	// IncludeProjectIntent adds the active vision and mission as a "## Project Intent" block.
	IncludeProjectIntent bool
	// OmitTaskSteps drops role/task step sections for standing context composed without the
	// delegated brief, which could otherwise contradict constraints only that brief states.
	OmitTaskSteps bool
	// RequirePersona fails closed with PersonaNotFoundError when Persona is a PER-* ID that
	// does not resolve to a persona object (operator-supplied --persona-ref).
	RequirePersona bool
}

// PreparedContext is the kernel bundle + prompt that must exist before AgentX runs.
type PreparedContext struct {
	Prompt           string
	Persona          string
	TaskID           string
	TemplateID       string
	Title            string
	Host             string
	Scope            agentprompt.ContextScope
	ContextHash      string
	RecommendedTier  router.ModelTier
	RecommendedModel string
	RoutingSource    router.ModelRoutingSource
	RoutingLine      string
	Task             map[string]any
	Deps             []map[string]any
	BundleJSON       string
	DependencyCount  int
	WorkClass        agentprompt.WorkClass
	ExecRoot         string
	SizeReport       agentprompt.ContextSizeReport
	Constraints      agentprompt.SeatConstraints
	Attributions     []agentprompt.ContextBlockAttribution
}

func (p *PreparedContext) HasSemanticContext() bool {
	hasSemanticPayload := func(obj map[string]any) bool {
		if obj == nil {
			return false
		}
		if strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription)) != "" {
			return true
		}
		if ac, ok := obj[objects.FieldKeyAcceptanceCriteria].([]any); ok && len(ac) > 0 {
			return true
		}
		if strings.TrimSpace(objects.GetString(obj, "problem_statement")) != "" {
			return true
		}
		return false
	}
	if hasSemanticPayload(p.Task) {
		return true
	}
	for _, dep := range p.Deps {
		if hasSemanticPayload(dep) {
			return true
		}
	}
	return false
}

// AssemblePreparedContext loads the task subgraph and builds the same prompt
// as `zqk agent prepare-context`. Callers must not fall back to steer-only text.
func AssemblePreparedContext(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
) (PreparedContext, error) {
	if sp == nil || sec == nil {
		return PreparedContext{}, errPreparedContextStorage
	}

	taskID, desc, persona, templateID, scope, err := validatePreparedContextInput(in)
	if err != nil {
		return PreparedContext{}, err
	}
	if in.RequirePersona {
		if _, err := requireExistingPersona(ctx, sec, sp, persona); err != nil {
			return PreparedContext{}, err
		}
	}

	out := PreparedContext{TaskID: taskID, Persona: persona, Title: desc, Scope: scope}
	existingResolvedRouting, loadedPersona, err := hydratePreparedTaskSubgraph(ctx, sec, sp, in, taskID, persona, scope, &out)
	if err != nil {
		return PreparedContext{}, err
	}
	persona = loadedPersona

	target, personaObj, constraints := resolvePreparedTargetAndConstraints(ctx, sec, sp, in, persona, out.Task)
	if in.OmitMutationMandate {
		constraints.NoKernelWrites = true
	}
	out.Constraints = constraints

	workClass, includeTDD, includeObserver := resolvePreparedExecutionMode(in, persona, personaObj, out.Task, out.Title, desc, constraints, &out)
	resolvedHost := agentprompt.ResolvePromptHost(in.Host, in.ProjectRoot)
	out.Host = resolvedHost

	recommendedTier, recommendedModel, routingSource, err := resolvePreparedModelRouting(ctx, sec, sp, in, persona, personaObj, out.Task, out.Deps, workClass, resolvedHost)
	if err != nil {
		return PreparedContext{}, err
	}
	out.RecommendedTier = recommendedTier
	out.RecommendedModel = recommendedModel
	out.RoutingSource = routingSource
	routingLine := agentprompt.FormatModelRoutingLine(string(recommendedTier), recommendedModel, string(routingSource), resolvedHost, strings.TrimSpace(in.HostModel))
	out.RoutingLine = routingLine

	persistPreparedModelRouting(ctx, sec, sp, in, taskID, existingResolvedRouting, routingLine, &out)

	taskContext, taskSteps, upstreamDeliverables, err := buildPreparedPromptSections(in, workClass, resolvedHost, constraints, desc, &out)
	if err != nil {
		return PreparedContext{}, err
	}
	var projectIntent string
	if in.IncludeProjectIntent {
		projectIntent = agentprompt.LoadProjectIntentSection(ctx, sp, sec)
	}
	glossarySection := buildPreparedGlossarySection(ctx, sec, sp, in, out)

	prompt, sizeReport, attributions, err := agentprompt.BuildTaskPromptWithStats(ctx, sp, sec, in.ProjectRoot, agentprompt.TaskPromptOptions{
		TaskTitle:            out.Title,
		PlanID:               taskID,
		TargetAgent:          target,
		PersonaID:            persona,
		IncludeTDD:           includeTDD,
		IncludeObserver:      includeObserver,
		TaskContext:          taskContext,
		TaskSteps:            taskSteps,
		UpstreamDeliverables: upstreamDeliverables,
		ProjectIntent:        projectIntent,
		GlossarySection:      glossarySection,
		Host:                 resolvedHost,
		WorkClass:            workClass,
		RecommendedTier:      string(recommendedTier),
		RecommendedModel:     recommendedModel,
		RoutingSource:        string(routingSource),
		HostModel:            strings.TrimSpace(in.HostModel),
		Scope:                scope,
		Compact:              in.CompactContext,
		Constraints:          constraints,
		PromptTemplateID:     templateID,
		TokenBudget:          in.MaxTokens,
		StrictTokenBudget:    in.StrictTokenBudget || in.MaxTokens > 0,
	})
	if err != nil {
		return PreparedContext{}, errfmt.Newf("build prompt").Wrap(err)
	}
	out.ContextHash = agentprompt.ExtractContextHash(prompt)
	if in.Supervision != nil {
		prompt = supervision.FormatContrastiveRetryPrompt(prompt, *in.Supervision)
	}
	out.Prompt = prompt
	out.Persona = persona
	out.TemplateID = templateID
	out.SizeReport = sizeReport
	out.Attributions = attributions
	return out, nil
}

func validatePreparedContextInput(in PreparedContextInput) (taskID, desc, persona, templateID string, scope agentprompt.ContextScope, err error) {
	taskID = strings.TrimSpace(in.TaskID)
	desc = strings.TrimSpace(in.Description)
	persona = strings.TrimSpace(in.Persona)
	templateID = strings.TrimSpace(in.TemplateID)
	if taskID == "" && desc == "" && templateID == "" {
		return "", "", "", "", "", errPreparedContextRequired
	}
	if desc == "" && taskID == "" && templateID != "" {
		desc = templateID
	}

	scope = agentprompt.ContextScopeStandard
	if rawScope := strings.TrimSpace(string(in.Scope)); rawScope != "" {
		parsedScope, ok := agentprompt.ParseContextScope(rawScope)
		if !ok {
			return "", "", "", "", "", errfmt.Errorf("unsupported --scope %q: expected one of narrow, standard, broad", rawScope)
		}
		scope = parsedScope
	}
	return taskID, desc, persona, templateID, scope, nil
}

func sanitizePreparedTask(task map[string]any) map[string]any {
	sanitized := cloneWithoutGraphBloat(task)
	if d := objects.GetString(sanitized, objects.FieldKeyDescription); len(d) > 1000 {
		sanitized[objects.FieldKeyDescription] = d[:1000] + "... (truncated)"
	}
	return sanitized
}

func hydratePreparedTaskSubgraph(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
	taskID, persona string,
	scope agentprompt.ContextScope,
	out *PreparedContext,
) (string, string, error) {
	if taskID == "" {
		return "", persona, nil
	}
	depth := in.Depth
	if depth < 0 {
		depth = 0
	}
	if scope == agentprompt.ContextScopeBroad && depth < 2 {
		depth = 2
	}
	task, err := sp.Read(ctx, sec, taskID)
	if err != nil {
		return "", persona, errfmt.Newf("read task %s", taskID).Wrap(err)
	}
	existingResolvedRouting := strings.TrimSpace(objects.GetString(task, objects.FieldKeyResolvedModelRouting))
	if t := strings.TrimSpace(objects.GetString(task, objects.FieldKeyTitle)); t != "" {
		out.Title = t
	}
	if persona == "" {
		if p := strings.TrimSpace(objects.GetString(task, objects.FieldKeyAssigneePersonaRef)); p != "" {
			persona = p
			out.Persona = persona
		}
	}
	deps, err := QuerySubgraph(ctx, sec, sp, taskID, depth)
	if err != nil {
		return "", persona, errfmt.Newf("subgraph for %s", taskID).Wrap(err)
	}
	out.Task = sanitizePreparedTask(task)
	out.Deps = deps
	out.DependencyCount = len(deps)
	return existingResolvedRouting, persona, nil
}

func resolvePreparedTargetAndConstraints(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
	persona string,
	task map[string]any,
) (string, map[string]any, agentprompt.SeatConstraints) {
	target := persona
	if target == "" {
		if st := strings.TrimSpace(in.SubagentType); st != "" {
			target = st
		} else {
			target = "Worker"
		}
	}
	var personaObj map[string]any
	if persona != "" {
		if loaded, err := sp.Read(ctx, sec, persona); err == nil {
			personaObj = loaded
		}
	}
	// Resolve structured seat constraints from caller payload, task object, and parent brief (#2718).
	constraints := in.Constraints
	if task != nil {
		constraints = constraints.Merge(agentprompt.ParseSeatConstraints(task["seat_constraints"]))
		constraints = constraints.Merge(agentprompt.ParseSeatConstraints(task["constraints"]))
	}
	if dp := strings.TrimSpace(in.DelegationPrompt); dp != "" {
		constraints = constraints.Merge(agentprompt.DetectBriefConstraints(dp))
	}
	return target, personaObj, constraints
}

func resolvePreparedExecutionMode(
	in PreparedContextInput,
	persona string,
	personaObj, task map[string]any,
	title, desc string,
	constraints agentprompt.SeatConstraints,
	out *PreparedContext,
) (agentprompt.WorkClass, bool, bool) {
	includeTDD := in.IncludeTDD
	includeObserver := true
	descForClass := desc
	if task != nil {
		if d := objects.GetString(task, objects.FieldKeyDescription); d != "" {
			descForClass = d
		}
	}
	workClass := resolvePreparedWorkClass(in, persona, personaObj, task, title, descForClass, desc)
	if constraints.ReadOnly {
		workClass = agentprompt.WorkClassReadOnly
	}
	out.WorkClass = workClass
	if in.ProjectRoot != "" && workClass.IsDocsEval() {
		out.ExecRoot = in.ProjectRoot
	}
	if workClass.IsNonCode() {
		// CEF / docs-eval / read-only audits / planning / TPM process-admin: TDD + Go AST observer hits are counter-productive.
		includeTDD = false
		includeObserver = false
	}
	return workClass, includeTDD, includeObserver
}

func persistPreparedModelRouting(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
	taskID, existingResolvedRouting, routingLine string,
	out *PreparedContext,
) {
	if in.SkipAuditPersist || out.Task == nil || objects.GetString(out.Task, objects.FieldKeyKind) != objects.KindAgentTask || taskID == "" || routingLine == "" {
		return
	}
	if existingResolvedRouting == routingLine {
		return
	}
	if updateErr := sp.Update(ctx, sec, taskID, map[string]any{
		objects.FieldKeyResolvedModelRouting: routingLine,
	}); updateErr != nil {
		return
	}
	if refreshed, readErr := sp.Read(ctx, sec, taskID); readErr == nil && refreshed != nil {
		out.Task = sanitizePreparedTask(refreshed)
	}
}

func buildPreparedPromptSections(
	in PreparedContextInput,
	workClass agentprompt.WorkClass,
	resolvedHost string,
	constraints agentprompt.SeatConstraints,
	desc string,
	out *PreparedContext,
) (taskContext, taskSteps, upstreamDeliverables string, err error) {
	bundle := buildContextBundle(out.Task, out.Deps)
	bundleBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", "", "", errfmt.Newf("marshal context bundle").Wrap(err)
	}
	taskContext = string(bundleBytes)
	if out.Task == nil {
		taskContext = desc
	}
	out.BundleJSON = taskContext
	if in.CompactContext {
		if out.Task != nil {
			taskContext = formatCompactTaskContext(out.Task, out.Deps)
		} else {
			taskContext = ""
		}
	}

	var taskStepsRaw any
	if out.Task != nil {
		taskStepsRaw = out.Task[objects.FieldKeyTaskSteps]
	}
	if !in.OmitTaskSteps && (!in.OmitMutationMandate || !workClass.IsCode() || taskStepsRaw != nil) {
		taskSteps = agentprompt.FormatTaskStepsPromptSectionWithConstraints(taskStepsRaw, workClass, resolvedHost, in.ProjectRoot, constraints)
	}
	upstreamDeliverables = formatPreparedUpstreamDeliverables(out.Deps)
	return taskContext, taskSteps, upstreamDeliverables, nil
}

func formatPreparedUpstreamDeliverables(deps []map[string]any) string {
	if len(deps) == 0 {
		return ""
	}
	var dSb strings.Builder
	var count int
	for _, dep := range deps {
		kDep := koi.Wrap(dep)
		artifacts := kDep.GetStringSlice(objects.FieldKeyArtifacts)
		if len(artifacts) == 0 {
			if a := kDep.GetString(objects.FieldKeyArtifacts); a != "" {
				artifacts = []string{a}
			}
		}
		if len(artifacts) == 0 {
			continue
		}
		if count == 0 {
			dSb.WriteString("## Upstream Verified Deliverables\n")
			dSb.WriteString("The following upstream deliverable artifacts were produced and verified by prior tasks. Use these artifact paths directly:\n")
		}
		count++
		title := kDep.Title()
		if title == "" {
			title = kDep.ID()
		}
		fmt.Fprintf(&dSb, "- **%s** (`%s`, status: `%s`):\n", title, kDep.ID(), kDep.Status())
		for _, art := range artifacts {
			fmt.Fprintf(&dSb, "  - Deliverable Artifact: `%s`\n", art)
		}
	}
	if count == 0 {
		return ""
	}
	return dSb.String()
}

func resolvePreparedWorkClass(in PreparedContextInput, persona string, personaObj map[string]any, task map[string]any, title, taskDesc, callerDesc string) agentprompt.WorkClass {
	if in.WorkClass != "" {
		return in.WorkClass
	}
	if agentprompt.IsPersonaProcessAdmin(persona, personaObj) || agentprompt.IsPersonaProcessAdmin(in.SubagentType, nil) {
		return agentprompt.WorkClassProcessAdmin
	}
	if agentprompt.IsSubagentReadOnly(in.ProjectRoot, in.SubagentType) {
		return agentprompt.WorkClassReadOnly
	}
	if personaWC := agentprompt.ClassifyPersonaWorkClass(persona, personaObj); personaWC != "" {
		return personaWC
	}
	if task != nil {
		if rawWC, ok := task["work_class"].(string); ok {
			if parsed := agentprompt.ParseWorkClass(rawWC); parsed != "" {
				return parsed
			}
		}
	}
	if dp := strings.TrimSpace(in.DelegationPrompt); dp != "" {
		if classified := agentprompt.ClassifyWorkClass(dp); classified != agentprompt.WorkClassCoding {
			return classified
		}
		return agentprompt.ClassifyWorkClass(dp, title, taskDesc, callerDesc)
	}
	return agentprompt.ClassifyWorkClass(title, taskDesc, callerDesc)
}

func resolvePreparedModelRouting(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in PreparedContextInput,
	persona string,
	personaObj map[string]any,
	task map[string]any,
	deps []map[string]any,
	workClass agentprompt.WorkClass,
	resolvedHost string,
) (router.ModelTier, string, router.ModelRoutingSource, error) {
	explicitTierRaw := strings.TrimSpace(in.Tier)
	explicitModel := strings.TrimSpace(in.Model)

	var explicitTier router.ModelTier
	if explicitTierRaw != "" {
		parsed, ok := router.ParseModelTier(explicitTierRaw)
		if !ok {
			return "", "", "", errfmt.Errorf("unsupported --tier %q: expected one of fast, standard, heavy, local, inherit", explicitTierRaw)
		}
		explicitTier = parsed
	}

	// Precedence: --model > --tier > task/backlog_item model_tier > text complexity heuristic > persona default.
	if explicitModel != "" {
		return router.ClassifyModelTier(explicitModel), explicitModel, router.RoutingSourceCLIModel, nil
	}
	if explicitTier != "" {
		return explicitTier, agentdelivery.ResolveHostModelAlias(resolvedHost, explicitTier), router.RoutingSourceCLITier, nil
	}
	if taskTier, ok := extractTaskModelTier(ctx, sec, sp, task, deps); ok {
		return taskTier, agentdelivery.ResolveHostModelAlias(resolvedHost, taskTier), router.RoutingSourceTaskField, nil
	}

	complexity := strings.TrimSpace(in.Complexity)
	if complexity == "" && task != nil {
		if c := strings.TrimSpace(objects.GetString(task, "complexity")); c != "" {
			complexity = c
		} else if e := strings.TrimSpace(objects.GetString(task, "effort")); e != "" {
			complexity = e
		}
	}
	if complexity == "" {
		var taskTexts []string
		if desc := strings.TrimSpace(in.Description); desc != "" {
			taskTexts = append(taskTexts, desc)
		}
		if dp := strings.TrimSpace(in.DelegationPrompt); dp != "" {
			taskTexts = append(taskTexts, dp)
		}
		if task != nil {
			if t := strings.TrimSpace(objects.GetString(task, objects.FieldKeyTitle)); t != "" {
				taskTexts = append(taskTexts, t)
			}
			if d := strings.TrimSpace(objects.GetString(task, objects.FieldKeyDescription)); d != "" {
				taskTexts = append(taskTexts, d)
			}
		}
		complexity = router.ClassifyTaskComplexity(taskTexts...)
	}
	if compTier, ok := router.ResolveComplexityTier(complexity); ok {
		return compTier, agentdelivery.ResolveHostModelAlias(resolvedHost, compTier), router.RoutingSourceHeuristic, nil
	}

	var tier router.ModelTier
	if personaObj != nil {
		if rawTier := strings.TrimSpace(objects.GetString(personaObj, objects.FieldKeyModelTier)); rawTier != "" {
			if parsed, ok := router.ParseModelTierCompat(rawTier); ok {
				tier = parsed
			}
		}
	}
	if tier == "" {
		var parts []string
		if persona != "" {
			parts = append(parts, persona)
		}
		if personaObj != nil {
			if r := strings.TrimSpace(objects.GetString(personaObj, objects.FieldKeyRole)); r != "" {
				parts = append(parts, r)
			}
			if t := strings.TrimSpace(objects.GetString(personaObj, objects.FieldKeyTitle)); t != "" {
				parts = append(parts, t)
			}
		}
		if st := strings.TrimSpace(in.SubagentType); st != "" {
			parts = append(parts, st)
		}
		personaHint := strings.Join(parts, " ")
		if personaHint == "" && workClass.IsReadOnly() {
			personaHint = "read_only"
		}
		tier = router.ResolveTier(personaHint, "")
	}

	return tier, agentdelivery.ResolveHostModelAlias(resolvedHost, tier), router.RoutingSourcePersonaDefault, nil
}

// extractTaskModelTier resolves an explicit model_tier from the task object itself, or—for an
// agent_task without its own model_tier—from a linked backlog_item in deps or related_object_refs.
func extractTaskModelTier(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	task map[string]any,
	deps []map[string]any,
) (router.ModelTier, bool) {
	if task == nil {
		return "", false
	}
	if raw := strings.TrimSpace(objects.GetString(task, objects.FieldKeyModelTier)); raw != "" {
		if parsed, ok := router.ParseModelTierCompat(raw); ok {
			return parsed, true
		}
	}
	if objects.GetString(task, objects.FieldKeyKind) != objects.KindAgentTask {
		return "", false
	}
	// Check already-loaded subgraph deps for a linked backlog_item with model_tier.
	for _, dep := range deps {
		if objects.GetString(dep, objects.FieldKeyKind) != objects.KindBacklogItem {
			continue
		}
		if raw := strings.TrimSpace(objects.GetString(dep, objects.FieldKeyModelTier)); raw != "" {
			if parsed, ok := router.ParseModelTierCompat(raw); ok {
				return parsed, true
			}
		}
	}
	// Fallback when depth == 0: inspect related_object_refs / inputs for a linked BLI-* object.
	if sp != nil && sec != nil {
		for _, fieldKey := range []string{objects.FieldKeyRelatedObjectRefs, "inputs"} {
			for _, ref := range compactRefValues(task[fieldKey]) {
				if !strings.HasPrefix(ref, "BLI-") {
					continue
				}
				linked, err := sp.Read(ctx, sec, ref)
				if err != nil || linked == nil {
					continue
				}
				if raw := strings.TrimSpace(objects.GetString(linked, objects.FieldKeyModelTier)); raw != "" {
					if parsed, ok := router.ParseModelTierCompat(raw); ok {
						return parsed, true
					}
				}
			}
		}
	}
	return "", false
}

func formatCompactTaskContext(task map[string]any, deps []map[string]any) string {
	if task == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(formatCompactObjectLine(task))
	sb.WriteString("\n")
	if desc := compactDescription(objects.GetString(task, objects.FieldKeyDescription), 240); desc != "" {
		sb.WriteString("- Summary: ")
		sb.WriteString(desc)
		sb.WriteString("\n")
	}
	for _, refField := range []struct {
		key   string
		label string
	}{
		{objects.FieldKeyPriorityPlanRef, "plan"},
		{objects.FieldKeyRequirementRefs, "requirements"},
		{objects.FieldKeyCriteriaRefs, "criteria"},
		{objects.FieldKeyGoalRefs, "goals"},
		{objects.FieldKeyBlockedByRefs, "blocked_by"},
		{objects.FieldKeyAssigneePersonaRef, "persona"},
		{"work_class", "work_class"},
	} {
		if vals := compactRefValues(task[refField.key]); len(vals) > 0 {
			fmt.Fprintf(&sb, "- %s: %s\n", refField.label, strings.Join(vals, ", "))
		}
	}
	if len(deps) > 0 {
		const maxDeps = 10
		sb.WriteString("Linked objects:\n")
		limit := len(deps)
		if limit > maxDeps {
			limit = maxDeps
		}
		for _, dep := range deps[:limit] {
			sb.WriteString(formatCompactObjectLine(dep))
			sb.WriteString("\n")
		}
		if len(deps) > maxDeps {
			fmt.Fprintf(&sb, "- ... and %d more linked object(s)\n", len(deps)-maxDeps)
		}
	}
	return strings.TrimSpace(sb.String())
}

func formatCompactObjectLine(obj map[string]any) string {
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
	status := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus))
	title := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle))

	var meta []string
	if kind != "" {
		meta = append(meta, kind)
	}
	if status != "" {
		meta = append(meta, status)
	}
	var sb strings.Builder
	sb.WriteString("- ")
	if id != "" {
		sb.WriteString("`")
		sb.WriteString(id)
		sb.WriteString("`")
	}
	if len(meta) > 0 {
		if id != "" {
			sb.WriteString(" ")
		}
		sb.WriteString("(")
		sb.WriteString(strings.Join(meta, ", "))
		sb.WriteString(")")
	}
	if title != "" {
		if id != "" || len(meta) > 0 {
			sb.WriteString(": ")
		}
		sb.WriteString(title)
	}
	return sb.String()
}

func compactDescription(raw string, maxLen int) string {
	collapsed := strings.Join(strings.Fields(raw), " ")
	if collapsed == "" {
		return ""
	}
	if maxLen > 0 {
		if runes := []rune(collapsed); len(runes) > maxLen {
			return strings.TrimSpace(string(runes[:maxLen])) + "..."
		}
	}
	return collapsed
}

func compactRefValues(raw any) []string {
	switch v := raw.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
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
	}
	return nil
}

func isPreparedContextRefusal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, storage.ErrObjectNotFound) ||
		errors.Is(err, errPreparedContextRequired) ||
		errors.Is(err, errPreparedContextStorage) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "object not found")
}
