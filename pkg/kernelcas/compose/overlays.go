package compose

import (
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

// kindOverlayRules migrates former Go customRuleValidators into declarative rules.
// TRACK: /
func kindOverlayRules(objectKind, intent string) []Rule {
	return kindOverlayRulesWithLoaders(objectKind, intent, nil, nil)
}

func kindOverlayRulesWithLoaders(objectKind, intent string, specLoader *objects.SpecLoader, lcLoader *objects.LifecycleLoader) []Rule {
	var rules []Rule
	switch objectKind {
	case objects.KindBacklogItem:
		rules = backlogItemOverlay()
		if intent == IntentTransition {
			rules = append(rules, backlogItemTransitionOverlay()...)
		}
	case objects.KindGoal:
		rules = goalOverlay()
	case objects.KindMilestone:
		rules = milestoneOverlay()
	case objects.KindImportantDate:
		rules = importantDateOverlay()
	case objects.KindTestCase:
		rules = testCaseOverlay()
	case objects.KindTechnicalDebt:
		rules = technicalDebtOverlay()
	case objects.KindPriorityPlan:
		rules = priorityPlanOverlay()
	case objects.KindRequirement:
		rules = requirementOverlay()
		// Create + promote off conceptual: empty criteria_refs is a missing
		// traceability pipeline, not an optional field. Updates of already-originated
		// REQs stay editable so residual inventory can be repaired.
		// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
		if intent == IntentCreate || intent == IntentTransition {
			rules = append(rules, requirementTracePipelineOverlay()...)
		}
	case objects.KindCriteria:
		rules = criteriaOverlay()
	case objects.KindWorkstream:
		rules = workstreamOverlay()
	case objects.KindWorkflow:
		rules = workflowOverlay()
	case objects.KindPipeline:
		rules = pipelineOverlay()
	case objects.KindConvergenceSession:
		rules = convergenceSessionOverlay()
	case objects.KindDisplay:
		rules = displayOverlay()
	case objects.KindDepartment:
		rules = departmentOverlay()
	case objects.KindDivision:
		rules = divisionOverlay()
	case objects.KindOrganizationalChange:
		rules = organizationalChangeOverlay()
	case objects.KindMission:
		rules = missionOverlay()
	case objects.KindOrganization:
		rules = organizationOverlay()
	case objects.KindComponent:
		rules = componentOverlay()
	case objects.KindDecision:
		rules = selfDAGRules(objects.FieldKeyDecisionRefs)
	case objects.KindGlossaryTerm:
		rules = selfDAGRules(objects.FieldKeyAliasRefs)
	case objects.KindQuestion:
		rules = selfDAGRules(objects.FieldKeyRelatedQuestionRefs)
	case objects.KindScenario:
		rules = selfDAGRules(objects.FieldKeyScenarioRefs)
	case objects.KindZqkSession:
		rules = selfDAGRules(objects.FieldKeyParentSessionRef)
	}

	if intent == IntentTransition {
		has, err := objects.KindHasTrait(objectKind, objects.TraitOccupiable)
		if err != nil {
			logging.LogSwallowedError(err)
		} else if has {
			rules = append(rules, occupiableTransitionOverlay()...)
		}
	}
	rules = append(rules, traitOverlayRulesWithLoaders(objectKind, intent, specLoader, lcLoader)...)

	// All narrative planning objects crossing CAS boundary require a description unless preliminary or terminal.
	if objects.KindRequiresDescription(objectKind) {
		rules = append(rules, Rule{
			ID: "require_description_cas_boundary",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyDescription,
				"message":             "description must be populated (CAS boundary requirement)",
				"skip_preliminary":    true,
				"skip_terminal":       true,
			},
		})
	}
	return rules
}

// selfDAGRules refuse ID==self and 2-cycles on a same-kind ref field.
func selfDAGRules(field string) []Rule {
	return []Rule{
		{
			ID: "self_id_" + field,
			Op: OpRefuseSelfRef,
			Config: map[string]any{
				objects.FieldKeyField: field,
				"message":             field + " must not contain this object's id",
			},
		},
		{
			ID: "two_cycle_" + field,
			Op: OpRefuseTwoCycle,
			Config: map[string]any{
				objects.FieldKeyField: field,
				"message":             field + " must not form a 2-cycle",
			},
		},
	}
}

