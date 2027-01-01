package agentprompt

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/paths"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
)

// OnboardingPromptTemplateID is the canonical ID for the onboarding prompt
const OnboardingPromptTemplateID = "PROMPT-ONBOARDING"

// BuildOnboardingPrompt builds a vectorized, topologically sorted onboarding prompt.
func BuildOnboardingPrompt(ctx context.Context, sp storage.ObjectStorageProvider, budget int) (string, error) {
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Fetch the Prompt Template
	templateObj, err := sp.Read(ctx, secCtx, OnboardingPromptTemplateID)
	if err != nil {
		return "", fmt.Errorf("failed to read onboarding prompt template: %w", err)
	}

	promptBody, _ := templateObj[objects.FieldKeyPromptBody].(string)
	if promptBody == "" {
		promptBody = "Initialize agent session."
	}

	// 2. Fetch Active Policies
	policiesEnv, err := LoadActivePolicies(ctx, sp, secCtx)
	if err != nil {
		return "", fmt.Errorf("failed to load policies: %w", err)
	}

	// 3. Assemble candidates for the pipeline allocator
	var candidates []pipeline.ContextNode

	// The prompt template is CORE and must be included.
	candidates = append(candidates, pipeline.ContextNode{
		ID:      OnboardingPromptTemplateID,
		Tokens:  len(promptBody) / 4,
		Weight:  1.0,
		IsCore:  true,
		Payload: promptBody,
	})

	// Add policies as candidates
	for _, policy := range policiesEnv.ActivePolicies {
		id, _ := policy[objects.FieldKeyID].(string)
		title, _ := policy[objects.FieldKeyTitle].(string)
		desc, _ := policy[objects.FieldKeyDescription].(string)

		content := fmt.Sprintf("### %s (%s)\n%s\n", title, id, desc)
		tokens := len(content) / 4
		if tokens == 0 {
			tokens = 1
		}

		candidates = append(candidates, pipeline.ContextNode{
			ID:      id,
			Tokens:  tokens,
			Weight:  0.8, // Default weight for policies
			IsCore:  false,
			Payload: content,
			PartOf:  []string{OnboardingPromptTemplateID}, // Policies attach to the main prompt
		})
	}

	// 4. Allocate budget
	allocator := pipeline.NewAllocator(budget)
	selected := allocator.Allocate(candidates)

	// 5. Construct the final markdown string
	var sb strings.Builder
	var policiesSb strings.Builder

	for _, node := range selected {
		content, _ := node.Payload.(string)
		if node.ID == OnboardingPromptTemplateID {
			sb.WriteString(content)
			sb.WriteString("\n\n")
		} else {
			policiesSb.WriteString(content)
			policiesSb.WriteString("\n")
		}
	}

	if policiesSb.Len() > 0 {
		sb.WriteString("## Active Policies\n")
		sb.WriteString("You are bound by the following active project policies:\n\n")
		sb.WriteString(policiesSb.String())
	}

	return sb.String(), nil
}

// TaskPromptOptions encapsulates all context needed to build a unified agent prompt.
type TaskPromptOptions struct {
	PlanTitle     string
	PlanID        string
	SessionID     string
	TargetAgent   string
	PersonaID     string // PER-* when known; used for bound policy/skill refs
	Capability    string
	TaskTitle     string
	TaskContext   string // Additional Context (like Subgraph JSON)
	ValidationDSL string // The user wanted this loaded in!
	IncludeTDD    bool   // Whether to include the Mandatory TDD Paradigm
	TokenBudget   int    // Maximum tokens for the prompt, defaults to 32768
	// Layer Persist writes the compact envelope only. Execute (default) still uses refs, not bodies.
	Layer PromptLayer
	// InlineBodies inlines policy descriptions and skill instruction bodies into the execution prompt.
	InlineBodies bool
	// Compact emits skill refs/paths without inlining full linked skill markdown bodies.
	Compact bool
	// IncludeObserver adds a live, task-scoped AST hint. Default is the tool-access
	// pointer only. Never persist the hint on agent_task.
	IncludeObserver      bool
	TaskSteps            string // Pre-formatted task steps section (or synthesized mutation steps)
	UpstreamDeliverables string // Markdown section of verified upstream deliverables from dependency shockwaves
	// ProjectIntent is a pre-formatted "## Project Intent" section (see LoadProjectIntentSection); empty omits it.
	ProjectIntent string
	// Host selects host-aware prompt framing (claude_code, antigravity, generic; empty = auto-detect).
	Host string
	// WorkClass scopes policies, observer context, and completion framing (coding, docs_eval, read_only).
	WorkClass WorkClass
	// RecommendedTier is the vendor-neutral model routing tier (fast, standard, heavy, local, inherit).
	RecommendedTier string
	// RecommendedModel is the host-resolved model alias or explicit model override.
	RecommendedModel string
	// RoutingSource identifies which precedence layer decided RecommendedTier/RecommendedModel
	// (cli_model, cli_tier, task_field, heuristic, persona_default).
	RoutingSource string
	// HostModel is the explicit model supplied by the host subagent dispatch payload, if any.
	// When non-empty, the printed Model Routing line is labeled advisory and names the host model.
	HostModel string
	// Scope selects the context breadth profile (narrow, standard, broad; default: standard).
	Scope ContextScope
	// ContextHash optionally overrides the deterministic context fingerprint; when empty it is computed automatically.
	ContextHash string
	// Constraints declares structured seat boundaries (read_only, no_kernel_writes, no_external_writes) (Issue #2718).
	Constraints SeatConstraints
	// PromptTemplateID optionally composes an active CAS prompt_template (PROMPT-*) into the prompt.
	// Fails closed if the requested template is missing, non-active/archived, or empty.
	PromptTemplateID string
	// StrictTokenBudget fails closed when the assembled prompt's estimated tokens exceed TokenBudget (>0).
	StrictTokenBudget bool
	// GlossarySection is a pre-formatted "## Glossary Definitions" block for terms referenced by the target item.
	GlossarySection string
}

