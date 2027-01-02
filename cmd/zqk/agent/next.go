package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewNextCmd creates the next command for agent tasks
func NewNextCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentNextCommandBuilder()
	cmd.Use = "next [task_id]"
	cmd.Args = cobra.ExactArgs(1)
	cmd.RunE = cli.WithProcessor(runNext)
	return cmd
}

func runNext(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	ctx := proc.OperationContext()
	id := args[0]
	secCtx := proc.SecurityContext()
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	onVF, err := parseOnValidationFailureFlag(cmd)
	if err != nil {
		return err
	}

	// Read the current object to ensure it exists
	task, err := proc.Storage().Read(ctx, secCtx, id)
	if err != nil {
		return errfmt.Newf("failed to read task %s", id).Wrap(err)
	}

	syncLoopCmd := paths.CLIInvocation(fmt.Sprintf("agent sync-loop %s", id))
	if currentStatus := strings.TrimSpace(objects.GetString(task, objects.FieldKeyStatus)); currentStatus == objects.ObjectStatusPendingVerification {
		return cli.WriteOutput(cmd, []byte(fmt.Sprintf(
			"Task %s is already in status: %s (no transition performed). Run '%s' to verify and finish this task.\n",
			id, objects.ObjectStatusPendingVerification, syncLoopCmd,
		)))
	}

	// Force transition to pending_verification (system context overrides r--)
	updates := map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusPendingVerification,
	}

	// Inject a default assignee_persona_ref if missing, so validation passes
	if task[objects.FieldKeyAssigneePersonaRef] == nil || task[objects.FieldKeyAssigneePersonaRef] == "" {
		updates[objects.FieldKeyAssigneePersonaRef] = objects.ConstPersonaOrchestratorAlpha
	}

	title, _ := task[objects.FieldKeyTitle].(string)
	desc, _ := task[objects.FieldKeyDescription].(string)
	workClass := agentprompt.ClassifyWorkClass(title, desc)
	if err := verifyAgentNextEvidence(ctx, proc.ProjectRoot(), id, task, workClass); err != nil {
		return err
	}

	err = proc.Storage().Update(ctx, secCtx, id, updates)
	if err != nil {
		return errfmt.Newf("failed to auto-transition state for %s", id).Wrap(err)
	}

	// Release work claim after worker advances.
	if relErr := releaseTaskAfterNext(proc, id, ""); relErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("agent next release claim failed").
			WithError(relErr).
			String("task_id", id).
			Log()
	}

	// Emit verification_signal to health.jsonl
	emitVerificationSignal(proc.ProjectRoot(), id, task)

	if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(
		"Successfully transitioned task %s to status: pending_verification\nNext step: run '%s' to verify and finish this task.\n",
		id, syncLoopCmd,
	))); err != nil {
		return err
	}

	return registerValidationFailureCallback(ctx, secCtx, cmd, proc, id, onVF)
}

func parseOnValidationFailureFlag(cmd *cobra.Command) (string, error) {
	var onValidationFailure string
	if cmd.Flags().Lookup("on-validation-failure") != nil {
		val, err := cmd.Flags().GetString("on-validation-failure")
		if err != nil {
			return "", err
		}
		onValidationFailure = val
	}
	onVF := strings.TrimSpace(onValidationFailure)
	if onVF == "" {
		onVF = "wake"
	}
	if strings.EqualFold(onVF, "none") || strings.EqualFold(onVF, "off") {
		return "", errfmt.Errorf(
			"agent next requires --on-validation-failure wake (none/off refused; no env override)",
		)
	}
	return onVF, nil
}

func resolveNextTestPattern(id string, task map[string]any) string {
	if tp := objects.GetString(task, "test_pattern"); tp != "" {
		return tp
	}
	if tc := objects.GetString(task, "test_command"); tc != "" {
		return tc
	}
	return fmt.Sprintf("heuristic-task-%s", id)
}

func emitVerificationSignal(projectRoot, id string, task map[string]any) {
	verificationEvent := map[string]any{
		"timestamp":               zqktime.NowRFC3339UTC(),
		objects.FieldKeyEventType: "verification_signal",
		"task_id":                 id,
		"test_pattern":            resolveNextTestPattern(id, task),
		objects.FieldKeyStatus:    objects.ObjectStatusPendingVerification,
		"result":                  objects.ObjectStatusPendingVerification,
	}
	schedulerpkg.AppendTestHealthEvent(projectRoot, id, verificationEvent)
}

func registerValidationFailureCallback(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	cmd *cobra.Command,
	proc *cli.Processor,
	id string,
	onVF string,
) error {
	// Register a callback via a scheduler_job
	jobID := fmt.Sprintf("SCH-%s-cb-%d", id, time.Now().Unix())
	job := map[string]any{
		objects.FieldKeyID:               jobID,
		objects.FieldKeyKind:             objects.KindSchedulerJob,
		objects.FieldKeyStatus:           objects.ObjectStatusPending,
		objects.FieldKeyTitle:            fmt.Sprintf("Wake agent for %s verification failure", id),
		objects.FieldKeyJobType:          "callback_listener",
		objects.FieldKeyTriggerType:      "event",
		objects.FieldKeyCallbackOnStatus: objects.ObjectStatusError, // Wake on error/failure
		objects.FieldKeyMetadata: map[string]any{
			"target_ref": id,
			"action":     onVF,
		},
	}

	// Create the scheduler job outside the membrane if needed
	if err := proc.Storage().Create(ctx, secCtx, job); err != nil {
		return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Warning: failed to register validation failure callback: %v\n", err)))
	}
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Registered wake callback %s for validation failures.\n", jobID)))
}

