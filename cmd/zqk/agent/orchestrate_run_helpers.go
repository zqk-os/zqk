package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/federation/meshbroker"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	audit_event "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func localSkillIDByTitle(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, title string) string {
	if sp == nil || strings.TrimSpace(title) == "" {
		return ""
	}
	listed, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindAgentSkill})
	if err != nil || listed == nil {
		return ""
	}
	want := strings.ToLower(strings.TrimSpace(title))
	for _, obj := range listed.Objects {
		got := koi.Title(obj)
		if strings.ToLower(strings.TrimSpace(got)) != want {
			continue
		}
		return strings.TrimSpace(koi.ID(obj))
	}
	return ""
}

func verifyBLITDDReady(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, item map[string]any) bool {
	if item == nil {
		return false
	}
	critRefs := koi.GetStringSlice(item, objects.FieldKeyCriteriaRefs)
	tcRefs := koi.GetStringSlice(item, objects.FieldKeyTestCaseRefs)

	// If the item has direct test case refs, verify at least one is in a ready state
	hasDirectReadyTest := false
	var coveredCriteria []string
	for _, tcID := range tcRefs {
		if tcObj, err := sp.Read(ctx, secCtx, tcID); err == nil && tcObj != nil {
			st := koi.Status(tcObj)
			if isTestCaseReadyStatus(st) {
				hasDirectReadyTest = true
				cRefs := koi.GetStringSlice(tcObj, objects.FieldKeyCriteriaRefs)
				coveredCriteria = append(coveredCriteria, cRefs...)
			}
		}
	}

	// If no criteria refs, need at least direct ready test
	if len(critRefs) == 0 {
		return hasDirectReadyTest
	}

	// Every criterion must be covered by a ready test case
	for _, critID := range critRefs {
		hasTestForCrit := slices.Contains(coveredCriteria, critID)
		if !hasTestForCrit {
			critObj, err := sp.Read(ctx, secCtx, critID)
			if err == nil && critObj != nil {
				cTestRefs := koi.GetStringSlice(critObj, objects.FieldKeyTestCaseRefs)
				for _, tcID := range cTestRefs {
					if tcObj, tErr := sp.Read(ctx, secCtx, tcID); tErr == nil && tcObj != nil {
						st := koi.Status(tcObj)
						if isTestCaseReadyStatus(st) {
							hasTestForCrit = true
							break
						}
					}
				}
			}
		}
		if !hasTestForCrit {
			return false
		}
	}
	return true
}

func isTestCaseReadyStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "active" || s == "draft" || s == "metrics_captured" || s == "complete"
}

func extractItemUpstreamIDs(item map[string]any) []string {
	if item == nil {
		return nil
	}
	kItem := koi.Wrap(item)
	var upstreamIDs []string
	if deps := kItem.GetStringSlice("depends_on"); len(deps) > 0 {
		upstreamIDs = append(upstreamIDs, deps...)
	}
	if upstreamTasks := kItem.GetStringSlice("upstream_task_refs"); len(upstreamTasks) > 0 {
		upstreamIDs = append(upstreamIDs, upstreamTasks...)
	}
	return upstreamIDs
}

func isBlockedByUnverifiedUpstream(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, item map[string]any) bool {
	if sp == nil || item == nil {
		return false
	}
	upstreamIDs := extractItemUpstreamIDs(item)

	for _, upID := range upstreamIDs {
		upObj, err := sp.Read(ctx, secCtx, upID)
		if err != nil {
			// If upstream object is not readable or missing, withhold downstream task
			return true
		}
		kUp := koi.Wrap(upObj)
		if kUp.Status() != objects.ObjectStatusComplete && kUp.Status() != "validated" {
			return true
		}
		// If upstream item declares artifacts, verify that they are non-empty
		artifacts := kUp.GetStringSlice(objects.FieldKeyArtifacts)
		if len(artifacts) == 0 {
			return true
		}
	}

	return false
}

func resolveVerifiedUpstreamDeliverables(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, item map[string]any) string {
	if sp == nil || item == nil {
		return ""
	}
	upstreamIDs := extractItemUpstreamIDs(item)
	if len(upstreamIDs) == 0 {
		return ""
	}

	var sb strings.Builder
	var count int
	for _, upID := range upstreamIDs {
		upObj, err := sp.Read(ctx, secCtx, upID)
		if err != nil || upObj == nil {
			continue
		}
		kUp := koi.Wrap(upObj)
		artifacts := kUp.GetStringSlice(objects.FieldKeyArtifacts)
		if len(artifacts) == 0 {
			if a := kUp.GetString(objects.FieldKeyArtifacts); a != "" {
				artifacts = []string{a}
			}
		}
		summary := kUp.GetString("result_summary")
		if summary == "" {
			summary = kUp.GetString("summary")
		}

		if count == 0 {
			sb.WriteString("## Upstream Verified Deliverables\n")
			sb.WriteString("The following upstream deliverable artifacts were produced and verified by prior tasks. Use these artifact paths directly:\n")
		}
		count++
		title := kUp.Title()
		if title == "" {
			title = upID
		}
		fmt.Fprintf(&sb, "- **%s** (`%s`, status: `%s`):\n", title, upID, kUp.Status())
		if len(artifacts) > 0 {
			for _, art := range artifacts {
				fmt.Fprintf(&sb, "  - Deliverable Artifact: `%s`\n", art)
			}
		}
		if summary != "" {
			fmt.Fprintf(&sb, "  - Summary: %s\n", summary)
		}
	}
	if count == 0 {
		return ""
	}
	return sb.String()
}

