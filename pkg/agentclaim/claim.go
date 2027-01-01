package agentclaim

import (
	"context"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Result is the outcome of a claim or release attempt.
type Result struct {
	Claimed   bool
	Released  bool
	ClaimedBy string
	ClaimedAt string
	Reason    string
}

// ClaimOptions holds extra data that can be associated with a claim.
type ClaimOptions struct {
	ForRef               string
	CVSRef               string
	ExitWhenCVSCompleted bool
	HourglassOn          bool

	// ProjectRoot enables the cadence check-in timer. Empty leaves the claim untimed,
	// which is the pre-existing behavior for callers that have no root to hand in.
	ProjectRoot string

	// CheckinCadence overrides DefaultCheckinCadence for this claim.
	CheckinCadence time.Duration

	// EstimatedEffort sets or overrides estimated effort on the claimed task.
	EstimatedEffort string
}

func readOccupiableTask(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID string) (map[string]any, string, Result, error) {
	if sp == nil {
		return nil, "", Result{}, errfmt.Errorf("storage unavailable")
	}
	task, err := sp.Read(ctx, sec, taskID)
	if err != nil {
		return nil, "", Result{}, errfmt.Newf("read task %s", taskID).Wrap(err)
	}
	kind, _ := task[objects.FieldKeyKind].(string)
	if kind == "" {
		kind = validation.GetIDValidator().InferKindFromID(taskID)
	}
	hasTrait, err := objects.KindHasTrait(kind, objects.TraitOccupiable)
	if err != nil {
		return nil, "", Result{Reason: "not_occupiable"}, errfmt.Newf("check occupiable trait for %s (%s)", taskID, kind).Wrap(err)
	}
	if !hasTrait {
		return nil, "", Result{Reason: "not_occupiable"}, errfmt.Errorf("%s (kind %s) is not occupiable", taskID, kind)
	}
	return task, kind, Result{}, nil
}

// TryClaim sets claimed_by/claimed_at when the task is free or already held by claimant.
// Contended claims (different claimed_by) fail closed.
//
// Occupancy is not a sidecar of the lifecycle: agent_task_lifecycle.yaml says proposed is
// preliminary realign ("not yet approved for dispatch") and approved → in_progress is
// "Begin work on task". Claim must refuse origin/preliminary and hop shovel-ready to
// execution_locked.
func buildClaimUpdates(task map[string]any, status, claimant, now string, opts []ClaimOptions) map[string]any {
	updates := map[string]any{
		objects.FieldKeyClaimedBy: claimant,
		objects.FieldKeyClaimedAt: now,
	}
	if status == objects.ObjectStatusApproved {
		updates[objects.FieldKeyStatus] = objects.ObjectStatusInProgress
	}
	currentEffort := strings.TrimSpace(objects.StringField(task, objects.FieldKeyEstimatedEffort))
	if currentEffort == "" {
		effortVal := "2h"
		if len(opts) > 0 && opts[0].EstimatedEffort != "" {
			effortVal = opts[0].EstimatedEffort
		}
		updates[objects.FieldKeyEstimatedEffort] = effortVal
	} else if len(opts) > 0 && opts[0].EstimatedEffort != "" {
		updates[objects.FieldKeyEstimatedEffort] = opts[0].EstimatedEffort
	}
	if len(opts) > 0 {
		opt := opts[0]
		if opt.ForRef != "" {
			updates["for_ref"] = opt.ForRef
			if filtered, changed := removeRefFromList(task[objects.FieldKeyRelatedObjectRefs], opt.ForRef); changed {
				updates[objects.FieldKeyRelatedObjectRefs] = filtered
			}
		}
		if opt.CVSRef != "" {
			updates["cvs_ref"] = opt.CVSRef
		}
		if opt.ExitWhenCVSCompleted {
			updates["exit_when_cvs_completed"] = opt.ExitWhenCVSCompleted
		}
		if opt.HourglassOn {
			updates["hourglass_on"] = opt.HourglassOn
		}
	}
	return updates
}

func removeRefFromList(raw any, target string) ([]string, bool) {
	target = strings.TrimSpace(target)
	if target == "" || raw == nil {
		return nil, false
	}
	var items []string
	switch v := raw.(type) {
	case []string:
		items = v
	case []any:
		items = make([]string, 0, len(v))
		for _, el := range v {
			if s, ok := el.(string); ok {
				items = append(items, s)
			}
		}
	default:
		return nil, false
	}
	filtered := make([]string, 0, len(items))
	changed := false
	for _, s := range items {
		if strings.TrimSpace(s) == target {
			changed = true
			continue
		}
		filtered = append(filtered, s)
	}
	return filtered, changed
}

func TryClaim(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string, opts ...ClaimOptions) (Result, error) {
	claimant = strings.TrimSpace(claimant)
	if claimant == "" {
		return Result{Reason: "empty_claimant"}, errfmt.Errorf("claimed_by claimant is required")
	}
	var out Result
	err := withClaimLock(ctx, sp, taskID, explicitClaimRoot(opts), func() error {
		res, claimErr := tryClaimLocked(ctx, sp, sec, taskID, claimant, opts...)
		out = res
		return claimErr
	})
	return out, err
}

func tryClaimLocked(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string, opts ...ClaimOptions) (Result, error) {
	task, kind, res, err := readOccupiableTask(ctx, sp, sec, taskID)
	if err != nil {
		return res, err
	}

	status := strings.TrimSpace(objects.StringField(task, objects.FieldKeyStatus))
	checker := objects.GetGlobalStatusChecker()
	if status != "" && checker.IsPreliminary(kind, status) {
		return Result{Reason: "not_dispatched", ClaimedBy: objects.StringField(task, objects.FieldKeyClaimedBy)},
			errfmt.Errorf("task %s is %s (preliminary realign); approve for dispatch before claim", taskID, status)
	}
	if status != "" && checker.IsTerminal(kind, status) {
		return Result{Reason: "task_terminal"},
			errfmt.Errorf("task %s is terminal (%s); cannot claim", taskID, status)
	}
	if err := refuseClaimIfParentBacklogTerminal(ctx, sp, sec, task, taskID); err != nil {
		return Result{Reason: "parent_terminal"}, err
	}
	if err := refuseClaimIfPlanHalted(ctx, sp, sec, task, taskID); err != nil {
		return Result{Reason: "plan_halted"}, err
	}

	holder := strings.TrimSpace(objects.StringField(task, objects.FieldKeyClaimedBy))
	if holder != "" && !strings.EqualFold(holder, claimant) {
		return alreadyClaimedResult(taskID, holder, objects.StringField(task, objects.FieldKeyClaimedAt))
	}
	now := time.Now().UTC().Format(time.RFC3339)
	updates := buildClaimUpdates(task, status, claimant, now, opts)
	attachClaimCAS(task, updates)

	kindName, _ := task[objects.FieldKeyKind].(string)

	if holder != "" && strings.EqualFold(holder, claimant) {
		// Idempotent re-claim: refresh timestamp and any extra fields.
		if err := sp.Update(ctx, sec, taskID, updates); err != nil {
			logging.LogSwallowedError(err)
		}
		stampClaimProvenance(ctx, sp, sec, task, opts)
		armCheckin(opts, taskID, claimant, kindName)
		return Result{Claimed: true, ClaimedBy: claimant, ClaimedAt: now, Reason: "already_held"}, nil
	}

	if len(opts) > 0 && opts[0].ProjectRoot != "" {
		if err := enforceTrunkTipFreshness(ctx, opts[0].ProjectRoot); err != nil {
			return Result{Reason: "stale_branch"}, err
		}
		branchRef, err := gitOutput(opts[0].ProjectRoot, "rev-parse", "--abbrev-ref", "HEAD")
		if err == nil && branchRef != "" {
			updates[objects.FieldKeyBranchName] = strings.TrimSpace(branchRef)
		}
	}

	if err := sp.Update(ctx, sec, taskID, updates); err != nil {
		return claimUpdateConflict(ctx, sp, sec, taskID, claimant, err)
	}
	if lost, verifyErr := verifyClaimWinner(ctx, sp, sec, taskID, claimant); verifyErr != nil {
		return lost, verifyErr
	}
	stampClaimProvenance(ctx, sp, sec, task, opts)
	armCheckin(opts, taskID, claimant, kindName)
	return Result{Claimed: true, ClaimedBy: claimant, ClaimedAt: now, Reason: "claimed"}, nil
}

func attachClaimCAS(task, updates map[string]any) {
	if updatedAt := strings.TrimSpace(objects.StringField(task, objects.FieldKeyUpdatedAt)); updatedAt != "" {
		updates[storage.FieldKeyExpectedUpdatedAt] = updatedAt
	}
}

func alreadyClaimedResult(taskID, holder, claimedAt string) (Result, error) {
	return Result{
		Claimed:   false,
		ClaimedBy: holder,
		ClaimedAt: claimedAt,
		Reason:    "already_claimed",
	}, errfmt.Errorf("task %s already claimed by %s", taskID, holder)
}

func claimUpdateConflict(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string, updateErr error) (Result, error) {
	after, readErr := sp.Read(ctx, sec, taskID)
	if readErr != nil {
		return Result{}, errfmt.Newf("claim update %s", taskID).Wrap(updateErr)
	}
	holder := strings.TrimSpace(objects.StringField(after, objects.FieldKeyClaimedBy))
	if holder != "" && !strings.EqualFold(holder, claimant) {
		return alreadyClaimedResult(taskID, holder, objects.StringField(after, objects.FieldKeyClaimedAt))
	}
	return Result{}, errfmt.Newf("claim update %s", taskID).Wrap(updateErr)
}

func verifyClaimWinner(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string) (Result, error) {
	after, err := sp.Read(ctx, sec, taskID)
	if err != nil {
		return Result{}, errfmt.Newf("re-read claimed task %s", taskID).Wrap(err)
	}
	got := strings.TrimSpace(objects.StringField(after, objects.FieldKeyClaimedBy))
	if got == "" || !strings.EqualFold(got, claimant) {
		if got == "" {
			return Result{Reason: "already_claimed"}, errfmt.Errorf("task %s already claimed by another worker", taskID)
		}
		return alreadyClaimedResult(taskID, got, objects.StringField(after, objects.FieldKeyClaimedAt))
	}
	return Result{}, nil
}

func refuseClaimIfParentBacklogTerminal(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, task map[string]any, taskID string) error {
	parentID := strings.TrimSpace(objects.StringField(task, objects.FieldKeyBacklogItemRef))
	if parentID == "" {
		return nil
	}
	parent, err := sp.Read(ctx, sec, parentID)
	if err != nil || parent == nil {
		return errfmt.Errorf("task %s parent backlog_item %s is unreadable; refuse claim", taskID, parentID)
	}
	st := strings.TrimSpace(objects.StringField(parent, objects.FieldKeyStatus))
	if objects.GetGlobalStatusChecker().Role(objects.KindBacklogItem, st) == objects.LifecycleRoleTerminal {
		return errfmt.Errorf("task %s parent %s is terminal (%s); cannot claim", taskID, parentID, st)
	}
	return nil
}

func refuseClaimIfPlanHalted(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, task map[string]any, taskID string) error {
	planIDs := make([]string, 0, 2)
	if directPlanID := strings.TrimSpace(objects.StringField(task, objects.FieldKeyPriorityPlanRef)); directPlanID != "" {
		planIDs = append(planIDs, directPlanID)
	}
	if backlogID := strings.TrimSpace(objects.StringField(task, objects.FieldKeyBacklogItemRef)); backlogID != "" {
		if backlog, err := sp.Read(ctx, sec, backlogID); err == nil && backlog != nil {
			if backlogPlanID := strings.TrimSpace(objects.StringField(backlog, objects.FieldKeyPriorityPlanRef)); backlogPlanID != "" && backlogPlanID != objects.StringField(task, objects.FieldKeyPriorityPlanRef) {
				planIDs = append(planIDs, backlogPlanID)
			}
		}
	}
	checker := objects.GetGlobalStatusChecker()
	for _, planID := range planIDs {
		plan, err := sp.Read(ctx, sec, planID)
		if err != nil || plan == nil {
			continue
		}
		planStatus := strings.TrimSpace(objects.StringField(plan, objects.FieldKeyStatus))
		if checker.Role(objects.KindPriorityPlan, planStatus) == objects.LifecycleRoleHalted ||
			strings.EqualFold(planStatus, objects.ObjectStatusPaused) ||
			strings.EqualFold(planStatus, objects.ObjectStatusBlocked) {
			return errfmt.Errorf("task %s parent priority_plan %s is %s; cannot claim", taskID, planID, planStatus)
		}
	}
	return nil
}

const shortGitSHALen = 12

func shortGitSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > shortGitSHALen {
		return s[:shortGitSHALen]
	}
	return s
}

