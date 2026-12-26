package objects

// IsCompositionFieldAllowed reports whether a field not defined directly on kind's resolved
// spec is permitted due to trait composition (e.g. occupiable, open_countable, effort_aware, completable),
// universal storage/CAS metadata (version_context, tags), or historical/runtime tracking fields.
func IsCompositionFieldAllowed(kind, field string, spec *Spec) bool {
	if field == FieldKeyVersionContext || field == FieldKeyTags {
		return true
	}
	if isTraitCompositionFieldAllowed(kind, field, spec) {
		return true
	}
	return isLegacyKindCompositionField(kind, field)
}

func isTraitCompositionFieldAllowed(kind, field string, spec *Spec) bool {
	switch field {
	case FieldKeyClaimedBy, FieldKeyClaimedAt, "occupied_by":
		return kind == KindBacklogItem || kindOrSpecHasTrait(kind, spec, TraitOccupiable)
	case "remaining_open_count":
		return kindOrSpecHasTrait(kind, spec, TraitOpenCountable)
	case FieldKeyEffortVariance, FieldKeyActualEffort, FieldKeyEstimatedEffort:
		return kindOrSpecHasTrait(kind, spec, "effort_aware")
	case FieldKeyPercentComplete, "started_at", "completed_at":
		return kind != KindWorkflow && kindOrSpecHasTrait(kind, spec, "completable", "effort_aware")
	default:
		return false
	}
}

func kindOrSpecHasTrait(kind string, spec *Spec, traits ...string) bool {
	for _, trait := range traits {
		if KindHasNamedTrait(kind, trait) || SpecHasTrait(spec, trait) {
			return true
		}
	}
	return false
}

func isLegacyKindCompositionField(kind, field string) bool {
	fields, ok := legacyKindCompositionFields[kind]
	if !ok {
		return false
	}
	_, allowed := fields[field]
	return allowed
}

var legacyKindCompositionFields = map[string]map[string]struct{}{
	KindWorkflow: fieldSet(
		"name", "workflow_steps", "trigger_events",
	),
	KindPriorityPlan: fieldSet(
		"commit_hashes", "commit_refs", "notes", FieldKeyRequirementRefs, "requirement_ref",
	),
	KindTechnicalDebt: fieldSet(
		"debt_type", "impact_assessment", "target_resolution_date", "resolution_summary",
		"impact", "priority", "remediation", "goal_refs", "goal_ref", "priority_plan_ref", "milestone_ref",
	),
	KindPolicy: fieldSet(
		"enforcement_level", "custom_field_1", "custom_field_2",
	),
	KindCriteria: fieldSet(
		"evidence",
		"acceptance_method",
		"actual_effort",
		"actual_result",
		"artifacts",
		"backlog_item_ref",
		"backlog_item_refs",
		"bundle_command_fingerprint",
		"bundle_log_path",
		"commit_refs",
		"completeness_validation",
		"conditions",
		"context",
		"criteria_type",
		"criterion_id",
		"evidence_refs",
		"job_id",
		"notes",
		"origin_project",
		"origin_system",
		"priority_tier",
		"requirement_ref",
		"success_criteria",
		"verification_method",
		"workstream_refs",
	),
	KindAgentTask: fieldSet(
		"actual_effort",
		"agent_heartbeat",
		"agent_pid",
		"backlog_item_ref",
		"branch_name",
		"branch_ref",
		"claimed_at",
		"claimed_by",
		"commit_hash",
		"git_branch",
		"commit_hashes",
		"commit_refs",
		"completed_at",
		"cvs_ref",
		"description",
		"estimated_effort",
		"execution_prompt",
		"exit_when_cvs_completed",
		"for_ref",
		"hourglass_on",
		"milestone_ref",
		"milestone_refs",
		"notes",
		"parent_ref",
		"pipeline_ref",
		"priority_plan_ref",
		"prompt",
		"started_at",
		"task_steps",
	),
	KindBacklogItem: fieldSet(
		"acceptance_criteria",
		"acceptance_evidence",
		"actual_effort_hours",
		"actual_result",
		"assignee_persona_ref",
		"base_sha",
		"blocked_by_refs",
		"bundle_command_fingerprint",
		"bundle_log_path",
		"commit_hash",
		"commit_hashes",
		"commit_hashes[]",
		"commit_refs",
		"completion_notes",
		"decision_refs",
		"document_refs",
		"dependency_refs",
		"estimated_effort_hours",
		"evaluation_rating",
		"evidence_refs",
		"external_refs",
		"instructions",
		"job_id",
		"level_up_rating",
		"metadata",
		"milestone_id",
		"milestone_ref",
		"next_action",
		"note",
		"occupied_by",
		"owned_by",
		"owner",
		"path_match",
		"persona",
		"persona_ref",
		"priority_plan_id",
		"rating",
		"related_docs",
		"related_items",
		"requirement_ref",
		"requirement_refs-",
		"resolution_reason",
		"score",
		"source",
		"stakeholder_refs",
		"stakeholder_type",
		"story_points",
		"team_configuration_ref",
		"test_case_refs",
		"test_failure_reason",
		"technical_spec_refs",
		"tracker",
		"type",
		"validation_evidence",
		"verification_hash",
		"workstream_ref",
	),
	KindTestCase: fieldSet(
		"verification_hash", "verified_artifact_refs",
	),
	KindRequirement: fieldSet(
		"verification_hash",
	),
	KindZqkSession: fieldSet(
		FieldKeyAgreementMode,
		FieldKeyConsumerKernelRef,
		FieldKeyProviderKernelRef,
		FieldKeyResourceRef,
		FieldKeySessionMode,
		FieldKeyTokenID,
		FieldKeyConsumedUnits,
		FieldKeyMaxUnits,
		FieldKeyTermType,
		FieldKeyRevokedAt,
	),
}

func fieldSet(fields ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		set[f] = struct{}{}
	}
	return set
}

// SpecHasTrait reports whether a resolved spec contains the given trait.
func SpecHasTrait(spec *Spec, trait string) bool {
	if spec == nil {
		return false
	}
	for _, t := range spec.ResolvedTraits {
		if t == trait {
			return true
		}
	}
	for _, t := range spec.Traits {
		if t == trait {
			return true
		}
	}
	return false
}