// FormatModelRoutingLine formats the canonical Model Routing line emitted in prompts
// and persisted on agent_task objects for auditability.
// When hostModel is non-empty (e.g. a host subagent dispatch payload explicitly sets a model),
// the kernel recommendation is explicitly labeled advisory alongside the host dispatch model
// so the printed line and the model that actually runs never silently disagree.
func FormatModelRoutingLine(tier, model, source, host, hostModel string) string {
	recTier := strings.TrimSpace(tier)
	recModel := strings.TrimSpace(model)
	if recTier == "" && recModel == "" {
		return ""
	}
	recSource := strings.TrimSpace(source)
	resolvedHost := strings.TrimSpace(host)
	explicitHostModel := strings.TrimSpace(hostModel)

	details := fmt.Sprintf("tier=%s, model=%s", recTier, recModel)
	if recSource != "" {
		details += fmt.Sprintf(", source=%s", recSource)
	}
	if explicitHostModel != "" {
		return fmt.Sprintf("Model Routing (advisory; host dispatch model=%s): %s (host: %s)", explicitHostModel, details, resolvedHost)
	}
	return fmt.Sprintf("Model Routing: %s (host: %s)", details, resolvedHost)
}

// BuildTaskPrompt creates a unified markdown prompt for an agent task, incorporating
// all context layers: policies, feedback, skills, structural AST graph, and task specifics.
func BuildTaskPrompt(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string, opts TaskPromptOptions) (string, error) {
	prompt, _, _, err := BuildTaskPromptWithStats(ctx, sp, secCtx, projectRoot, opts)
	return prompt, err
}

// BuildTaskPromptWithStats creates a unified markdown prompt along with a per-section
// ContextSizeReport (Issue #2757) and block attribution list (Issue #2718 --explain).
func BuildTaskPromptWithStats(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string, opts TaskPromptOptions) (string, ContextSizeReport, []ContextBlockAttribution, error) {
	if opts.Layer == PromptLayerPersist {
		return buildPersistLayerPrompt(ctx, sp, secCtx, projectRoot, opts)
	}

	personaID := resolvePersonaID(opts)
	scope := NormalizeContextScope(string(opts.Scope))
	if opts.Constraints.ReadOnly {
		opts.WorkClass = WorkClassReadOnly
	}

	promptTemplateSection, templateID, err := loadPromptTemplateSection(ctx, sp, secCtx, opts.PromptTemplateID)
	if err != nil {
		return "", ContextSizeReport{}, nil, err
	}

	policySection, policyIDs := loadPromptPolicySection(ctx, sp, secCtx, personaID, scope, opts)
	feedbackSection := loadPromptFeedbackSection(ctx, sp, secCtx, scope)

	skillSection, skillIDs, err := loadPromptSkillSection(ctx, sp, secCtx, personaID, projectRoot, scope, opts)
	if err != nil {
		return "", ContextSizeReport{}, nil, err
	}

	resolvedHost := ResolvePromptHost(opts.Host, projectRoot)
	ambientSection := loadPromptAmbientSection(ctx, projectRoot, resolvedHost, scope, opts)
	contextHash := resolvePromptContextHash(opts, personaID, scope, resolvedHost, policyIDs)
	budget := resolvePromptBudget(opts.TokenBudget)

	coreHeaderPayload := buildCoreHeaderPayload(ctx, sp, secCtx, personaID, scope, resolvedHost, contextHash, opts)
	footerPayload := buildStandingMandatesFooter(ctx, sp, secCtx, resolvedHost, opts)

	candidates, attributions := assemblePromptCandidates(
		coreHeaderPayload,
		footerPayload,
		promptTemplateSection,
		templateID,
		policySection,
		policyIDs,
		feedbackSection,
		skillSection,
		skillIDs,
		ambientSection,
		scope,
		projectRoot,
		opts,
	)

	if err := validateStrictCoreTokenBudget(candidates, opts); err != nil {
		return "", ContextSizeReport{EstimatedTokens: sumCoreCandidateTokens(candidates)}, attributions, err
	}

	return allocateAndBuildPromptOutput(candidates, attributions, budget, opts)
}