func backlogItemOverlay() []Rule {
	return []Rule{
		{
			ID: "bli_hierarchical_chain",
			Op: OpRequireRefAny,
			Config: map[string]any{
				"fields":                   []any{"goal_refs", "requirement_refs"},
				"skip_terminal":            true,
				"skip_preliminary":         true,
				"skip_heal_glass":          true,
				"message":                  "backlog_item must have at least one goal_ref or requirement_ref to maintain the Hierarchical Chain of Integrity",
				"field_label":              "goal_refs/requirement_refs",
				objects.FieldKeyObjectKind: objects.KindBacklogItem,
			},
		},
		{
			ID: "bli_priority_when_ready",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyPriority,
				"fields":                 []any{objects.FieldKeyPriority, objects.FieldKeyPriorityTier},
				objects.FieldKeyStatuses: []any{objects.ObjectStatusPlanned, objects.ObjectStatusInProgress},
				"message":                "priority or priority_tier must be set when backlog_item is planned or in_progress",
			},
		},
		{
			ID: "bli_legitimate_priority_values",
			Op: OpValidatePriorityValues,
			Config: map[string]any{
				"priority_message": "priority must be one of (critical, high, medium, low, p0, p1, p2, p3)",
				"tier_message":     "priority_tier must be one of (P0, P1, P2, P3)",
			},
		},
		{
			ID: "bli_refuse_complete_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":    objects.FieldKeyPriorityPlanRef,
				"refuse_when":   []any{objects.ObjectStatusComplete},
				"message_fmt":   "cannot assign priority_plan_ref %s because the target priority plan is in '%s' state (Scope Creep Protection)",
				"new_link_only": true,
			},
		},
		{
			// Sealed-column immutability: once a plan is execution-facing (active / in_progress),
			// refuse *new* membership. Mid-flight gaps get a new grooming (intake) column —
			// never stuff the locked set. Existing links (same priority_plan_ref) still update freely.
			// TRACK: sealed-plan membership refuse
			ID: "bli_refuse_new_link_execution_facing_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":    objects.FieldKeyPriorityPlanRef,
				"refuse_when":   []any{objects.ObjectStatusActive, objects.ObjectStatusInProgress},
				"message_fmt":   "cannot assign priority_plan_ref %s: priority plan is '%s' (execution-facing / sealed); use 'object ref add <item> <plan> --override --reason-code <reason>', demote the plan with 'object demote <plan> --to grooming', or open a grooming plan for new work instead of stuffing the locked column",
				"new_link_only": true,
			},
		},
		{
			// Hold invariant: planned work cannot remain on a complete plan (same class as new-link refuse).
			ID: "bli_planned_refuses_complete_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":         objects.FieldKeyPriorityPlanRef,
				"when_object_status": []any{objects.ObjectStatusPlanned},
				"refuse_when":        []any{objects.ObjectStatusComplete},
				"message_fmt":        "backlog_item cannot stay planned on complete priority plan %s (status %s); reopen the plan or complete/move the item",
			},
		},
		{
			ID: "bli_execution_facing_membership",
			Op: OpRefuseExecutionFacingMembership,
			Config: map[string]any{
				"plan_field":  objects.FieldKeyPriorityPlanRef,
				"message_fmt": "backlog item status %q cannot link to %s priority plan %s; demote the plan to grooming (or promote the item to planned) so execution-facing scope stays ready-only",
			},
		},
		{
			// State ceiling: archived is the history membrane of the Gantt container.
			// A child cannot occupy archived while its priority_plan is live or complete.
			// Draft-plane items with no priority_plan_ref still park. TRACK
			ID: "bli_archived_requires_archived_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":          objects.FieldKeyPriorityPlanRef,
				"when_object_status":  []any{objects.ObjectStatusArchived},
				"require_plan_status": []any{objects.ObjectStatusArchived},
				"message_fmt":         "backlog_item cannot be archived because priority_plan %s is in '%s' status (must be 'archived'; promote the plan)",
			},
		},
		{
			ID: "bli_refuse_duplicate_refs",
			Op: OpRefuseDuplicateRefs,
		},
		{
			ID: "bli_refuse_unknown_fields",
			Op: OpRefuseUnknownFields,
		},
	}
}