func resolveOrchestratedItemAndPreflight(ctx context.Context, state *orchestratorState, kItem koi.Inspector, title string) (itemID, personaID string, err error) {
	itemID = kItem.ID()
	if itemID == "" {
		itemID = fmt.Sprintf("generated-%d", time.Now().UnixNano())
	}

	personaID = state.opts.PersonaID
	if personaID == "" {
		personaID = resolveItemPersonaID(kItem)
	}

	if itemID != "" && !strings.HasPrefix(itemID, "generated-") {
		// Pre-flight Graph Validation (CRIT-1)
		prepared, preFlightErr := AssemblePreparedContext(ctx, state.secCtx, state.sp, PreparedContextInput{
			TaskID:      itemID,
			ProjectRoot: state.proc.ProjectRoot(),
			Depth:       5,
		})
		if preFlightErr == nil && !prepared.HasSemanticContext() {
			return "", "", errfmt.Errorf("traceability_gap: Task context for '%s' (ID: %s) lacks concrete semantic instructions (description or criteria). Ensure the graph is linked.", title, itemID)
		}
	}

	if personaID == "" {
		personaID = authcred.DefaultSwarmWorkerAccount
	}
	return itemID, personaID, nil
}

func resolveItemPersonaID(kItem koi.Inspector) string {
	if assignee := kItem.GetString(objects.FieldKeyAssigneePersonaRef); assignee != "" {
		return assignee
	}
	if pRef := kItem.GetString(objects.FieldKeyPersonaRef); pRef != "" {
		return pRef
	}
	if refs := kItem.GetStringSlice(objects.FieldKeyPersonaRefs); len(refs) > 0 {
		return refs[0]
	}
	return ""
}

func resolveMeshSkillSection(ctx context.Context, state *orchestratorState, title, subAgent string) string {
	skillEnforcement, err := agentprompt.LoadRelevantSkills(ctx, state.sp, state.secCtx, fmt.Sprintf("Process task: %s on plan %s", title, title))
	if err == nil && skillEnforcement != nil && len(skillEnforcement.RelevantSkills) > 0 {
		return ""
	}
	broker := meshbroker.NewSkillBroker(state.sp, nil, state.proc.ProjectRoot())
	if subAgent != "coder_agent" {
		return ""
	}
	skillID := localSkillIDByTitle(ctx, state.sp, state.secCtx, "Go AST Expert")
	if skillID == "" {
		return ""
	}
	remoteSkill, ensureErr := broker.EnsureSkill(ctx, skillID)
	if ensureErr != nil {
		return ""
	}
	return fmt.Sprintf("\n## Leased Mesh Capability\n- Skill: %s\n- Provider: %s\n- Token: %s\n- Status: %s\n",
		"Go AST Expert", remoteSkill.Provider, remoteSkill.Token, "Authenticated")
}

func buildOrchestratedTaskSteps(personaID string, validation orchestrationValidation) []map[string]any {
	taskSteps := []map[string]any{{
		objects.FieldKeyTitle:       "Implementation Phase",
		objects.FieldKeyStatus:      objects.ObjectStatusPendingImplementation,
		objects.FieldKeyDescription: paths.RewriteCanonicalCLIInvocations("Resolve the task envelope refs (`zqk object get`, `zqk agent prepare-context <task-id>`) and execute the dynamic task. Do not copy policy or skill bodies onto the task object."),
	}}

	isTechnical := orchestratedPersonaRunsValidation(personaID)

	if !isTechnical || strings.Contains(strings.ToLower(personaID), "architect") {
		taskSteps = append(taskSteps, map[string]any{
			objects.FieldKeyTitle:       "Kernel Graph Composition Context",
			objects.FieldKeyStatus:      objects.ObjectStatusPending,
			objects.FieldKeyDescription: paths.RewriteCanonicalCLIInvocations("Kernel graph composition: use `zqk object get` for the onboarding policy, then `zqk intake` / `zqk object import`; do not script `zqk object create` loops."),
		})
	}

	if isTechnical && validation.configured() {
		taskSteps = append(taskSteps, map[string]any{
			objects.FieldKeyTitle:       "Validation Phase",
			"verification_strategy":     "command_exit_code",
			objects.FieldKeyStatus:      objects.ObjectStatusPending,
			objects.FieldKeyDescription: validation.description(),
			objects.FieldKeyCommand:     validation.command,
		})
	}
	return taskSteps
}