func buildPersistLayerPrompt(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string, opts TaskPromptOptions) (string, ContextSizeReport, []ContextBlockAttribution, error) {
	env, err := BuildTaskEnvelope(ctx, sp, secCtx, projectRoot, opts)
	if err != nil {
		return "", ContextSizeReport{}, nil, err
	}
	rep := ContextSizeReport{
		TotalChars:      len(env.Description),
		EstimatedTokens: len(env.Description) / 4,
		Parts: []ContextPartSize{{
			Name:            "persist_envelope",
			Chars:           len(env.Description),
			EstimatedTokens: len(env.Description) / 4,
		}},
	}
	return env.Description, rep, nil, nil
}

func loadPromptTemplateSection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, rawTemplateID string) (string, string, error) {
	templateID := strings.TrimSpace(rawTemplateID)
	if templateID == "" {
		return "", "", nil
	}
	tplTitle, tplBody, tplErr := LoadActivePromptTemplate(ctx, sp, secCtx, templateID)
	if tplErr != nil {
		return "", "", tplErr
	}
	return FormatPromptTemplateSection(templateID, tplTitle, tplBody), templateID, nil
}

func loadPromptPolicySection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID string, scope ContextScope, opts TaskPromptOptions) (string, []string) {
	policiesEnv, err := LoadBoundPolicies(ctx, sp, secCtx, personaID)
	if scope == ContextScopeBroad && sp != nil {
		if activeEnv, activeErr := LoadActivePolicies(ctx, sp, secCtx); activeErr == nil && activeEnv != nil {
			policiesEnv = mergePolicyEnforcements(policiesEnv, activeEnv)
		}
	}
	if err != nil || policiesEnv == nil {
		return "", nil
	}
	policiesEnv = policiesEnv.FilterForWorkClass(opts.WorkClass)
	policyIDs := collectPolicyIDs(policiesEnv)
	if opts.InlineBodies {
		return policiesEnv.GeneratePromptSectionBodies(), policyIDs
	}
	return policiesEnv.GeneratePromptSectionRefs(), policyIDs
}

func loadPromptFeedbackSection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, scope ContextScope) string {
	if scope == ContextScopeNarrow {
		return ""
	}
	feedbackEnv, err := LoadAutonomousFeedback(ctx, sp, secCtx)
	if err != nil || feedbackEnv == nil {
		return ""
	}
	return feedbackEnv.GeneratePromptSection()
}

func renderSkillEnforcementSection(skillEnforcement *SkillEnforcement, opts TaskPromptOptions) string {
	if opts.WorkClass.IsReadOnly() && len(skillEnforcement.RelevantSkills) == 0 {
		return ""
	}
	if opts.Compact {
		return skillEnforcement.GeneratePromptSectionRefs()
	}
	if opts.InlineBodies {
		return skillEnforcement.GeneratePromptSectionOpts(0)
	}
	if len(skillEnforcement.LinkedSkillIDs) > 0 {
		return skillEnforcement.GeneratePromptSectionWithLinkedBodies(defaultLinkedSkillRunes)
	}
	return skillEnforcement.GeneratePromptSectionRefs()
}

func loadPromptSkillSection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID, projectRoot string, scope ContextScope, opts TaskPromptOptions) (string, []string, error) {
	if scope == ContextScopeNarrow && personaID == "" {
		return "", nil, nil
	}
	skillEnforcement, err := LoadRelevantSkillsOpts(ctx, sp, secCtx, skillLoadOpts(opts, personaID, projectRoot))
	if err != nil {
		return "", nil, wrapSkillSealError(ctx, err)
	}
	if skillEnforcement == nil {
		return "", nil, nil
	}
	skillEnforcement = skillEnforcement.FilterForWorkClass(opts.WorkClass)
	var skillIDs []string
	for _, sk := range skillEnforcement.RelevantSkills {
		if id := strings.TrimSpace(objects.GetString(sk, objects.FieldKeyID)); id != "" {
			skillIDs = append(skillIDs, id)
		}
	}
	return renderSkillEnforcementSection(skillEnforcement, opts), skillIDs, nil
}

func loadPromptAmbientSection(ctx context.Context, projectRoot, resolvedHost string, scope ContextScope, opts TaskPromptOptions) string {
	if opts.WorkClass.IsNonCode() || scope == ContextScopeNarrow {
		return ""
	}
	if opts.IncludeObserver && projectRoot != "" && resolvedHost != HostClaudeCode {
		return RelevantObserverSection(ctx, projectRoot, opts.TaskTitle, opts.PlanTitle)
	}
	return ObserverToolAccessSectionForHost(resolvedHost, projectRoot)
}

