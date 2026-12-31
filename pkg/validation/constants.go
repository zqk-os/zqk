package validation

import (
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/shovelready"
)

// Validation cache and state cache constants.
// Use these instead of magic strings so updates and discovery are in one place.

const (
	// MaxObjectIDLength is the maximum allowed length for an object ID.
	// Enforced by IDValidator, base_object spec (max_length), and WAL append. Single source of truth for ID length cap.
	// Prevents malformed or corrupted IDs (e.g. from YAML id: | blocks) from causing unbounded WAL lines.
	MaxObjectIDLength = 2048

	// MaxValidationCacheEntries is the maximum number of validation states held in memory.
	// When exceeded on Load we stop loading; when exceeded on Set we evict oldest by LastValidated.
	// Prevents validation cache from holding multi-GB as object volume grows.
	MaxValidationCacheEntries = 300_000

	// ValidationCacheVersion is the version written to validation_cache.json.
	// Bump when cache schema or semantics change.
	ValidationCacheVersion = "1.0.0"

	// NoSourceCodeAvailableChecksum is returned only when neither the running
	// executable nor any checker/lifecycle source files can be read. Production
	// binaries still fingerprint os.Executable so a rebuild invalidates the cache.
	NoSourceCodeAvailableChecksum = "no-source-code-available"
)

const (
	PathCheckInstanceValidationHelpers = "cmd/zqk/system/check_instance_validation_helpers.go"
	PathCheckImplValidators            = "cmd/zqk/system/check_impl_validators.go"
	PathSpecAutoFixer                  = "cmd/zqk/system/spec_auto_fixer.go"
	PathGoValidator                    = "pkg/validation/go_validator.go"
	PathInstanceValidator              = "pkg/validation/instance_validator.go"
)

var (
	PathCriteriaLifecycleYAML           = "packs/work/lifecycles/criteria_lifecycle.yaml"
	PathConvergenceSessionLifecycleYAML = paths.ProcessInternalLifecyclesDir + "/kernel/convergence_session_lifecycle.yaml"
	PathBacklogItemLifecycleYAML        = "packs/work/lifecycles/backlog_item_lifecycle.yaml"
	PathPriorityPlanLifecycleYAML       = "packs/work/lifecycles/priority_plan_lifecycle.yaml"
)

// ValidationCodeChecksumFiles are named paths always unioned into the checker
// fingerprint (sparse test roots still hash these when present). Production
// coverage is ValidationCodeChecksumGlobs plus the running executable — do not
// grow this list as the primary way to catch checker edits.
var ValidationCodeChecksumFiles = []string{
	PathCheckInstanceValidationHelpers,
	PathCheckImplValidators,
	PathSpecAutoFixer,
	PathGoValidator,
	PathInstanceValidator,
	PathCriteriaLifecycleYAML,
	PathConvergenceSessionLifecycleYAML,
	PathBacklogItemLifecycleYAML,
	PathPriorityPlanLifecycleYAML,
}

// ValidationCodeChecksumGlobs are filepath.Glob patterns from project root.
// check*.go is the Layer 1 checker tree (including check_references_helpers.go);
// parser covers ExtractReferenceFields; validation package + all lifecycle YAMLs
// cover validator and occupancy-machine edits. *_test.go is skipped.
// --clear-cache is break-glass, not the reload path.
var ValidationCodeChecksumGlobs = []string{
	"cmd/zqk/system/check*.go",
	"cmd/zqk/system/async_check*.go",
	"cmd/zqk/system/*validation*.go",
	"cmd/zqk/system/spec_auto_fixer*.go",
	"pkg/validation/*.go",
	"pkg/migration/parser/*.go",
	paths.ProcessInternalLifecyclesDir + "/*/*.yaml",
	paths.ProcessInternalLifecyclesDir + "/*.yaml",
	"packs/work/lifecycles/*.yaml",
}

const (
	KindValidationRule      = "validation_rule"
	DirValidationRules      = "validation_rules"
	RuleTypeFieldPresence   = "field_presence"
	RuleTypeActiveReference = "active_reference"
	RuleTypeAlignment       = "alignment"
)

