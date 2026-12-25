package object

import (
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/teleology"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// Constants for resilient draft plane bulk promote batching.
const (
	defaultDraftPromoteBatchSize = 10
	maxBoundedDraftErrors        = 50
)

type draftItemError struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// NewDraftPromoteCmd creates `object draft promote`.
func NewDraftPromoteCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectDraftPromoteCommandBuilder()
	cmd.Flags().Bool("cascade", false, "Cascade promotion to all referenced draft-plane objects")
	cmd.Flags().Bool("family", false, "Alias for --cascade: promote connected draft family in topological order")
	cli.BindAsyncProgress(cmd, runObjectDraftPromote)
	return cmd
}

func runObjectDraftPromote(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		flags, err := parseDraftPlaneCLIFlags(cmd)
		if err != nil {
			return err
		}
		// Help documents: "Default is dry-run; pass --all (or --max with filters) to apply."
		// Auto-enable dry-run when --dry-run was not explicitly set and neither --all nor --max was passed (#1348).
		if !cmd.Flags().Changed("dry-run") && !flags.matchOpts.All && flags.matchOpts.Max <= 0 {
			flags.dryRun = true
		}
		dryRun := flags.dryRun
		if !flags.dryRun {
			if gateErr := storage.RequireDraftPlaneApplyGate(flags.matchOpts, "promote"); gateErr != nil {
				return gateErr
			}
		}
		matched, skipped, inv, matchErr := storage.MatchObjectDraftPlane(proc.ProjectRoot(), flags.matchOpts)
		if matchErr != nil {
			return matchErr
		}

		out := map[string]any{
			"dry_run":               flags.dryRun,
			"matched":               len(matched),
			objects.FieldKeySkipped: len(skipped),
			"draft_root":            storage.ObjectDraftPlaneRoot(proc.ProjectRoot()),
			"inventory_before":      inv,
			"skipped_items":         skipped,
		}

		teleologyRejections := collectDraftTeleologyRejections(proc.ProjectRoot(), matched)
		ids, candidates, teleologyFailed := buildDraftPromoteCandidates(matched, teleologyRejections, dryRun)
		out["candidates"] = candidates
		if len(teleologyFailed) > 0 {
			out["teleological_refusals"] = teleologyFailed
		}

		if dryRun || len(ids) == 0 {
			if len(teleologyFailed) > 0 && !dryRun {
				summaryErr := formatDraftPromoteFailureSummary("draft promote refused by teleological contact inhibition (%d item(s)):\n%s", teleologyFailed, 0)
				return finalizeDraftPromoteFailure(cmd, out, 0, teleologyFailed, summaryErr)
			}
			return cli.FormatOutput(cmd, out)
		}

		// Topologically sort draft plane IDs so dependencies precede dependents across batches.
		sortedIDs, sortErr := sortObjectIDsForMembranePromotion(proc.OperationContext(), proc.SecurityContext(), proc, ids)
		if sortErr == nil && len(sortedIDs) == len(ids) {
			ids = sortedIDs
		}

		promotedIDs, failedItems := executeDraftPromoteBatches(cmd, proc, matched, ids, candidates, teleologyFailed)
		out["candidates"] = candidates
		if len(failedItems) > 0 {
			summaryErr := formatDraftPromoteFailureSummary("draft promote completed with %d failure(s) out of %d item(s):\n%s", failedItems, len(ids))
			return finalizeDraftPromoteFailure(cmd, out, len(promotedIDs), failedItems, summaryErr)
		}
		out["promoted"] = len(promotedIDs)
		out["failed"] = 0
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func collectDraftTeleologyRejections(projectRoot string, matched []storage.ObjectDraftPlaneCandidate) map[string]*teleology.TeleologicalReceipt {
	taxonomy, taxErr := teleology.LoadTaxonomy(projectRoot)
	wave2LogBestEffortErr(taxErr)
	rejections := make(map[string]*teleology.TeleologicalReceipt)
	if taxonomy == nil || !taxonomy.Enabled {
		return rejections
	}
	for _, m := range matched {
		if m.Path == "" {
			continue
		}
		data, err := fileutil.ReadFile(m.Path)
		if err != nil {
			continue
		}
		var obj map[string]any
		if err := yaml.Unmarshal(data, &obj); err != nil {
			continue
		}
		receipt := teleology.EvaluateTeleologicalAlignment(obj, taxonomy)
		if receipt.Status == "TELEOLOGICAL_DRIFT_REFUSED" {
			rejections[m.ID] = receipt
		}
	}
	return rejections
}

func buildDraftPromoteCandidates(
	matched []storage.ObjectDraftPlaneCandidate,
	teleologyRejections map[string]*teleology.TeleologicalReceipt,
	dryRun bool,
) ([]string, []map[string]any, []draftItemError) {
	ids := make([]string, 0, len(matched))
	candidates := make([]map[string]any, 0, len(matched))
	var teleologyFailed []draftItemError
	for _, m := range matched {
		row := map[string]any{
			objects.FieldKeyID: m.ID, objects.FieldKeyKind: m.Kind, objects.FieldKeyStatus: m.Status, objects.FieldKeyPath: m.Path,
		}
		if receipt, isRefused := teleologyRejections[m.ID]; isRefused {
			row["action"] = "refused_teleological_drift"
			row["receipt"] = receipt
			teleologyFailed = append(teleologyFailed, draftItemError{
				ID:    m.ID,
				Error: fmt.Sprintf("%s: %s (boundary: %s)", receipt.Status, receipt.Cause, receipt.Boundary),
			})
		} else {
			ids = append(ids, m.ID)
			if dryRun {
				row["action"] = "would_promote"
			} else {
				row["action"] = "promote_queued"
			}
		}
		candidates = append(candidates, row)
	}
	return ids, candidates, teleologyFailed
}

func formatDraftPromoteFailureSummary(format string, failedItems []draftItemError, totalIDs int) error {
	errList := make([]string, 0, len(failedItems))
	for _, f := range failedItems {
		errList = append(errList, fmt.Sprintf("%s: %s", f.ID, f.Error))
	}
	if totalIDs > 0 {
		return fmt.Errorf(format, len(failedItems), totalIDs, strings.Join(errList, "\n"))
	}
	return fmt.Errorf(format, len(failedItems), strings.Join(errList, "\n"))
}

func finalizeDraftPromoteFailure(cmd *cobra.Command, out map[string]any, promotedCount int, failedItems []draftItemError, summaryErr error) error {
	out["promoted"] = promotedCount
	out["failed"] = len(failedItems)
	out["errors"] = failedItems
	out["promote_error"] = summaryErr.Error()
	wave2LogBestEffortErr(cli.FormatOutput(cmd, out))
	return summaryErr
}

type draftPromoteBatchState struct {
	projectRoot    string
	kindByID       map[string]string
	pathByID       map[string]string
	candidateIndex map[string]int
	candidates     []map[string]any
	promotedIDs    []string
	failedItems    []draftItemError
}

func newDraftPromoteBatchState(
	projectRoot string,
	matched []storage.ObjectDraftPlaneCandidate,
	candidates []map[string]any,
	teleologyFailed []draftItemError,
) *draftPromoteBatchState {
	st := &draftPromoteBatchState{
		projectRoot:    projectRoot,
		kindByID:       make(map[string]string, len(matched)),
		pathByID:       make(map[string]string, len(matched)),
		candidateIndex: make(map[string]int, len(candidates)),
		candidates:     candidates,
	}
	if len(teleologyFailed) > 0 {
		st.failedItems = append(st.failedItems, teleologyFailed...)
	}
	for i, c := range candidates {
		if cid := objects.GetString(c, objects.FieldKeyID); cid != "" {
			st.candidateIndex[cid] = i
		}
	}
	for _, m := range matched {
		st.kindByID[m.ID] = m.Kind
		st.pathByID[m.ID] = m.Path
	}
	return st
}

func (st *draftPromoteBatchState) resolveKind(id string) string {
	if k, ok := st.kindByID[id]; ok && k != "" {
		return k
	}
	return validation.GetIDValidator().InferKindFromID(id)
}

func (st *draftPromoteBatchState) isPromoted(id string) bool {
	kind := st.resolveKind(id)
	return kind != "" && storage.CasBackedObjectID(st.projectRoot, kind, id)
}

func (st *draftPromoteBatchState) markPromotedAndPrune(id string) {
	st.promotedIDs = append(st.promotedIDs, id)
	if idx, ok := st.candidateIndex[id]; ok {
		st.candidates[idx]["action"] = "promoted"
	}
	kind := st.resolveKind(id)
	if kind != "" {
		wave2LogBestEffortErr(storage.DeleteObjectDraftFile(st.projectRoot, kind, id))
	}
	if p, ok := st.pathByID[id]; ok && p != "" {
		if _, err := fileutil.Stat(p); err == nil {
			wave2LogBestEffortErr(fileutil.Remove(p))
			shardDir := filepath.Dir(p)
			wave2LogBestEffortErr(fileutil.Remove(shardDir))
			wave2LogBestEffortErr(fileutil.Remove(filepath.Dir(shardDir)))
		}
	}
}

func (st *draftPromoteBatchState) recordFailure(id string, err error) {
	if idx, ok := st.candidateIndex[id]; ok {
		st.candidates[idx]["action"] = "failed"
		st.candidates[idx]["error"] = err.Error()
	}
	if len(st.failedItems) < maxBoundedDraftErrors {
		st.failedItems = append(st.failedItems, draftItemError{
			ID:    id,
			Error: err.Error(),
		})
	}
}

func executeDraftPromoteBatches(
	cmd *cobra.Command,
	proc *cli.Processor,
	matched []storage.ObjectDraftPlaneCandidate,
	ids []string,
	candidates []map[string]any,
	teleologyFailed []draftItemError,
) ([]string, []draftItemError) {
	batchSize := defaultDraftPromoteBatchSize
	if len(ids) <= batchSize {
		batchSize = len(ids)
	}
	st := newDraftPromoteBatchState(proc.ProjectRoot(), matched, candidates, teleologyFailed)

	for i := 0; i < len(ids); i += batchSize {
		end := i + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[i:end]

		if batchErr := promoteObjectIDs(cmd, proc, batch); batchErr == nil {
			for _, bid := range batch {
				st.markPromotedAndPrune(bid)
			}
			continue
		}

		// If batch failed, inspect each item: already-materialized items are marked promoted
		// and pruned without re-promoting; only remaining items are retried individually.
		for _, singleID := range batch {
			if st.isPromoted(singleID) {
				st.markPromotedAndPrune(singleID)
				continue
			}
			singleErr := promoteObjectIDs(cmd, proc, []string{singleID})
			if singleErr == nil || st.isPromoted(singleID) {
				st.markPromotedAndPrune(singleID)
			} else {
				st.recordFailure(singleID, singleErr)
			}
		}
	}

	return st.promotedIDs, st.failedItems
}