func buildOrchestratedAgentTaskObject(state *orchestratorState, kItem koi.Inspector, itemID, personaID, titleStr string, envelope *agentprompt.TaskEnvelope, validation orchestrationValidation) map[string]any {
	modelTier := "standard"
	if tVal := kItem.GetString(objects.FieldKeyModelTier); tVal != "" {
		modelTier = tVal
	}
	agentTask := map[string]any{
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:              titleStr,
		objects.FieldKeyDescription:        envelope.Description,
		objects.FieldKeyEstimatedEffort:    "1d",
		objects.FieldKeyAssigneePersonaRef: personaID,
		objects.FieldKeyStatus:             orchestratedTaskStatus,
		objects.FieldKeyModelTier:          modelTier,
		objects.FieldKeyTaskSteps:          buildOrchestratedTaskSteps(personaID, validation),
	}
	if len(envelope.PolicyRefs) > 0 {
		agentTask[objects.FieldKeyPolicyRefs] = envelope.PolicyRefs
	}
	var relatedRefs []string
	if len(envelope.SkillRefs) > 0 {
		relatedRefs = append(relatedRefs, envelope.SkillRefs...)
	}
	if itemID != "" && !strings.HasPrefix(itemID, "generated-") {
		relatedRefs = append(relatedRefs, itemID)
	}
	if len(relatedRefs) > 0 {
		agentTask[objects.FieldKeyRelatedObjectRefs] = relatedRefs
	}
	if state.isPipeline {
		agentTask[objects.FieldKeyPipelineRef] = state.planID
	}
	if !state.isPipeline && !state.isStrategicPlan {
		agentTask[objects.FieldKeyPriorityPlanRef] = state.planID
	}
	return agentTask
}

func recordOrchestratedAuditEvent(ctx context.Context, state *orchestratorState, eventType, title string, metadata map[string]any) {
	ev := map[string]any{
		objects.FieldKeyKind:          objects.KindAuditEvent,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyEventType:     eventType,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyMetadata:      metadata,
	}
	if err := state.sp.Create(ctx, state.secCtx, ev); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to record orchestration audit event").
			String("event_type", eventType).
			WithError(err).
			Log()
	}
}

// orchestrateCommandOutput serialises dispatch workers' use of the command's
// output writer and flags. The writer may be a plain bytes.Buffer (the MCP
// in-process runner captures output that way), and cobra initialises flag sets
// lazily on lookup. The zero value is ready to use.
type orchestrateCommandOutput struct {
	mu sync.Mutex
}

func (o *orchestrateCommandOutput) write(cmd *cobra.Command, msg string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return cli.WriteOutput(cmd, []byte(msg))
}

func (o *orchestrateCommandOutput) humanFormat(cmd *cobra.Command) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return cmd == nil || orchestrateHumanFormat(cli.GetFormat(cmd))
}

func writeOrchestrateStatusMessage(ctx context.Context, state *orchestratorState, msg string) {
	if err := state.output.write(state.cmd, msg); err != nil {
		logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to write orchestration status message").
			WithError(err).
			Log()
	}
}

type orchestratedItemMeta struct {
	kItem      koi.Inspector
	title      string
	capability string
	subAgent   string
}

func extractOrchestratedItemMeta(state *orchestratorState, item map[string]any) orchestratedItemMeta {
	kItem := koi.Wrap(item)
	subAgent := state.personaRole
	if subAgentVal := kItem.GetString("sub_agent"); subAgentVal != "" {
		subAgent = subAgentVal
	}
	return orchestratedItemMeta{
		kItem:      kItem,
		title:      kItem.Title(),
		capability: kItem.GetString(objects.FieldKeyCapabilityType),
		subAgent:   subAgent,
	}
}

func resolveOrchestratedItemPreflightAndDeliverables(
	ctx context.Context,
	state *orchestratorState,
	kItem koi.Inspector,
	title string,
) (itemID, personaID, upstreamDeliverables string, err error) {
	itemID, personaID, err = resolveOrchestratedItemAndPreflight(ctx, state, kItem, title)
	if err != nil {
		return "", "", "", err
	}
	upstreamDeliverables = koi.GetString(kItem.Raw(), "upstream_deliverables_section")
	if upstreamDeliverables == "" {
		upstreamDeliverables = resolveVerifiedUpstreamDeliverables(ctx, state.sp, state.secCtx, kItem.Raw())
	}
	return itemID, personaID, upstreamDeliverables, nil
}