// Standard issue category names across validation and systemcheck (SSOT).
const (
	CategoryIntegrity          = "integrity"
	CategoryInstanceValidation = "instance_validation"
	CategoryValidationError    = "validation_error"
	CategoryValidationTimeout  = "validation_timeout"
	CategoryReference          = "reference"
	CategoryRegistration       = "registration"
	CategoryLifecycle          = "lifecycle"
	CategoryPolicy             = "policy"
	CategoryGhostRef           = "GhostRef"
)

// Lock operation names for validation state cache (used with RunInLockWithLogger).
// Centralized so metrics/tracing use consistent names.
const (
	LockOpValidationCacheLoad           = "validation_state_cache_load"
	LockOpValidationCacheSaveCopy       = "validation_state_cache_save_copy"
	LockOpValidationCacheGet            = "validation_state_cache_get"
	LockOpValidationCacheGetMaxAge      = "validation_state_cache_get_max_age"
	LockOpValidationCacheGetAll         = "validation_state_cache_get_all"
	LockOpValidationCacheSet            = "validation_state_cache_set"
	LockOpValidationCacheInvalidate     = "validation_state_cache_invalidate"
	LockOpValidationCacheInvalidateKind = "validation_state_cache_invalidate_by_kind"
	LockOpValidationCacheInvalidateCat  = "validation_state_cache_invalidate_by_category"
	LockOpValidationCacheInvalidatePat  = "validation_state_cache_invalidate_by_pattern"
	LockOpValidationCacheClear          = "validation_state_cache_clear"
	LockOpValidationCacheGetStale       = "validation_state_cache_get_stale"
	LockOpValidationCacheGetByTier      = "validation_state_cache_get_by_tier"
	LockOpValidationCacheCount          = "validation_state_cache_count"
)

