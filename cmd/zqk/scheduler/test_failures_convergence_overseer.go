package scheduler

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/convergerollup"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

const (
	overseerSkipReasonNoActiveCoordinator = "no active coordinator session"
	overseerSkipMessage                   = "skipped: no active coordinator session"
	overseerRoleCoordinator               = "coordinator"
)

func runTestFailuresConvergenceOverseerFromCmd(cmd *cobra.Command, args []string) error {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return errfmt.Errorf("failed to get context")
	}
	return runTestFailuresConvergenceOverseer(ctx, cmd)
}

func runTestFailuresConvergenceRecordOverseerRunFromCmd(cmd *cobra.Command, args []string) error {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return errfmt.Errorf("failed to get context")
	}
	return runTestFailuresConvergenceRecordOverseerRun(ctx, cmd, args)
}

func resolveOverseerRootAndCoord(cliCtx *cli.Context, cmd *cobra.Command) (string, string, error) {
	projectRoot := resolveOverseerProjectRoot(cliCtx)
	if projectRoot == emptyValue {
		return "", "", errfmt.Errorf("project root not found")
	}
	var flags optionalFlagBag
	coord := flags.StringTrimmed(cmd, "coordinator-session-id")
	if err := flags.Err(); err != nil {
		return "", "", err
	}
	return projectRoot, coord, nil
}

func runTestFailuresConvergenceRecordOverseerRun(cliCtx *cli.Context, cmd *cobra.Command, args []string) error {
	projectRoot, coord, err := resolveOverseerRootAndCoord(cliCtx, cmd)
	if err != nil {
		return err
	}
	if coord == emptyValue && len(args) > 0 {
		coord = strings.TrimSpace(args[0])
	}
	if coord == emptyValue {
		resolved, err := resolveActiveCoordinatorSessionID(cmd)
		if err != nil {
			return err
		}
		if resolved == emptyValue {
			return emitOverseerSkipped(cmd)
		}
		coord = resolved
	}
	return runTestFailuresConvergenceOverseerWithCoord(cmd, projectRoot, coord)
}

func resolveOverseerProjectRoot(cliCtx *cli.Context) string {
	projectRoot := cliCtx.ProjectRoot
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	return projectRoot
}

func resolveActiveCoordinatorSessionID(cmd *cobra.Command) (string, error) {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return emptyValue, err
	}
	res, err := proc.Storage().List(
		proc.OperationContext(),
		proc.SecurityContext(),
		proc.StorageContext(),
		storagepkg.ListFilter{Kind: objects.KindConvergenceSession},
	)
	if err != nil {
		return emptyValue, errfmt.Newf("list convergence_session").Wrap(err)
	}
	if res == nil {
		return emptyValue, nil
	}
	return selectActiveCoordinatorSessionID(res.Objects), nil
}

func selectActiveCoordinatorSessionID(sessions []map[string]any) string {
	type candidate struct {
		id              string
		explicitCoord   bool
		hasChildCVSRefs bool
	}
	var candidates []candidate
	for _, obj := range sessions {
		if obj == nil {
			continue
		}
		status, _ := obj[objects.FieldKeyStatus].(string)
		if !isActiveConvergenceSessionStatus(status) {
			continue
		}
		id, _ := obj[objects.FieldKeyID].(string)
		id = strings.TrimSpace(id)
		if id == emptyValue {
			continue
		}
		candidates = append(candidates, candidate{
			id:              id,
			explicitCoord:   hasCoordinatorRole(obj),
			hasChildCVSRefs: hasChildCVSRefs(obj),
		})
	}
	if len(candidates) == 0 {
		return emptyValue
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].explicitCoord != candidates[j].explicitCoord {
			return candidates[i].explicitCoord
		}
		if candidates[i].hasChildCVSRefs != candidates[j].hasChildCVSRefs {
			return candidates[i].hasChildCVSRefs
		}
		return candidates[i].id < candidates[j].id
	})
	return candidates[0].id
}

func isActiveConvergenceSessionStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active", "in_progress":
		return true
	default:
		return false
	}
}

func hasCoordinatorRole(obj map[string]any) bool {
	for _, key := range []string{"role", "session_role", objects.FieldKeyFlowVariant} {
		if strings.EqualFold(strings.TrimSpace(objects.GetString(obj, key)), overseerRoleCoordinator) {
			return true
		}
	}
	return false
}