func verifyAgentNextEvidence(ctx context.Context, projectRoot, taskID string, task map[string]any, workClass agentprompt.WorkClass) error {
	if workClass.IsDocsEval() {
		if _, err := requirePriorityPlanRef(task, taskID); err != nil {
			return err
		}
		desc, _ := task[objects.FieldKeyDescription].(string)
		return verifyDocsEvalNextEvidence(projectRoot, desc)
	}
	if err := requireAtkWorktreeTornDown(projectRoot, taskID); err != nil {
		return err
	}
	priRef, err := requirePriorityPlanRef(task, taskID)
	if err != nil {
		return err
	}
	return requireCommitsMergedToIntegration(ctx, projectRoot, taskID, priRef, task)
}

func requirePriorityPlanRef(task map[string]any, taskID string) (string, error) {
	priRef, ok := task[objects.FieldKeyPriorityPlanRef].(string)
	if !ok || priRef == "" {
		return "", errfmt.Errorf("FAIL-CLOSED: priority_plan_ref is missing on task %s. You must link your work to a priority plan and merge to its integration branch.", taskID)
	}
	return priRef, nil
}

func requireAtkWorktreeTornDown(projectRoot, taskID string) error {
	for _, worktreeDir := range paths.AgentWorktreeLookupDirs(projectRoot, taskID) {
		if _, statErr := fileutil.Stat(worktreeDir); statErr == nil {
			return errfmt.Errorf("FAIL-CLOSED: worktree %s still exists. You must merge your work into the active integration branch (integration/pri-*) and tear down the worktree before calling 'agent next'.", worktreeDir)
		}
	}
	return nil
}

func requireCommitsMergedToIntegration(ctx context.Context, projectRoot, taskID, priRef string, task map[string]any) error {
	commitRefs, _ := task[objects.FieldKeyCommitHashes].([]any)
	if len(commitRefs) == 0 {
		return errfmt.Errorf("FAIL-CLOSED: no commit_hashes found on task %s. You must merge your work into integration/%s and update commit_hashes (e.g. '%s') before calling 'agent next'.", taskID, strings.ToLower(priRef), paths.CLIInvocation(fmt.Sprintf("object update %s --field 'commit_hashes=[\"<hash>\"]'", taskID)))
	}
	integrationBranch := "integration/" + strings.ToLower(priRef)
	for _, cr := range commitRefs {
		crStr, ok := cr.(string)
		if !ok || crStr == "" {
			continue
		}
		// Check both local and remote branches (-a) containing this commit.
		// In squash merges or landed PRs, the commit may be on main, origin/main, or remote integration branches.
		cmd := execwrap.CommandContext(ctx, "git", "branch", "-a", "--contains", crStr)
		cmd.Dir = projectRoot
		out, err := cmd.CombinedOutput()
		outLower := strings.ToLower(string(out))
		isMerged := err == nil && (strings.Contains(outLower, strings.ToLower(integrationBranch)) ||
			strings.Contains(outLower, "main") ||
			strings.Contains(outLower, "master"))
		if !isMerged {
			// Fallback: check git merge-base --is-ancestor with integrationBranch or origin/main
			ancestorCmd := execwrap.CommandContext(ctx, "git", "merge-base", "--is-ancestor", crStr, integrationBranch)
			ancestorCmd.Dir = projectRoot
			if ancestorErr := ancestorCmd.Run(); ancestorErr == nil {
				isMerged = true
			} else {
				ancestorOrigin := execwrap.CommandContext(ctx, "git", "merge-base", "--is-ancestor", crStr, "origin/main")
				ancestorOrigin.Dir = projectRoot
				if ancestorOriginErr := ancestorOrigin.Run(); ancestorOriginErr == nil {
					isMerged = true
				}
			}
		}
		if !isMerged {
			return errfmt.Errorf("FAIL-CLOSED: commit %s is not merged into %s or main. You must merge your work into %s (or main via PR) and update commit_hashes (e.g. '%s') before calling 'agent next'.", crStr, integrationBranch, integrationBranch, paths.CLIInvocation(fmt.Sprintf("object update %s --field 'commit_hashes=[\"<hash>\"]'", taskID)))
		}
	}
	return nil
}

var docsEvalFindingsPathRe = regexp.MustCompile(`[^\s]+/findings/[A-Za-z0-9_.-]+\.jsonl`)

// verifyDocsEvalNextEvidence enforces SUCCESS_GATE-shaped proof for docs/eval ATKs:
// at least one findings JSONL path from the description exists with a real finding_id.
func verifyDocsEvalNextEvidence(projectRoot, description string) error {
	pathsFound := docsEvalFindingsPathRe.FindAllString(description, -1)
	if len(pathsFound) == 0 {
		return errfmt.Errorf("FAIL-CLOSED: docs_eval ATK description has no .../findings/*.jsonl path to verify")
	}
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		root = "."
	}
	var lastErr error
	for _, rel := range pathsFound {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		data, err := fileutil.ReadFile(abs)
		if err != nil {
			lastErr = errfmt.Newf("FAIL-CLOSED: docs_eval evidence missing %s", rel).Wrap(err)
			continue
		}
		n := 0
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.Contains(line, "REPLACE_ME") {
				continue
			}
			var obj map[string]any
			if json.Unmarshal([]byte(line), &obj) != nil {
				continue
			}
			fid, _ := obj["finding_id"].(string)
			if strings.TrimSpace(fid) != "" {
				n++
			}
		}
		if n >= 1 {
			return nil
		}
		lastErr = errfmt.Errorf("FAIL-CLOSED: docs_eval SUCCESS_GATE failed for %s (need >=1 finding_id)", rel)
	}
	if lastErr != nil {
		return lastErr
	}
	return errfmt.Errorf("FAIL-CLOSED: docs_eval SUCCESS_GATE failed")
}