// Precondition constraint constants used for validation and bitmask evaluation.
const (
	PrecondProblemStatementAndAcceptance = "problem statement and acceptance considerations defined"
	PrecondPriorityAssigned              = "priority assigned"
	PrecondOwnerIdentified               = "owner identified"
	PrecondOwnerIsSet                    = "owner is set"
	PrecondOwnerRefIsSet                 = "owner_ref is set"
	PrecondPriorityPlanRefIsSet          = "priority_plan_ref is set"
	PrecondActiveMilestoneRefLinked      = "at least one active milestone_ref linked"
	PrecondActiveGoalRefLinked           = "at least one active goal_ref linked"
	PrecondActiveCriteriaRefLinked       = "at least one active criteria_ref linked"
	PrecondMilestoneRefLinked            = "at least one milestone_ref linked"
	PrecondActiveTestCaseRefLinked       = "at least one active test_case_ref linked"
	PrecondMilestoneGoalAlignment        = "milestone_refs must link back to goal_refs"
	PrecondCriteriaGoalAlignment         = "criteria_refs must link back to goal_refs"
	PrecondCommitRefsNotEmpty            = "commit_refs is not empty"
	PrecondCommitHashesNotEmpty          = "commit_hashes is not empty"
	// PrecondCommitRefsGitMutationEvidence fail-closes BLI→complete when agents cite
	// empty refs, merge SHAs on main, or .zqk/process-only CAS renames.
	// TRACK: follow-up in kernel backlog
	PrecondCommitRefsGitMutationEvidence   = "commit_refs have git mutation evidence for this backlog_item"
	PrecondCommitHashesGitMutationEvidence = "commit_hashes have git mutation evidence for this backlog_item"
	// ExplanationGitMutationEvidenceFormat explains the expected git commit message tag format.
	// Args: backlog item id (bare), accepted-ids clause, bracketed tag example.
	// Mirrors pkg/gitevidence.validateOne: non-merge, reachable from branch_name, changes a
	// product path (anything outside .zqk/process/ and .zqk/specs/), message mentions the id;
	// or a mainline pull request merge/squash tied to the item (pkg/gitevidence.Rule).
	ExplanationGitMutationEvidenceFormat = ExplanationGitMutationEvidencePrefix +
		" is a non-merge commit reachable from branch_name, changes at least one file outside .zqk/process/," +
		" and mentions %s in its commit message (recommended subject tag: \"%s <summary>\")," +
		" or is a pull request merge or squash on the default branch's first-parent history whose merged side changes such a file" +
		" and that names the item, merged the item or plan branch_name, closes a GitHub issue recorded on the item," +
		" or is a pull request recorded on the item (\"PR #N\")"
	// ExplanationGitMutationEvidencePrefix is the stable lead-in used to detect an already-enriched message.
	ExplanationGitMutationEvidencePrefix = "ensure at least one cited commit"
	// ExplanationGitMutationEvidencePlanAltFormat names the priority_plan_ref id as an accepted alternative mention.
	ExplanationGitMutationEvidencePlanAltFormat = "%s (or its priority_plan_ref %s)"
	// ExplanationGitMutationEvidenceTagFormat renders the canonical bracketed commit tag.
	ExplanationGitMutationEvidenceTagFormat = "[%s]"
	// ExplanationGitMutationEvidenceRejectedFormat appends the concrete gitevidence rejection reason.
	ExplanationGitMutationEvidenceRejectedFormat = "%s; rejected: %v"
	// ExplanationGitMutationEvidencePlaceholderID is used when the object has no id yet.
	ExplanationGitMutationEvidencePlaceholderID = "BLI-xxx"
	// ExplanationCompletionEvidenceFormMarker leads the explanation for a non-default completion
	// evidence form (validation.backlog_completion_evidence) and marks it as already enriched.
	ExplanationCompletionEvidenceFormMarker = "completion evidence form"
	// ExplanationCompletionEvidenceFormFormat args: form name, form-specific requirement.
	ExplanationCompletionEvidenceFormFormat = ExplanationCompletionEvidenceFormMarker + " %s: %s"
	// ExplanationCommitMessageFormFormat args: accepted-ids clause, bracketed tag example.
	ExplanationCommitMessageFormFormat = "cite a non-merge commit reachable from branch_name, or a merge on the default branch's first-parent history," +
		" that changes at least one file outside .zqk/process/ and whose message mentions %s (recommended subject tag: \"%s <summary>\")"
	// ExplanationPullRequestFormRequirement is the pull_request form requirement.
	ExplanationPullRequestFormRequirement = "cite a pull request merge or squash on the default branch's first-parent history whose merged side changes" +
		" at least one file outside .zqk/process/ and that merged the item or plan branch_name, closes a GitHub issue recorded on the item," +
		" or is a pull request recorded on the item (\"PR #N\"); id mentions in messages are not evidence"
	// ExplanationCriteriaAndQAFormFormat args: truth-sentinel command for the item.
	ExplanationCriteriaAndQAFormFormat = "link at least one criteria_ref, have every non-rejected criteria_ref validated or complete," +
		" and obtain a signed QA success (%s); commit_hashes are not consulted"
	// PrecondBranchRefIsAncestorOfTrunk enforces that a plan cannot complete until its branch_name
	// is an ancestor of trunk.
	PrecondBranchRefIsAncestorOfTrunk  = "branch_ref is an ancestor of trunk"
	PrecondBranchNameIsAncestorOfTrunk = "branch_name is an ancestor of trunk"
	// PrecondMachineCheckableClosureEvidence gates promotion to complete on machine-checkable
	// scheduler job id, bundle log, and re-read green fingerprint in health.jsonl.
	PrecondMachineCheckableClosureEvidence = "machine-checkable evidence with green scheduler fingerprint is verified"
	// PrecondAllLinkedCriteriaValidatedOrComplete gates backlog complete transitions/holds.
	PrecondAllLinkedCriteriaValidatedOrComplete = "all linked criteria_refs are validated or complete"
	// PrecondRequirementCompletionVerified gates requirement active/proposed -> complete transitions
	// so a requirement cannot promote to terminal complete while linked test cases or criteria are
	// unverified (unless a linked milestone is complete).
	PrecondRequirementCompletionVerified = "all linked test_cases are complete and criteria_refs are validated or complete (or linked milestone is complete)"
	// PrecondPriorityPlanRefExecutionFacing gates planned→in_progress: work may only start
	// under a plan that is itself executing. Bound to a row in refStatusRules, and matched as a
	// substring so the lifecycle's "(execution-facing)" suffix still resolves to it.
	PrecondPriorityPlanRefExecutionFacing = "priority_plan_ref target must be in active or in_progress status"
	// PrecondPriorityPlanArchivedWhenSet gates backlog_item transitions to archived:
	// when priority_plan_ref is set, the referenced priority_plan must be archived.
	// Vacuous true when priority_plan_ref is unset.
	PrecondPriorityPlanArchivedWhenSet = "linked priority_plan is archived when priority_plan_ref is set"
	// PrecondReadyBacklogReferencesPlan is child-owned priority_plan membership:
	// ≥1 backlog_item with priority_plan_ref=this plan and status planned (conversational "ready").
	PrecondReadyBacklogReferencesPlan = "at least one planned backlog_item references this plan via priority_plan_ref"
	// PrecondTeamOrPersonaDispatchRefs gates priority_plan shovel-ready / execution-locked
	// transitions so CAP cannot fall back to every persona. TRACK
	PrecondTeamOrPersonaDispatchRefs = "at least one team_configuration_ref or persona_refs"
	// PrecondCRIShovelReady is the MMORCH DoR gate for promote into planned/in_progress.
	// Must be the exact lifecycle precondition string so checkPrecondition cannot no-op.
	// TRACK: CAP dor-gap vs empty-column split.
	PrecondCRIShovelReady = shovelready.Precondition
	// PrecondTDDTestRedPhase requires that all criteria linked to the backlog item are bound to active test cases
	PrecondTDDTestRedPhase = "all linked criteria_refs bound to active test_case_refs (tdd red phase)"
	// PrecondCriteriaLinkedToActiveTestCase requires that a criterion links to an active/ready test case
	PrecondCriteriaLinkedToActiveTestCase = "Must link to an active test_case"
	// PrecondCriteriaLinkedToPassingTestCase requires that an archived criterion has an active passing/complete test case before restoring to complete.
	PrecondCriteriaLinkedToPassingTestCase = "criteria has at least one active passing test_case linked"
	// PrecondAllLinkedBacklogReadyOrLater gates execution lock (→in_progress), including shockwave:
	// every linked backlog_item must be planned+ (ready-or-later). Vacuous true when no BLI dependents.
	PrecondAllLinkedBacklogReadyOrLater = "all linked backlog_items referencing this plan are ready or later"
	// PrecondNoLinkedBacklogInProgressOrComplete enforces active (shovel-ready) constraints:
	PrecondNoLinkedBacklogInProgressOrComplete = "no linked backlog_items referencing this plan are in progress or complete"
	// PrecondLinkedBacklogAllTerminal gates priority_plan status=complete (hold + →complete):
	// at least one linked backlog_item must reference this plan and all linked backlog_items
	// must be terminal. Fail-closed without lookups or when zero linked BLIs exist.
	PrecondLinkedBacklogAllTerminal = "all linked backlog_items referencing this plan are terminal"
	// ExplanationLinkedBacklogEmptyPlan explains why PrecondLinkedBacklogAllTerminal fails on an empty plan.
	ExplanationLinkedBacklogEmptyPlan = "no linked backlog_items reference this plan via priority_plan_ref; add and complete at least one backlog_item or cancel the plan"
	// PrecondWorkflowConstraintsIfSet gates priority_plan seal when workflow_ref is present:
	// the referenced workflow must exist, be kind workflow, and enabled. Vacuous true when unset.
	// Must match the lifecycle YAML token (case-insensitive). TRACK
	PrecondWorkflowConstraintsIfSet = "workflow constraints validated (if workflow_ref is set)"
	// PrecondPriorityPlanValidated is the remaining grooming→active YAML token:
	// inherited title or specialized description, plus workstream_refs or singular workstream_ref.
	// Persona/team and planned-child are separate tokens.
	PrecondPriorityPlanValidated = "priority plan validated"

	// ReasonPriorityPlanWrittenIdentity is returned when a priority plan lacks title or description.
	ReasonPriorityPlanWrittenIdentity = "'title' or 'description' written identity must be specified"

	// ReasonPriorityPlanWorkstreamLane is returned when a priority plan lacks workstream_refs or workstream_ref.
	ReasonPriorityPlanWorkstreamLane = "'workstream_refs' or 'workstream_ref' must be specified"
)

// Precondition sub-string constraints for generic pattern extraction.
const (
	SubprecondLinkBackTo         = "link back to"
	SubprecondLinksBackTo        = "links back to"
	SubprecondBelongsTo          = "belongs to"
	SubprecondActive             = "active"
	SubprecondAtLeast            = "at least"
	SubprecondIsSet              = "is set"
	SubprecondIsNotEmpty         = "is not empty"
	SubprecondOr                 = " or "
	SubprecondActiveMilestoneRef = "active milestone_ref"
	SubprecondActiveGoalRef      = "active goal_ref"
	SubprecondActiveCriteriaRef  = "active criteria_ref"
)