// backlogItemTransitionOverlay encodes lifecycle ready-state promote gates for TransitionStatus.
// TRACK: follow-up in kernel backlog
func backlogItemTransitionOverlay() []Rule {
	return []Rule{
		{
			ID: "bli_transition_plan_ref",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyPriorityPlanRef,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusPlanned, objects.ObjectStatusInProgress},
				"message":                "priority_plan_ref must be set when backlog_item is planned or in_progress",
			},
		},
		{
			ID: "bli_transition_milestone",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				"fields":                 []any{objects.FieldKeyMilestoneRef, objects.FieldKeyMilestoneRefs},
				objects.FieldKeyField:    objects.FieldKeyMilestoneRef,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusPlanned, objects.ObjectStatusInProgress},
				"message":                "at least one milestone_ref must be linked when backlog_item is planned or in_progress",
			},
		},
		{
			// CRI-SHOVEL-READY on promote INTO in_progress. Destination planned is
			// gated by the lifecycle token (except in_progress→planned demote).
			// TRACK: CAP dor-gap vs empty-column split.
			ID: "bli_transition_shovel_ready",
			Op: OpShovelReadyWhenStatus,
			Config: map[string]any{
				objects.FieldKeyStatuses: []any{objects.ObjectStatusInProgress},
				"message":                "CRI-SHOVEL-READY: in_progress backlog items need requirement_refs|technical_spec_refs, criteria_refs, estimated_effort|scope, and persona|stakeholders (and must not be blocked)",
			},
		},
		// Plan immutability / execution gate: execution-locked BLI (testing/in_progress) requires shovel-ready or locked plan.
		// TRACK: follow-up in kernel backlog
		{
			ID: "bli_in_progress_requires_execution_facing_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":          objects.FieldKeyPriorityPlanRef,
				"when_object_status":  []any{"testing", objects.ObjectStatusInProgress},
				"require_plan_status": []any{objects.ObjectStatusActive, objects.ObjectStatusInProgress},
				"message_fmt":         paths.RewriteCanonicalCLIInvocations("backlog_item cannot advance past planned because priority_plan %s is in '%s' status (must be 'active' or 'in_progress'); promote the plan first: zqk object promote %[1]s"),
			},
		},
		{
			ID: "bli_complete_refuses_unsealed_plan",
			Op: OpRefusePlanStatus,
			Config: map[string]any{
				"plan_field":         objects.FieldKeyPriorityPlanRef,
				"when_object_status": []any{objects.ObjectStatusComplete},
				"refuse_when":        []any{objects.ObjectStatusGrooming, objects.ObjectStatusOriginated, objects.ObjectStatusConceptual},
				"message_fmt":        paths.RewriteCanonicalCLIInvocations("backlog_item cannot complete while priority_plan %s is in '%s' status; promote the plan first: zqk object promote %[1]s"),
			},
		},
	}
}

func goalOverlay() []Rule {
	return []Rule{
		{
			ID: "goal_desc_min",
			Op: OpMinStringLen,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyDescription,
				"min_len":             20,
				"message":             "goal description must be at least 20 characters to ensure semantic depth",
			},
		},
		{
			ID: "goal_metric_when_active",
			Op: OpRequireFieldWhenActive,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyMetric,
				"message":             "active goal must specify a metric to evaluate launch value",
				objects.FieldKeyKind:  objects.KindGoal,
			},
		},
		{
			ID: "goal_target_when_active",
			Op: OpRequireFieldWhenActive,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyTarget,
				"message":             "active goal must specify a target threshold to evaluate launch value",
				objects.FieldKeyKind:  objects.KindGoal,
			},
		},
		{
			ID: "goal_no_priority_plan_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPriorityPlanRef,
				"message":             "goal is a timeless strategic compass and must not store priority_plan_ref; priority plans schedule backlog_items or technical_debt, not goals",
			},
		},
		{
			ID: "goal_no_priority_plan_multi_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPriorityPlanRefs,
				"message":             "goal is a timeless strategic compass and must not store priority_plan_refs; priority plans schedule backlog_items or technical_debt, not goals",
			},
		},
		{
			// Occupancy is child-owned.
			ID: "goal_no_backlog_item_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyBacklogItemRefs,
				"message":             "goal must not store backlog_item_refs; occupancy is child-owned via backlog_item.goal_refs",
			},
		},
		{
			ID: "goal_no_requirement_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRequirementRefs,
				"message":             "goal must not store requirement_refs; occupancy is child-owned via requirement.goal_refs",
			},
		},
		{
			ID: "goal_no_milestone_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyMilestoneRefs,
				"message":             "goal must not store milestone_refs; occupancy is child-owned via milestone.goal_refs",
			},
		},
	}
}