func resolvePromptContextHash(opts TaskPromptOptions, personaID string, scope ContextScope, resolvedHost string, policyIDs []string) string {
	if contextHash := strings.TrimSpace(opts.ContextHash); contextHash != "" {
		return contextHash
	}
	return ComputeContextHash(ContextHashInput{
		TaskID:           opts.PlanID,
		TaskTitle:        opts.TaskTitle,
		Scope:            scope,
		PersonaID:        personaID,
		TargetAgent:      opts.TargetAgent,
		Host:             resolvedHost,
		WorkClass:        opts.WorkClass,
		RecommendedTier:  opts.RecommendedTier,
		RecommendedModel: opts.RecommendedModel,
		PolicyIDs:        policyIDs,
	})
}

func resolvePromptBudget(tokenBudget int) int {
	if tokenBudget > 0 {
		return tokenBudget
	}
	if envVal := config.LLMContextWindowSize().OrDefault(0); envVal > 0 {
		return envVal
	}
	return 32768
}

func buildCoreHeaderPayload(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID string, scope ContextScope, resolvedHost, contextHash string, opts TaskPromptOptions) string {
	var coreSb strings.Builder
	coreSb.WriteString("# Orchestration Context\n")
	fmt.Fprintf(&coreSb, "%s %s\n", ContextHashPrefix, contextHash)
	fmt.Fprintf(&coreSb, "Scope: %s\n", scope)
	if opts.PlanTitle != "" {
		if opts.PlanID != "" {
			fmt.Fprintf(&coreSb, "Plan: %s (%s)\n", opts.PlanTitle, opts.PlanID)
		} else {
			fmt.Fprintf(&coreSb, "Plan: %s\n", opts.PlanTitle)
		}
	}
	if opts.SessionID != "" {
		fmt.Fprintf(&coreSb, "Session: %s\n", opts.SessionID)
	}
	if opts.TargetAgent != "" {
		if capVal := strings.TrimSpace(opts.Capability); capVal != "" {
			fmt.Fprintf(&coreSb, "Target Agent/Pod: %s (Capability: %s)\n", opts.TargetAgent, capVal)
		} else {
			fmt.Fprintf(&coreSb, "Target Agent/Pod: %s\n", opts.TargetAgent)
		}
	}
	if routingLine := FormatModelRoutingLine(opts.RecommendedTier, opts.RecommendedModel, opts.RoutingSource, resolvedHost, opts.HostModel); routingLine != "" {
		coreSb.WriteString(routingLine + "\n")
	}
	if personaID != "" && sp != nil {
		if personaObj, err := sp.Read(ctx, secCtx, personaID); err == nil && personaObj != nil {
			role, _ := personaObj[objects.FieldKeyRole].(string)
			desc, _ := personaObj[objects.FieldKeyDescription].(string)
			sysPrompt, _ := personaObj["system_prompt"].(string)
			if role != "" || desc != "" || sysPrompt != "" {
				coreSb.WriteString("## Assigned Persona & Directives\n")
				if role != "" {
					fmt.Fprintf(&coreSb, "- Role: %s (%s)\n", role, personaID)
				}
				if desc != "" {
					fmt.Fprintf(&coreSb, "- Profile: %s\n", strings.TrimSpace(desc))
				}
				if sysPrompt != "" {
					fmt.Fprintf(&coreSb, "- Directives: %s\n", strings.TrimSpace(sysPrompt))
				}
			}
		}
	}
	coreSb.WriteString("\n")
	return coreSb.String()
}