func mintOrchestratedTaskEnvelope(ctx context.Context, state *orchestratorState, item map[string]any) (string, error) {
	meta := extractOrchestratedItemMeta(state, item)
	kItem, title, capability, subAgent := meta.kItem, meta.title, meta.capability, meta.subAgent

	meshSkillSection := resolveMeshSkillSection(ctx, state, title, subAgent)

	itemID, personaID, upstreamDeliverables, err := resolveOrchestratedItemPreflightAndDeliverables(ctx, state, kItem, title)
	if err != nil {
		return "", err
	}

	titleStr := fmt.Sprintf("Execute Task: %s", title)
	envelope := buildOrchestrationTaskEnvelope(ctx, state, subAgent, personaID, capability, title, meshSkillSection, upstreamDeliverables)

	existingID, existingStatus, existingDisp, findErr := findExistingOrchestrationTask(ctx, state, title, itemID)
	if findErr != nil {
		return "", findErr
	}
	if existingDisp == orchDispositionSkipDone {
		writeOrchestrateStatusMessage(ctx, state, fmt.Sprintf(strutil.GlyphInfo+"  Skipping '%s': existing ATK %s is %s.\n", titleStr, existingID, existingStatus))
		return existingID, nil
	}
	if existingDisp == orchDispositionReplace && existingID != "" {
		writeOrchestrateStatusMessage(ctx, state, fmt.Sprintf(strutil.GlyphInfo+"  Replacing '%s': existing ATK %s is %s (not reused).\n", titleStr, existingID, existingStatus))
	}

	reuse := existingID != "" && existingDisp == orchDispositionReuse
	agentTask, err := buildValidatedOrchestratedAgentTask(ctx, state, kItem, itemID, personaID, title, envelope, reuse)
	if err != nil {
		return "", err
	}

	var taskID string
	if reuse {
		taskID = existingID
		writeOrchestrateStatusMessage(ctx, state, fmt.Sprintf("♻️  Reusing ATK %s (status=%s) for '%s'\n", taskID, existingStatus, titleStr))
	} else {
		recordOrchestratedAuditEvent(ctx, state, string(audit_event.EventTypePromptRunStart), fmt.Sprintf("Prompt Run Start: %s", title), map[string]any{
			"run_id": state.opts.SessionID,
			"item":   title,
		})
		createCtx := storage.WithCLIOperation(storage.WithSkipWriteBehind(pkgctx.WithPromoteOnCreate(ctx)))
		if createErr := state.sp.Create(createCtx, state.secCtx, agentTask); createErr != nil {
			recordOrchestratedAuditEvent(ctx, state, string(audit_event.EventTypePromptRunError), fmt.Sprintf("Prompt Run Error: %s", title), map[string]any{
				"run_id": state.opts.SessionID,
				"item":   title,
				"error":  createErr.Error(),
			})
			return "", createErr
		}
		createdID := koi.ID(agentTask)
		if createdID == "" {
			return "", errfmt.Errorf("created agent task has no id")
		}
		taskID = createdID
		if state.proc != nil && state.proc.ProjectRoot() != "" {
			if syncErr := storage.SyncCASIndexMapping(state.proc.ProjectRoot(), objects.KindAgentTask, taskID); syncErr != nil {
				logging.LogSwallowedError(syncErr)
			}
		}
	}

	if taskID != "" {
		if err := finalizeMintedOrchestratedTask(ctx, state, kItem, item, itemID, taskID, title); err != nil {
			return "", err
		}
	}

	return taskID, nil
}

func finalizeMintedOrchestratedTask(ctx context.Context, state *orchestratorState, kItem koi.Inspector, item map[string]any, itemID, taskID, title string) error {
	if err := waitForAgentTaskReadable(ctx, state.sp, state.secCtx, taskID); err != nil {
		return err
	}

	if itemID != "" && !strings.HasPrefix(itemID, "generated-") {
		if kItem.Status() != "in_progress" {
			if verifyBLITDDReady(ctx, state.sp, state.secCtx, item) {
				kItem.SetStatus("in_progress")
				if updErr := state.sp.Update(ctx, state.secCtx, itemID, item); updErr != nil {
					logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("Failed to transition backlog item to in_progress").
						ItemID(itemID).
						WithError(updErr).
						Log()
				}
			} else {
				logging.FluentEvent(logging.GetLoggerFromContext(ctx)).Warn("TDD Gate: Backlog item criteria not linked to ready test cases; in_progress transition held").
					ItemID(itemID).Log()
			}
		}
	}

	recordOrchestratedAuditEvent(ctx, state, string(audit_event.EventTypePromptRunComplete), fmt.Sprintf("Prompt Run Complete: %s", title), map[string]any{
		"run_id":      state.opts.SessionID,
		"item":        title,
		"delivery_to": "agent_task:graph",
	})
	return nil
}