func milestoneOverlay() []Rule {
	rules := []Rule{
		{
			// Occupancy is child-owned.
			ID: "mil_no_backlog_item_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyBacklogItemRefs,
				"message":             "milestone must not store backlog_item_refs; occupancy is child-owned via backlog_item.milestone_refs",
			},
		},
		{
			ID: "mil_no_requirement_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRequirementRefs,
				"message":             "milestone must not store requirement_refs; occupancy is child-owned via requirement.milestone_refs",
			},
		},
		{
			ID: "mil_date_when_scheduled",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyTargetDate,
				"fields":                 []any{objects.FieldKeyTargetDate, objects.FieldKeyDeadline},
				objects.FieldKeyStatuses: []any{objects.ObjectStatusNotStarted, objects.ObjectStatusInProgress},
				"message":                "target_date or deadline must be set when milestone is not_started or in_progress",
			},
		},
		{
			ID: "mil_active_criteria_refs",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyCriteriaRefs,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusInProgress},
				"message":                "criteria_refs must be linked when milestone is active",
			},
		},
	}
	out := append([]Rule{}, rules...)
	out = append(out, selfDAGRules(objects.FieldKeyPrerequisiteRefs)...)
	out = append(out, selfDAGRules(objects.FieldKeyBlockedByRefs)...)
	return out
}

func importantDateOverlay() []Rule {
	return []Rule{
		{
			ID: "important_date_active_date",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyDate,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusActive},
				"format":                 "iso8601_date",
				"message":                "date must be set to a valid ISO-8601 date (YYYY-MM-DD) when important_date is active",
			},
		},
		{
			ID: "important_date_active_date_type",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyDateType,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusActive},
				"message":                "date_type must be set when important_date is active",
			},
		},
		{
			ID: "important_date_active_importance",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyImportance,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusActive},
				"message":                "importance must be set when important_date is active",
			},
		},
	}
}

func workstreamOverlay() []Rule {
	rules := []Rule{
		{
			// Occupancy is child-owned.
			ID: "ws_no_requirement_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRequirementRefs,
				"message":             "workstream must not store requirement_refs; occupancy is child-owned via requirement.workstream_refs",
			},
		},
		{
			ID: "ws_no_milestone_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyMilestoneRefs,
				"message":             "workstream must not store milestone_refs; occupancy is child-owned via milestone.workstream_refs",
			},
		},
	}
	return append(rules, selfDAGRules(objects.FieldKeyWorkstreamRefs)...)
}

func workflowOverlay() []Rule {
	return []Rule{
		{
			ID: "workflow_refuse_percent_complete",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPercentComplete,
				"message":             "percent_complete is a lifecycle document field, not a workflow field (TDE-CEF-CAS-SPEC-FIELD-DIFF-001)",
			},
		},
		{
			ID: "workflow_refuse_unknown_fields",
			Op: OpRefuseUnknownFields,
		},
		{
			ID: "workflow_refuse_duplicate_refs",
			Op: OpRefuseDuplicateRefs,
		},
	}
}

func testCaseOverlay() []Rule {
	return []Rule{
		{
			ID: "tc_path_when_active",
			Op: OpRequireFieldWhenActive,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPathOrID,
				"message":             "test_case must specify a valid path_or_id to be executable",
				objects.FieldKeyKind:  objects.KindTestCase,
				"include_terminal":    true,
			},
		},
	}
}