func assemblePromptCandidates(
	coreHeaderPayload, footerPayload, promptTemplateSection, templateID, policySection string,
	policyIDs []string,
	feedbackSection, skillSection string,
	skillIDs []string,
	ambientSection string,
	scope ContextScope,
	projectRoot string,
	opts TaskPromptOptions,
) ([]pipeline.ContextNode, []ContextBlockAttribution) {
	var candidates []pipeline.ContextNode
	var attributions []ContextBlockAttribution

	addAttr := func(id, source string, prec BlockPrecedence, included bool, reason string, payload string) {
		attributions = append(attributions, ContextBlockAttribution{
			ID:              id,
			Source:          source,
			Precedence:      prec,
			Included:        included,
			Reason:          reason,
			Chars:           len(payload),
			EstimatedTokens: len(payload) / 4,
		})
	}
	addCandidate := func(id, source string, prec BlockPrecedence, weight float64, isCore bool, reason, payload string) {
		candidates = append(candidates, pipeline.ContextNode{
			ID:      id,
			Tokens:  len(payload) / 4,
			Weight:  weight,
			IsCore:  isCore,
			Payload: payload,
		})
		addAttr(id, source, prec, true, reason, payload)
	}

	addCandidate("core_header", "kernel:orchestration_header", PrecedenceAdvisory, 1.0, true, "core session, persona, and routing metadata", coreHeaderPayload)
	if opts.ProjectIntent != "" {
		addCandidate("project_intent", "kernel:vision_mission", PrecedenceAdvisory, 0.99, false, "active vision and mission", opts.ProjectIntent+"\n")
	}

	precedenceSection := BuildPrecedenceSection(opts.Constraints) + "\n"
	precLevel := PrecedenceAdvisory
	precReason := "declares default parent-brief precedence rule"
	if opts.Constraints.Any() {
		precLevel = PrecedenceOverride
		precReason = "active structured seat constraints override conflicting role mandates"
	}
	addCandidate("precedence", "kernel:seat_constraints", precLevel, 0.98, true, precReason, precedenceSection)

	if baseStandards := BuildBaseStandardsSection(scope, opts.WorkClass, projectRoot); baseStandards != "" {
		addCandidate("base_standards", "kernel:base_standards", PrecedenceMerge, 0.96, true, fmt.Sprintf("scoped for work_class=%s scope=%s", opts.WorkClass, scope), baseStandards+"\n")
	} else {
		addAttr("base_standards", "kernel:base_standards", PrecedenceMerge, false, "omitted for work class/project", "")
	}

	if promptTemplateSection != "" {
		addCandidate("prompt_template", "kernel:prompt_template("+templateID+")", PrecedenceMerge, 1.0, true, "explicit active prompt_template composition", promptTemplateSection+"\n")
	}

	if policySection != "" {
		addCandidate("policies", "kernel:policies("+strings.Join(policyIDs, ",")+")", PrecedenceMerge, 0.8, false, fmt.Sprintf("%d policy/policies matched work_class=%s", len(policyIDs), opts.WorkClass), policySection+"\n")
	} else {
		addAttr("policies", "kernel:policies", PrecedenceMerge, false, "no policies matched work class", "")
	}
	if feedbackSection != "" {
		addCandidate("feedback", "kernel:autonomous_feedback", PrecedenceAdvisory, 0.9, false, "active feedback for standard/broad scope", feedbackSection+"\n")
	} else {
		addAttr("feedback", "kernel:autonomous_feedback", PrecedenceAdvisory, false, "omitted in narrow scope or no active feedback", "")
	}
	if skillSection != "" {
		addCandidate("skills", "kernel:agent_skills("+strings.Join(skillIDs, ",")+")", PrecedenceMerge, 0.85, false, fmt.Sprintf("%d skill(s) matched (linked first)", len(skillIDs)), skillSection+"\n")
	} else {
		addAttr("skills", "kernel:agent_skills", PrecedenceMerge, false, "no skills matched scope/persona", "")
	}
	if ambientSection != "" {
		addCandidate("ambient", "kernel:observer", PrecedenceAdvisory, 0.7, false, "code search observer for coding work class", ambientSection+"\n")
	} else {
		addAttr("ambient", "kernel:observer", PrecedenceAdvisory, false, fmt.Sprintf("omitted for work_class=%s scope=%s", opts.WorkClass, scope), "")
	}
	if opts.GlossarySection != "" {
		addCandidate("glossary", "kernel:glossary_terms", PrecedenceAdvisory, 0.75, false, "glossary definitions for terms referenced by target item", opts.GlossarySection+"\n")
	} else {
		addAttr("glossary", "kernel:glossary_terms", PrecedenceAdvisory, false, "no matching glossary terms in target item", "")
	}
	if opts.UpstreamDeliverables != "" {
		addCandidate("upstream_deliverables", "kernel:dependencies", PrecedenceMerge, 0.95, false, "verified upstream task deliverables", opts.UpstreamDeliverables+"\n")
	}

	addCandidate("core_footer", "kernel:task_mandates", PrecedenceMerge, 1.0, true, "standing mandates and delegated task steps", footerPayload)
	return candidates, attributions
}