func enforceTrunkTipFreshness(ctx context.Context, projectRoot string) error {
	if zqkenv.TestBypassGitevidence().Get() == "1" {
		return nil
	}
	trunk, err := resolveTrunkRef(projectRoot)
	if err != nil {
		return err
	}
	headBranch := "HEAD"
	if out, brErr := gitOutput(projectRoot, "rev-parse", "--abbrev-ref", "HEAD"); brErr == nil {
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			headBranch = trimmed
		}
	}

	trunkRevOut, err := gitOutput(projectRoot, "rev-parse", trunk)
	if err != nil {
		return errfmt.Newf("git rev-parse %s failed in %s: fail-closed gate", trunk, projectRoot).Wrap(err)
	}
	headRevOut, err := gitOutput(projectRoot, "rev-parse", "HEAD")
	if err != nil {
		return errfmt.Newf("git rev-parse HEAD failed in %s: fail-closed gate", projectRoot).Wrap(err)
	}
	mergeBaseOut, err := gitOutput(projectRoot, "merge-base", "HEAD", trunk)
	if err != nil {
		return errfmt.Newf(
			"git merge-base HEAD (%s @ %s) %s (%s) failed in %s: branch has no shared history with trunk; branch from %s or run 'git merge %s' (fail-closed gate)",
			headBranch, shortGitSHA(headRevOut), trunk, shortGitSHA(trunkRevOut), projectRoot, trunk, trunk,
		).Wrap(err)
	}

	mergeBase := strings.TrimSpace(mergeBaseOut)
	trunkRev := strings.TrimSpace(trunkRevOut)
	headRev := strings.TrimSpace(headRevOut)

	if mergeBase != trunkRev && mergeBase != headRev {
		return errfmt.Errorf(
			"claim requires branching from current trunk tip (%s); HEAD (%s @ %s) and %s (%s) diverged at merge-base %s in %s; run 'git merge %s'",
			trunk, headBranch, shortGitSHA(headRev), trunk, shortGitSHA(trunkRev), shortGitSHA(mergeBase), projectRoot, trunk,
		)
	}
	return nil
}