func priorityPlanOverlay() []Rule {
	return []Rule{
		{
			ID: "pri_active_order",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyActiveOrder,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusActive},
				"message":                "active_order must be set when priority_plan is active",
			},
		},
		{
			// Execution lock and terminal statuses leave the roadmap queue.
			// Numeric active_order is only for shovel-ready active plans (unique among actives).
			// TRACK: /
			ID: "pri_active_order_cleared_when_locked",
			Op: OpRefuseFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyActiveOrder,
				objects.FieldKeyStatuses: []any{
					objects.ObjectStatusInProgress,
					objects.ObjectStatusComplete,
					objects.ObjectStatusArchived,
					objects.ObjectStatusCancelled,
				},
				"message": "active_order must be unset once priority_plan is in_progress, complete, archived, or cancelled",
			},
		},
		{
			// Spec removed parent→child membership; instances must not carry the key.
			// TRACK: child-owned priority_plan membership.
			ID: "pri_no_backlog_item_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyBacklogItemRefs,
				"message":             paths.RewriteCanonicalCLIInvocations("priority_plan must not store backlog_item_refs; membership is child-owned via backlog_item.priority_plan_ref (use zqk pplan add/remove)"),
			},
		},
		{
			ID: "pri_no_backlog_related_refs",
			Op: OpRefuseRefPrefix,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRelatedObjectRefs,
				"prefix":              "BLI-",
				"message":             "priority_plan.related_object_refs must not contain backlog items; membership is child-owned via backlog_item.priority_plan_ref",
			},
		},
	}
}

func requirementOverlay() []Rule {
	return []Rule{
		{
			ID: "require_description",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: "description",
				"message":             "description must be populated (CAS completeness barrier)",
				"skip_preliminary":    true,
				"skip_terminal":       true,
			},
		},
		{
			ID: "req_refuse_complete_with_unverified_criteria",
			Op: OpRefuseChildStatus,
			Config: map[string]any{
				"when_parent_status": []any{objects.ObjectStatusComplete},
				"child_field":        objects.FieldKeyCriteriaRefs,
				// These are the criteria lifecycle's own unverified statuses. The rule previously
				// named "unverified" and "not_started", neither of which criteria has ever
				// defined, so it matched nothing and the barrier did not exist. archived and
				// rejected stay out on purpose: neither is pending evidence, so neither is an
				// obstacle to completing the parent — same treatment they get in
				// validation.refStatusRules for the linked-criteria constraint.
				"refuse_child_status": []any{
					objects.ObjectStatusAwaitingVerification,
					objects.ObjectStatusInProgress,
					objects.ObjectStatusBlocked,
				},
				"message_fmt": "cannot complete requirement because criteria %s is in '%s' status (must be validated or complete, or not linked)",
			},
		},
		{
			// Occupancy is child-owned.
			ID: "req_no_backlog_item_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyBacklogItemRefs,
				"message":             "requirement must not store backlog_item_refs; occupancy is child-owned via backlog_item.requirement_refs",
			},
		},
		{
			ID: "req_no_crit_related_refs",
			Op: OpRefuseRefPrefix,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRelatedObjectRefs,
				"prefix":              "CRIT-",
				"message":             "requirement.related_object_refs must not contain criteria; composition is parent-owned via requirement.criteria_refs",
			},
		},
		{
			ID: "req_no_test_case_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyTestCaseRefs,
				"message":             "requirement must not store test_case_refs; occupancy is child-owned via test_case.requirement_refs",
			},
		},
		{
			ID: "req_no_technical_spec_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyTechnicalSpecRefs,
				"message":             "requirement must not store technical_spec_refs; occupancy is child-owned via technical_spec.requirement_refs",
			},
		},
		{
			ID: "req_no_priority_plan_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPriorityPlanRef,
				"message":             "requirement is a timeless contract and must not store priority_plan_ref; priority plans schedule backlog_items or technical_debt, not requirements",
			},
		},
		{
			ID: "req_no_priority_plan_multi_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPriorityPlanRefs,
				"message":             "requirement is a timeless contract and must not store priority_plan_refs; priority plans schedule backlog_items or technical_debt, not requirements",
			},
		},
	}
}