func buildStandingMandatesFooter(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, resolvedHost string, opts TaskPromptOptions) string {
	var footerSb strings.Builder
	footerSb.WriteString("## Standing mandates\n")
	footerSb.WriteString(paths.RewriteCanonicalCLIInvocations("Resolve referenced policy, skill, and object bodies with `zqk object get <ID>`. Do not copy them into the task object.\n"))
	tddID, tddTitle := ResolvePolicyByIntent(ctx, sp, secCtx, "testing", "Test-Driven Development", "TDD")
	if opts.IncludeTDD && !opts.WorkClass.IsNonCode() {
		if tddID != "" {
			fmt.Fprintf(&footerSb, "- TDD: `%s` (%s)\n", tddID, tddTitle)
		} else {
			fmt.Fprintf(&footerSb, "- TDD: `%s`\n", StandingPolicyTDD)
		}
	}
	if resolvedHost == HostClaudeCode {
		switch {
		case opts.Constraints.ReadOnly || opts.WorkClass.IsReadOnly():
			footerSb.WriteString("- Scoped Subagent Completion: Finish the assigned read-only verification, confirm your findings, and return a concise summary to the parent/operator. Do not modify files, kernel objects, or repository state.\n\n")
		case opts.Constraints.NoKernelWrites:
			footerSb.WriteString("- Scoped Subagent Completion: Complete the assigned analysis or planning proposal and return it to the parent/operator. Do NOT create, update, link, or promote Knowledge Kernel objects.\n\n")
		case opts.WorkClass.IsProcessAdmin():
			footerSb.WriteString("- Scoped Subagent Completion: Complete the assigned planning, grooming, or orchestration work via kernel CLI objects, verify object integrity, and return a concise summary to the parent/operator. Do not edit application source files directly; delegate code mutations to peer craftsmen.\n\n")
		case opts.WorkClass.IsPlanning():
			footerSb.WriteString("- Scoped Subagent Completion: Complete the assigned planning or architectural design task and return a concise summary to the parent/operator. Code-change steps and test-suite mutation gates do not apply.\n\n")
		case opts.WorkClass.IsDocsEval():
			footerSb.WriteString("- Scoped Subagent Completion: Complete the assigned document or evaluation task, verify accuracy, and return a concise summary to the parent/operator. Code-change steps and test-suite mutation gates do not apply.\n\n")
		default:
			footerSb.WriteString("- Scoped Subagent Completion: Finish the assigned task, verify your changes, and return a concise summary to the parent/operator. Do not self-continue into unrelated tasks, merge pull requests, or push tags without explicit approval.\n\n")
		}
	} else {
		flyID, flyTitle := ResolvePolicyByIntent(ctx, sp, secCtx, "workflow", "Pull Request-Only", "Plan-Scoped", "Flywheel")
		if flyID == "" {
			flyID, flyTitle = ResolvePolicyByIntent(ctx, sp, secCtx, "agent_guidance", "Autonomous", "Swarm Concurrency", "Flywheel")
		}
		if flyID != "" {
			fmt.Fprintf(&footerSb, "- Flywheel (Anti-Idleness Protocol): `%s` (%s) — summary/merge is a milestone transition, never a stopping condition; advance autonomously without yielding to idle.\n\n", flyID, flyTitle)
		} else {
			fmt.Fprintf(&footerSb, "- Flywheel (Anti-Idleness Protocol): `%s` — summary/merge is a milestone transition, never a stopping condition; advance autonomously without yielding to idle.\n\n", StandingPolicyFlywheel)
		}
	}
	if opts.ValidationDSL != "" {
		footerSb.WriteString("## Validation DSL (Verification Steps)\n")
		footerSb.WriteString(opts.ValidationDSL)
		footerSb.WriteString("\n\n")
	}

	footerSb.WriteString("## Delegated Task\n")
	if title := strings.TrimSpace(opts.TaskTitle); title != "" && !strings.Contains(opts.TaskContext, title) {
		fmt.Fprintf(&footerSb, "- Process task: %s\n", title)
	}
	if opts.TaskContext != "" {
		footerSb.WriteString("\n### Context\n")
		footerSb.WriteString(opts.TaskContext)
		footerSb.WriteString("\n")
	}
	if opts.TaskSteps != "" {
		footerSb.WriteString("\n")
		footerSb.WriteString(opts.TaskSteps)
		footerSb.WriteString("\n")
	}
	return footerSb.String()
}

func sumCoreCandidateTokens(candidates []pipeline.ContextNode) int {
	coreTokens := 0
	for _, c := range candidates {
		if c.IsCore {
			coreTokens += c.Tokens
		}
	}
	return coreTokens
}

func validateStrictCoreTokenBudget(candidates []pipeline.ContextNode, opts TaskPromptOptions) error {
	if !opts.StrictTokenBudget || opts.TokenBudget <= 0 {
		return nil
	}
	coreTokens := sumCoreCandidateTokens(candidates)
	if coreTokens > opts.TokenBudget {
		return fmt.Errorf("prompt token budget overflow (fail-closed): core context requires %d tokens, exceeding ceiling %d", coreTokens, opts.TokenBudget)
	}
	return nil
}

func allocateAndBuildPromptOutput(candidates []pipeline.ContextNode, attributions []ContextBlockAttribution, budget int, opts TaskPromptOptions) (string, ContextSizeReport, []ContextBlockAttribution, error) {
	selected := pipeline.NewAllocator(budget).Allocate(candidates)
	var sb strings.Builder
	sizeReport := ContextSizeReport{
		Parts: make([]ContextPartSize, 0, len(selected)),
	}
	for _, node := range selected {
		content, _ := node.Payload.(string)
		sb.WriteString(content)
		sizeReport.TotalChars += len(content)
		sizeReport.Parts = append(sizeReport.Parts, ContextPartSize{
			Name:            node.ID,
			Chars:           len(content),
			EstimatedTokens: len(content) / 4,
		})
	}
	sizeReport.EstimatedTokens = sizeReport.TotalChars / 4
	if opts.StrictTokenBudget && opts.TokenBudget > 0 && sizeReport.EstimatedTokens > opts.TokenBudget {
		return "", sizeReport, attributions, fmt.Errorf("prompt token budget overflow (fail-closed): estimated %d tokens exceeds ceiling %d", sizeReport.EstimatedTokens, opts.TokenBudget)
	}
	return sb.String(), sizeReport, attributions, nil
}