// resolveTrunkRef finds the repository trunk ref (GH #3503, #3560). Local main is preferred so
// repos that already work keep their behavior; master, origin/HEAD, origin/main, origin/master and
// init.defaultBranch are then tried. Unborn repos (no commits yet) and missing trunk refs produce
// explicit, actionable fail-closed diagnostics naming the inspected refs.
func resolveTrunkRef(projectRoot string) (string, error) {
	candidates := []string{"main", "master"}
	if out, err := gitOutput(projectRoot, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(out); ref != "" {
			candidates = append(candidates, ref)
		}
	}
	candidates = append(candidates, "origin/main", "origin/master")
	if out, err := gitOutput(projectRoot, "config", "--get", "init.defaultBranch"); err == nil {
		if name := strings.TrimSpace(out); name != "" {
			candidates = append(candidates, name, "origin/"+name)
		}
	}
	for _, ref := range candidates {
		if _, err := gitOutput(projectRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	// Distinguish a freshly initialized repository with zero commits (unborn HEAD) from a
	// repository whose trunk uses an unrecognized branch name (GH #3560).
	if _, headErr := gitOutput(projectRoot, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); headErr != nil {
		if unborn, symErr := gitOutput(projectRoot, "symbolic-ref", "--quiet", "--short", "HEAD"); symErr == nil && strings.TrimSpace(unborn) != "" {
			return "", errfmt.Errorf(
				"repository at %s has no commits yet (unborn branch %q; checked trunk refs: %s); create an initial commit before claiming (fail-closed gate)",
				projectRoot, strings.TrimSpace(unborn), strings.Join(candidates, ", "),
			)
		}
	}
	return "", errfmt.Errorf(
		"could not find a trunk branch in %s (looked for %s); create or check out a trunk branch or set init.defaultBranch (fail-closed gate)",
		projectRoot, strings.Join(candidates, ", "),
	)
}

// armCheckin opens the cadence window for a successful claim.
//
// A timer failure must not fail the claim: the claim is already recorded in the kernel,
// and refusing it here would leave the task owned but reported unclaimed. The cost of a
// missing timer is a claim nobody watches, which is the pre-existing state.
func armCheckin(opts []ClaimOptions, taskID, claimant, kind string) {
	if len(opts) == 0 || opts[0].ProjectRoot == "" {
		return
	}
	if err := ArmCheckin(opts[0].ProjectRoot, taskID, claimant, kind, opts[0].CheckinCadence); err != nil {
		logging.LogSwallowedError(err)
	}
}

// Release clears claimed_by/claimed_at when held by claimant (or force).
//
// projectRoot is variadic so existing callers compile unchanged; when supplied, the
// cadence check-in timer is removed with the claim. A timer outliving its claim would
// wake the orchestrator about a task nobody holds.
// TRACK: follow-up in kernel backlog
func Release(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string, force bool, projectRoot ...string) (Result, error) {
	defer func() {
		if len(projectRoot) > 0 && projectRoot[0] != "" {
			if cErr := ClearCheckin(projectRoot[0], taskID); cErr != nil {
				logging.LogSwallowedError(cErr)
			}
		}
	}()
	var out Result
	err := withClaimLock(ctx, sp, taskID, explicitReleaseRoot(projectRoot), func() error {
		res, relErr := releaseLocked(ctx, sp, sec, taskID, claimant, force)
		out = res
		return relErr
	})
	return out, err
}

func releaseLocked(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext, taskID, claimant string, force bool) (Result, error) {
	task, _, res, err := readOccupiableTask(ctx, sp, sec, taskID)
	if err != nil {
		return res, err
	}
	holder := strings.TrimSpace(objects.StringField(task, objects.FieldKeyClaimedBy))
	if holder == "" {
		return Result{Released: true, Reason: "not_claimed"}, nil
	}
	claimant = strings.TrimSpace(claimant)
	if !force && claimant != "" && !strings.EqualFold(holder, claimant) {
		return Result{ClaimedBy: holder, Reason: "held_by_other"},
			errfmt.Errorf("task %s claimed by %s; cannot release as %s", taskID, holder, claimant)
	}
	updates := map[string]any{
		objects.FieldKeyClaimedBy: storage.FieldUnset,
		objects.FieldKeyClaimedAt: storage.FieldUnset,
	}
	if err := sp.Update(ctx, sec, taskID, updates); err != nil {
		return Result{}, errfmt.Newf("release update %s", taskID).Wrap(err)
	}
	return Result{Released: true, Reason: "released"}, nil
}