// requirementTracePipelineOverlay refuses a non-preliminary requirement without
// criteria_refs. Conceptual draft is the only status that may exist without a
// pipeline; leaving it requires `zqk workflow gen-trace-pipeline <REQ>`.
// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
func requirementTracePipelineOverlay() []Rule {
	return []Rule{
		{
			ID: "req_trace_pipeline_criteria",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyCriteriaRefs,
				"message":             paths.RewriteCanonicalCLIInvocations("requirement.criteria_refs must be populated before leaving conceptual (CAS traceability barrier). Run: zqk workflow gen-trace-pipeline <REQ-id>"),
				"skip_preliminary":    true,
				"skip_terminal":       true,
			},
		},
	}
}

func pipelineOverlay() []Rule {
	return []Rule{
		{
			// Occupancy is child-owned.
			ID: "pipeline_no_agent_task_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyAgentTaskRefs,
				"message":             "pipeline must not store agent_task_refs; occupancy is child-owned via agent_task.pipeline_ref",
			},
		},
	}
}

func convergenceSessionOverlay() []Rule {
	return []Rule{
		{
			// Occupancy is child-owned.
			ID: "cvs_no_backlog_item_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyBacklogItemRefs,
				"message":             "convergence_session must not store backlog_item_refs; occupancy is child-owned via backlog_item.convergence_session_ref",
			},
		},
	}
}

func displayOverlay() []Rule {
	return []Rule{
		{
			// Occupancy is child-owned.
			ID: "display_no_component_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyComponentRefs,
				"message":             "display must not store component_refs; occupancy is child-owned via component.display_ref",
			},
		},
	}
}

func departmentOverlay() []Rule {
	return []Rule{
		{
			ID: "dept_no_team_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyTeamRefs,
				"message":             "department must not store team_refs; occupancy is child-owned via team.department_ref",
			},
		},
	}
}

func divisionOverlay() []Rule {
	rules := []Rule{
		{
			ID: "div_no_team_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyTeamRefs,
				"message":             "division must not store team_refs; occupancy is child-owned via team.division_ref",
			},
		},
		{
			ID: "div_no_child_division_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyChildDivisionRefs,
				"message":             "division must not store child_division_refs; tree occupancy is child-owned via parent_division_ref",
			},
		},
	}
	return append(rules, selfDAGRules(objects.FieldKeyParentDivisionRef)...)
}

func componentOverlay() []Rule {
	rules := []Rule{
		{
			ID: "comp_no_child_component_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyChildComponentRefs,
				"message":             "component must not store child_component_refs; tree occupancy is child-owned via parent_component_refs",
			},
		},
	}
	return append(rules, selfDAGRules(objects.FieldKeyParentComponentRefs)...)
}

func organizationalChangeOverlay() []Rule {
	return []Rule{
		{
			ID: "orgchg_no_impact_analysis_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyImpactAnalysisRefs,
				"message":             "organizational_change must not store impact_analysis_refs; occupancy is child-owned via impact_analysis.change_ref",
			},
		},
	}
}

func missionOverlay() []Rule {
	return []Rule{
		{
			// Occupancy is child-owned.
			ID: "mission_no_persona_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPersonaRefs,
				"message":             "mission must not store persona_refs; occupancy is child-owned via persona.mission_refs",
			},
		},
	}
}

func organizationOverlay() []Rule {
	return []Rule{
		{
			ID: "org_no_partnership_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyPartnershipRefs,
				"message":             "organization must not store partnership_refs; membership of a partnership is parent-owned via partnership.organization_refs",
			},
		},
	}
}