func allocateAndConcatCandidates(candidates []pipeline.ContextNode, budget int) string {
	selected := pipeline.NewAllocator(budget).Allocate(candidates)
	var sb strings.Builder
	for _, node := range selected {
		content, _ := node.Payload.(string)
		sb.WriteString(content)
	}
	return sb.String()
}

// SentinelPromptTemplateID is the canonical ID for the CAP Sentinel prompt template.
const SentinelPromptTemplateID = "PROMPT-SENTINEL"

// defaultSentinelTokenBudget is a conservative budget for small local LLMs (e.g. 7B parameter models).
// Larger models (hosted APIs or large parameter models) should pass a higher TokenBudget via SentinelPromptOptions.
const defaultSentinelTokenBudget = 2048

// KernelHealthSignals captures observable health metrics from the ZQK kernel.
// These are injected into the sentinel prompt so the local LLM can reason about drift.
type KernelHealthSignals struct {
	FailingTestCount   int
	PolicyViolations   int
	SchedulerErrorRate float64
	DriftIndicators    []string
}

// SentinelPromptOptions encapsulates all context needed to build the sentinel prompt.
type SentinelPromptOptions struct {
	StateJSON     string // JSON output of zqk workflow whats-next
	HealthSignals KernelHealthSignals
	// TokenBudget caps total prompt tokens. 0 uses defaultSentinelTokenBudget (2048).
	// Set higher (e.g. 8192) for larger local models or hosted APIs.
	TokenBudget int
}

// BuildSentinelPrompt builds a context-window-aware prompt for the CAP Kernel Steward
// using pipeline.Allocator — the same mechanism as BuildOnboardingPrompt. Kernel objects
// (mission, milestones, goals, health signals, policies) are ranked by weight so that
// small local LLMs always get the most actionable context first, and
// verbose lower-priority sections are dropped when budget is tight.
func BuildSentinelPrompt(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, _ string, opts SentinelPromptOptions) (string, error) {
	budget := opts.TokenBudget
	if budget <= 0 {
		budget = defaultSentinelTokenBudget
	}

	// 1. Fetch and render the prompt template (CORE — always included).
	var promptBody string
	templateObj, err := sp.Read(ctx, secCtx, SentinelPromptTemplateID)
	if err != nil {
		// Fallback to default sentinel prompt body if template object is not found
		promptBody = "You are the CAP Kernel Steward. State: {{.StateJSON}}"
	} else {
		promptBody, _ = templateObj[objects.FieldKeyPromptBody].(string)
		if promptBody == "" {
			promptBody = "You are the CAP Kernel Steward. State: {{.StateJSON}}"
		}
	}
	// Strip goal/milestone details from StateJSON to avoid duplication with kernel sections below.
	// Keep only the high-signal fields: priority_plan, backlog_counts, convergence_sessions, agent_instruction.
	compactState := compactStateJSON(opts.StateJSON)
	promptBody = strings.ReplaceAll(promptBody, "{{.StateJSON}}", compactState)

	directiveFooter := "\n---\n## DIRECTIVE REQUIRED\n" +
		"Output EXACTLY this format (2 sentences max, no markdown headers, no lists, no planning essay):\n" +
		"AGENT DIRECTIVE: <one sentence: the single highest-priority action right now>. " +
		"REASON: <one sentence: which kernel signal or drift indicator drove this>.\n"
	coreContent := promptBody + "\n\n" + directiveFooter

	// 2. Assemble candidates for the allocator.
	// Ranking: core > health signals > mission > milestones > goals > policies.
	// This ensures small-context models still get the most actionable data.
	var candidates []pipeline.ContextNode

	candidates = append(candidates, pipeline.ContextNode{
		ID:      SentinelPromptTemplateID,
		Tokens:  len(coreContent) / 4,
		Weight:  1.0,
		IsCore:  true,
		Payload: coreContent,
	})

	if health := buildHealthSection(opts.HealthSignals); health != "" {
		candidates = append(candidates, pipeline.ContextNode{
			ID:      "sentinel:health",
			Tokens:  len(health) / 4,
			Weight:  0.95,
			Payload: health,
			PartOf:  []string{SentinelPromptTemplateID},
		})
	}

	if mission := loadKernelSection(ctx, sp, secCtx, objects.KindMission, "active", "## Mission\n", formatMissionObj); mission != "" {
		candidates = append(candidates, pipeline.ContextNode{
			ID:      "sentinel:mission",
			Tokens:  len(mission) / 4,
			Weight:  0.9,
			Payload: mission,
			PartOf:  []string{SentinelPromptTemplateID},
		})
	}

	if milestones := loadKernelSection(ctx, sp, secCtx, objects.KindMilestone, "in_progress", "## In-Progress Milestones\n", formatListObj); milestones != "" {
		candidates = append(candidates, pipeline.ContextNode{
			ID:      "sentinel:milestones",
			Tokens:  len(milestones) / 4,
			Weight:  0.85,
			Payload: milestones,
			PartOf:  []string{SentinelPromptTemplateID},
		})
	}

	// Goals are intentionally excluded: goal IDs/titles are already implicit in the
	// priority plan + backlog summary injected via StateJSON. Adding them again bloats
	// small-context models and causes repetition in the directive output.

	if policiesEnv, err := LoadActivePolicies(ctx, sp, secCtx); err == nil && policiesEnv != nil {
		if policyContent := policiesEnv.GeneratePromptSection(); policyContent != "" {
			candidates = append(candidates, pipeline.ContextNode{
				ID:      "sentinel:policies",
				Tokens:  len(policyContent) / 4,
				Weight:  0.5,
				Payload: policyContent,
				PartOf:  []string{SentinelPromptTemplateID},
			})
		}
	}

	// 3. Allocate within budget and assemble in topological order.
	return allocateAndConcatCandidates(candidates, budget), nil
}