func hasChildCVSRefs(obj map[string]any) bool {
	for _, ref := range convergerollup.RelatedObjectRefsFromMap(obj) {
		if strings.HasPrefix(strings.TrimSpace(ref), "CVS-") {
			return true
		}
	}
	return false
}

func emitOverseerSkipped(cmd *cobra.Command) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, map[string]any{
			"status":  "skipped",
			"reason":  overseerSkipReasonNoActiveCoordinator,
			"message": overseerSkipMessage,
		})
	default:
		return cli.WriteOutput(cmd, []byte(overseerSkipMessage+"\n"))
	}
}

func runTestFailuresConvergenceOverseer(cliCtx *cli.Context, cmd *cobra.Command) error {
	projectRoot, coord, err := resolveOverseerRootAndCoord(cliCtx, cmd)
	if err != nil {
		return err
	}
	if coord == emptyValue {
		return errfmt.Errorf("--coordinator-session-id is required")
	}
	return runTestFailuresConvergenceOverseerWithCoord(cmd, projectRoot, coord)
}

func runTestFailuresConvergenceOverseerWithCoord(cmd *cobra.Command, projectRoot, coord string) error {
	var flags optionalFlagBag
	limit := flags.IntOrDefault(cmd, "limit", 500)
	skipRollupGates := flags.Bool(cmd, "skip-rollup-gates")
	if err := flags.Err(); err != nil {
		return err
	}

	lines, err := readTestBundleHealthTailForCLI(cmd, projectRoot, limit)
	if err != nil {
		if errors.Is(err, errTestBundleHealthFileHandled) {
			lines = nil
		} else {
			return err
		}
	}
	snap := schedpkg.BuildTestBundleConvergenceSnapshot(projectRoot, lines)
	rollupCore, err := buildRollupStatusCore(cmd, projectRoot, false, coord, snap, skipRollupGates)
	if err != nil {
		return err
	}
	tree, err := collectCVSTreeForOverseer(cmd, coord, convergerollup.DefaultOverseerCVSTreeMaxDepth)
	if err != nil {
		return errfmt.Newf("cvs tree").Wrap(err)
	}

	var cyclePath []string
	proc, perr := cli.NewProcessor(cmd)
	if perr == nil {
		opCtx := proc.OperationContext()
		sec := proc.SecurityContext()
		refsFor := func(id string) ([]string, error) {
			obj, rerr := proc.Storage().Read(opCtx, sec, id)
			if rerr != nil {
				return nil, rerr
			}
			return cvsIDsFromRelatedObjectRefs(obj[objects.FieldKeyRelatedObjectRefs]), nil
		}
		if c, ok := convergerollup.DetectCVSRefCycle(coord, refsFor, convergerollup.MaxRelatedCVSHopDepth); ok {
			cyclePath = c
		}
	}

	arbitrated := convergerollup.BuildArbitratedParentMessage(rollupCore, tree, coord)
	out := map[string]any{
		"coordinator_session_id":          coord,
		"cvs_tree":                        tree,
		"rollup_status_core":              rollupCore,
		"arbitrated_next_action_markdown": arbitrated,
		"related_object_refs_cycle":       nil,
		"max_tree_depth":                  convergerollup.DefaultOverseerCVSTreeMaxDepth,
		"evaluation_note":                 "Tree is BFS deduplicated by CVS id.",
	}
	if len(cyclePath) > 0 {
		out["related_object_refs_cycle"] = cyclePath
	}

	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, out)
	default:
		var sb strings.Builder
		sb.WriteString("Convergence overseer (coordinator-scoped)\n\n")
		fmt.Fprintf(&sb, "Coordinator: %s\n", coord)
		if rs, ok := rollupCore["rollup_status"].(string); ok {
			fmt.Fprintf(&sb, "rollup_status: %s\n", rs)
		}
		if r, ok := rollupCore["ready_for_parent_completion"].(bool); ok {
			fmt.Fprintf(&sb, "ready_for_parent_completion: %v\n", r)
		}
		fmt.Fprintf(&sb, "CVS tree nodes: %d (max depth %d)\n", len(tree), convergerollup.DefaultOverseerCVSTreeMaxDepth)
		if len(cyclePath) > 0 {
			fmt.Fprintf(&sb, "related_object_refs_cycle: %s\n", strings.Join(cyclePath, " -> "))
		}
		sb.WriteString("\n")
		sb.WriteString(arbitrated)
		sb.WriteString("\n")
		return cli.WriteOutput(cmd, []byte(sb.String()))
	}
}
