package pipeline

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

type contextKey string

const lockContextKey contextKey = "branchLock"

// ProvisionObjectBranchOptions holds configuration for ProvisionObjectBranchStage
type ProvisionObjectBranchOptions struct {
	// ObjectReader provides a way to read an object without depending on pkg/storage
	ObjectReader func(ctx context.Context, id string) (map[string]any, error)
	ProjectRoot  string
	// TryLock attempts to acquire a file-based or process-based lock for the payload ID.
	// Returns a release function, a bool indicating if lock was acquired, and an error.
	// Injected by caller to avoid import cycle between pkg/pipeline and pkg/storage.
	TryLock func(ctx context.Context, id string) (release func() error, acquired bool, err error)
}

// ProvisionObjectBranchStage returns a StageFunc that natively provisions git worktrees
// and enforces strict pre-flight branch execution locks based on payload IDs.
func ProvisionObjectBranchStage(opts ProvisionObjectBranchOptions) StageFunc {
	return func(ctx *Context, payload any) (any, error) {
		targetID := extractProvisionTargetID(payload)
		if targetID == "" {
			return nil, fmt.Errorf("ProvisionObjectBranchStage: could not extract target object ID from payload")
		}

		// 1. Try to acquire the execution lock if TryLock is provided
		if opts.TryLock != nil {
			release, acquired, err := opts.TryLock(ctx.Ctx, targetID)
			if err != nil {
				return nil, fmt.Errorf("ProvisionObjectBranchStage: failed to acquire lock: %w", err)
			}
			if !acquired {
				return nil, fmt.Errorf("ProvisionObjectBranchStage: branch execution lock for %s is already held by another process", targetID)
			}
			// Store the release function in the context so it can be called by ReleaseObjectBranchStage
			ctx.Ctx = context.WithValue(ctx.Ctx, lockContextKey, release)
		}

		baseAnchor, err := resolveBaseAnchor(ctx.Ctx, opts.ObjectReader, targetID)
		if err != nil {
			releaseBranchLock(ctx.Ctx)
			return nil, fmt.Errorf("ProvisionObjectBranchStage: failed to resolve base anchor: %w", err)
		}

		branchName, worktreeSlug := formatObjectBranchName(targetID)

		// 2. Fetch latest from origin to ensure we know about remote branches
		fetchCmd := execwrap.CommandContext(ctx.Ctx, "git", "fetch", "origin")
		fetchCmd.Dir = opts.ProjectRoot
		if fetchErr := fetchCmd.Run(); fetchErr != nil {
			logging.LogSwallowedError(fetchErr) // Offline environments may not have a reachable origin
		}

		worktreeDir := filepath.Join(opts.ProjectRoot, "..", fmt.Sprintf("zqk-%s", worktreeSlug))

		// 3. Provision worktree for existing or new branch
		if err := provisionObjectWorktree(ctx.Ctx, opts.ProjectRoot, worktreeDir, branchName, baseAnchor); err != nil {
			releaseBranchLock(ctx.Ctx)
			return nil, err
		}

		if bootstrapErr := paths.BootstrapWorktreeSettings(worktreeDir, opts.ProjectRoot); bootstrapErr != nil {
			logging.LogSwallowedError(bootstrapErr)
		}

		return payload, nil
	}
}

func extractProvisionTargetID(payload any) string {
	switch p := payload.(type) {
	case *Envelope:
		if strID, ok := p.Payload.(string); ok {
			return strID
		}
		if mapPayload, ok := p.Payload.(map[string]any); ok {
			return objects.GetString(mapPayload, objects.FieldKeyID)
		}
	case map[string]any:
		return objects.GetString(p, objects.FieldKeyID)
	case string:
		return p
	}
	return ""
}

func formatObjectBranchName(targetID string) (branchName, worktreeSlug string) {
	lowerID := strings.ToLower(targetID)
	if strings.HasPrefix(lowerID, "tsk-") || strings.HasPrefix(lowerID, "bli-") || strings.HasPrefix(lowerID, "hot-") {
		prefix := strings.Split(lowerID, "-")[0]
		return fmt.Sprintf("%s/%s", prefix, lowerID), lowerID
	}
	return fmt.Sprintf("task/tsk-%s", lowerID), "tsk-" + lowerID
}

func branchExistsInRepo(ctx context.Context, projectRoot, branchName string) bool {
	for _, ref := range []string{"refs/heads/" + branchName, "refs/remotes/origin/" + branchName} {
		checkCmd := execwrap.CommandContext(ctx, "git", "show-ref", "--verify", "--quiet", ref)
		checkCmd.Dir = projectRoot
		if err := checkCmd.Run(); err == nil {
			return true
		}
	}
	return false
}

func provisionObjectWorktree(ctx context.Context, projectRoot, worktreeDir, branchName, baseAnchor string) error {
	var cmd *exec.Cmd
	if branchExistsInRepo(ctx, projectRoot, branchName) {
		cmd = execwrap.CommandContext(ctx, "git", "worktree", "add", worktreeDir, branchName)
	} else {
		cmd = execwrap.CommandContext(ctx, "git", "worktree", "add", worktreeDir, "-b", branchName, baseAnchor)
	}
	cmd.Dir = projectRoot
	if output, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(output), "already exists") {
		return fmt.Errorf("ProvisionObjectBranchStage: failed to provision worktree %s (branch %s, anchor %s): %s, %v", worktreeDir, branchName, baseAnchor, string(output), err)
	}
	return nil
}

func releaseBranchLock(ctx context.Context) {
	lockVal := ctx.Value(lockContextKey)
	if lockVal == nil {
		return
	}
	release, ok := lockVal.(func() error)
	if !ok {
		return
	}
	if releaseErr := release(); releaseErr != nil {
		logging.LogSwallowedError(releaseErr)
	}
}

// ReleaseObjectBranchStage returns a StageFunc that releases the branch execution lock stored in the context
func ReleaseObjectBranchStage() StageFunc {
	return func(ctx *Context, payload any) (any, error) {
		releaseBranchLock(ctx.Ctx)
		return payload, nil
	}
}

func resolveBaseAnchor(ctx context.Context, reader func(context.Context, string) (map[string]any, error), currentID string) (string, error) {
	if reader == nil {
		return "main", nil
	}
	visited := make(map[string]bool)

	for currentID != "" {
		if visited[currentID] {
			break
		}
		visited[currentID] = true

		obj, err := reader(ctx, currentID)
		if err != nil {
			return "", err
		}

		kind := objects.GetString(obj, objects.FieldKeyKind)

		if kind == "hotfix" {
			return "main", nil
		}

		if kind == "priority_plan" {
			status := objects.GetString(obj, objects.FieldKeyStatus)
			isTerminal, termErr := objects.GetGlobalLifecycleLoader().IsTerminalStatusForKind("priority_plan", status)
			if termErr != nil {
				logging.LogSwallowedError(termErr)
			}
			if isTerminal {
				return "main", nil
			}
			return fmt.Sprintf("integration/%s", strings.ToLower(currentID)), nil
		}

		if priorityPlanRef := objects.GetString(obj, objects.FieldKeyPriorityPlanRef); priorityPlanRef != "" {
			currentID = priorityPlanRef
			continue
		}
		if workstreamRef := objects.GetString(obj, objects.FieldKeyWorkstreamRef); workstreamRef != "" {
			currentID = workstreamRef
			continue
		}
		if backlogItemRef := objects.GetString(obj, objects.FieldKeyBacklogItemRef); backlogItemRef != "" {
			currentID = backlogItemRef
			continue
		}

		return "main", nil
	}

	return "main", nil
}