// compactStateJSON strips verbose, low-signal fields from the whats-next JSON before
// injecting into the sentinel prompt. Goal IDs/titles are already provided by the
// kernel sections (mission, milestones) so keeping them in the state blob wastes tokens
// on small-context local models. Keeps: priority_plan, backlog_counts_by_status,
// agent_instruction, convergence_sessions_active (count only), measure_skip_reason.
func compactStateJSON(raw string) string {
	if raw == "" {
		return "{}"
	}
	// Best-effort JSON parse; fall back to raw if it fails.
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw
	}
	keep := map[string]any{}
	for _, k := range []string{
		"agent_instruction",
		"priority_plan",
		"backlog_counts_by_status",
		"measure_skip_reason",
	} {
		if v, ok := m[k]; ok {
			keep[k] = v
		}
	}
	// Include convergence session count but not full objects (too verbose).
	if sessions, ok := m["convergence_sessions_active"].([]any); ok {
		keep["convergence_sessions_active_count"] = len(sessions)
	}
	b, err := json.Marshal(keep)
	if err != nil {
		return raw
	}
	return string(b)
}

// loadKernelSection lists kernel objects of kind/status and formats them using formatter.
// Returns "" on error so the caller degrades gracefully (budget allocator skips empty nodes).
func loadKernelSection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext,
	kind, status, header string, formatter func(map[string]any) string) string {

	result, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{
		Kind:    kind,
		Filters: map[string]any{objects.FieldKeyStatus: status},
		Limit:   10,
	})
	if err != nil || result == nil || len(result.Objects) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString(header)
	for _, obj := range result.Objects {
		if line := formatter(obj); line != "" {
			sb.WriteString(line)
		}
	}
	sb.WriteString("\n")
	return sb.String()
}

// formatMissionObj formats a mission object for the prompt.
func formatMissionObj(obj map[string]any) string {
	id, _ := obj[objects.FieldKeyID].(string)
	stmt, _ := obj[objects.FieldKeyMissionStatement].(string)
	if stmt == "" {
		stmt, _ = obj[objects.FieldKeyTitle].(string)
	}
	if id == "" && stmt == "" {
		return ""
	}
	return fmt.Sprintf("**%s**: %s\n", id, stmt)
}

// formatListObj formats a generic kernel object as a bullet list item.
func formatListObj(obj map[string]any) string {
	id, _ := obj[objects.FieldKeyID].(string)
	title, _ := obj[objects.FieldKeyTitle].(string)
	if id == "" && title == "" {
		return ""
	}
	return fmt.Sprintf("- **%s**: %s\n", id, title)
}

// buildHealthSection formats kernel health signals for the prompt.
func buildHealthSection(h KernelHealthSignals) string {
	if h.FailingTestCount == 0 && h.PolicyViolations == 0 && len(h.DriftIndicators) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Kernel Health Signals\n")
	if h.FailingTestCount > 0 {
		fmt.Fprintf(&sb, "- Failing tests: %d\n", h.FailingTestCount)
	}
	if h.PolicyViolations > 0 {
		fmt.Fprintf(&sb, "- Policy violations (POL-CODE-007): %d\n", h.PolicyViolations)
	}
	if h.SchedulerErrorRate > 0 {
		fmt.Fprintf(&sb, "- Scheduler error rate: %.1f%%\n", h.SchedulerErrorRate*100)
	}
	for _, d := range h.DriftIndicators {
		fmt.Fprintf(&sb, "- Drift indicator: %s\n", d)
	}
	sb.WriteString("\n")
	return sb.String()
}