func criteriaOverlay() []Rule {
	return []Rule{
		{
			ID: "require_description",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: "description",
				"message":             "description must be populated (CAS completeness barrier)",
				"skip_preliminary":    true,
				"skip_terminal":       true,
			},
		},
		{
			// Hash CAS must not persist criteria without category. Create parks
			// incomplete objects on the draft plane; this overlay refuses promote
			// / update materialize.
			ID: "crit_require_category",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyCategory,
				"message":             "criteria requires category (functional|non-functional|acceptance|test|performance|security|compliance)",
			},
		},
		{
			// Parent-owned composition.
			ID: "crit_no_requirement_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRequirementRefs,
				"message":             "criteria must not store requirement_refs; composition is parent-owned via requirement.criteria_refs",
			},
		},
		{
			ID: "crit_no_milestone_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyMilestoneRefs,
				"message":             "criteria must not store milestone_refs; composition is parent-owned via milestone.criteria_refs",
			},
		},
		{
			ID: "crit_no_req_related_refs",
			Op: OpRefuseRefPrefix,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRelatedObjectRefs,
				"prefix":              "REQ-",
				"message":             "criteria.related_object_refs must not contain requirements; composition is parent-owned via requirement.criteria_refs",
			},
		},
	}
}

// occupiableTransitionOverlay requires claimed_by when transitioning into in_progress on occupiable kinds.
func occupiableTransitionOverlay() []Rule {
	return []Rule{
		{
			ID: "occupiable_transition_claimed_by",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyClaimedBy,
				objects.FieldKeyStatuses: []any{objects.ObjectStatusInProgress},
				"message":                "claimed_by must be set when transitioning into in_progress on occupiable objects (exclusive claim required)",
			},
		},
	}
}

func traitOverlayRulesWithLoaders(objectKind, intent string, loader *objects.SpecLoader, lcLoader *objects.LifecycleLoader) []Rule {
	var rules []Rule
	if intent != IntentTransition {
		return rules
	}

	if loader == nil {
		loader = objects.GetGlobalSpecLoader()
	}
	spec, err := loader.LoadSpecWithInheritance(objectKind + ".yaml")
	if err != nil || spec == nil {
		return rules
	}
	if lcLoader == nil {
		lcLoader = objects.GetGlobalLifecycleLoader()
	}
	lc, err := lcLoader.LoadLifecycle(objectKind)
	if err != nil || lc == nil {
		return rules
	}

	hasTrait := func(t string) bool {
		for _, rt := range spec.ResolvedTraits {
			if rt == t {
				return true
			}
		}
		return false
	}

	var effortStatuses []any
	var priorityStatuses []any

	for _, st := range lc.Statuses {
		role := st.Role
		if role == "" {
			switch st.Value {
			case objects.ObjectStatusInProgress, "testing":
				role = "execution_locked"
			case objects.ObjectStatusPlanned:
				role = "shovel_ready"
			}
		}
		if role == "execution_locked" || st.WorkDone {
			effortStatuses = append(effortStatuses, st.Value)
		}
		if role == "shovel_ready" || role == "execution_locked" {
			priorityStatuses = append(priorityStatuses, st.Value)
		}
	}

	if hasTrait("effort_aware") && len(effortStatuses) > 0 {
		rules = append(rules, Rule{
			ID: "trait_transition_estimated_effort",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyEstimatedEffort,
				objects.FieldKeyStatuses: effortStatuses,
				"message":                "estimated_effort must be set when effort_aware object is in_progress or complete",
			},
		})
	}

	if hasTrait("priority_aware") && len(priorityStatuses) > 0 {
		rules = append(rules, Rule{
			ID: "trait_transition_priority_tier",
			Op: OpRequireFieldWhenStatus,
			Config: map[string]any{
				objects.FieldKeyField:    objects.FieldKeyPriorityTier,
				objects.FieldKeyStatuses: priorityStatuses,
				"message":                "priority_tier must be set when priority_aware object is planned or in_progress",
			},
		})
	}

	return rules
}

func technicalDebtOverlay() []Rule {
	return []Rule{
		{
			ID: "tde_require_description",
			Op: OpRequireField,
			Config: map[string]any{
				objects.FieldKeyField: "description",
				"message":             "description must be populated describing the defect, smell, or non-functional issue (CAS completeness barrier)",
				"skip_preliminary":    true,
				"skip_terminal":       true,
			},
		},
		{
			ID: "tde_no_requirement_refs",
			Op: OpRefuseFieldPresent,
			Config: map[string]any{
				objects.FieldKeyField: objects.FieldKeyRequirementRefs,
				"message":             "technical debt belongs to the non-functional behavior plane and must not store requirement_refs; link to goals or backlog items instead",
			},
		},
	}
}
