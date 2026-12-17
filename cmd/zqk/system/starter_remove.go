package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tpm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const (
	defaultStarterRemoveReason = "Starter onboarding spine removed cleanly via zqk system starter-remove"
	starterRemoveReasonMinRune = 30
)

// StarterUnlinkPlan describes reference fields stripped from a non-starter object.
type StarterUnlinkPlan struct {
	ID     string   `json:"id" yaml:"id"`
	Kind   string   `json:"kind" yaml:"kind"`
	Fields []string `json:"fields" yaml:"fields"`
}

// StarterRemoveReport summarizes a dry-run or executed atomic starter-spine removal.
type StarterRemoveReport struct {
	DryRun            bool                `json:"dry_run" yaml:"dry_run"`
	StarterFoundCount int                 `json:"starter_found_count" yaml:"starter_found_count"`
	RemovedCount      int                 `json:"removed_count" yaml:"removed_count"`
	UnlinkedCount     int                 `json:"unlinked_count" yaml:"unlinked_count"`
	Removed           []string            `json:"removed" yaml:"removed"`
	Unlinked          []StarterUnlinkPlan `json:"unlinked" yaml:"unlinked"`
	Message           string              `json:"message" yaml:"message"`
}

type starterUnlinkMutation struct {
	plan    StarterUnlinkPlan
	updates map[string]any
}

// NewStarterRemoveCmd constructs `zqk system starter-remove`.
func NewStarterRemoveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemStarterRemoveCommandBuilder()
	cli.BindAsyncProgress(cmd, runStarterRemove)
	return cmd
}

func runStarterRemove(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		projectRoot := proc.ProjectRoot()
		if strings.TrimSpace(projectRoot) == emptyValue {
			return errfmt.Errorf("project root not found")
		}
		sp := proc.Storage()
		if sp == nil {
			return errfmt.Errorf("storage provider not initialized for %s", projectRoot)
		}

		dryRun, err := cmd.Flags().GetBool("dry-run")
		if err != nil {
			return errfmt.Newf("read --dry-run flag").Wrap(err)
		}
		reasonRaw, err := cmd.Flags().GetString("reason-code")
		if err != nil {
			return errfmt.Newf("read --reason-code flag").Wrap(err)
		}
		reasonCode, err := resolveStarterRemoveReason(reasonRaw)
		if err != nil {
			return err
		}

		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()
		if secCtx == nil {
			secCtx = pkgctx.NewSystemSecurityContext()
		}

		presentStarters, starterSet := discoverPresentStarterObjects(ctx, sp, secCtx)
		unlinks, err := discoverStarterDependentUnlinks(ctx, sp, secCtx, projectRoot, starterSet)
		if err != nil {
			return err
		}

		report := buildStarterRemoveReport(dryRun, presentStarters, unlinks)
		if !dryRun {
			if err := executeStarterRemove(ctx, proc, sp, secCtx, projectRoot, reasonCode, presentStarters, unlinks); err != nil {
				return err
			}
			report.RemovedCount = len(report.Removed)
			report.UnlinkedCount = len(report.Unlinked)
		}

		return writeStarterRemoveOutput(cmd, report)
	})(cmd, nil)
}

func resolveStarterRemoveReason(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return defaultStarterRemoveReason, nil
	}
	if utf8.RuneCountInString(trimmed) < starterRemoveReasonMinRune {
		return "", errfmt.Errorf("--reason-code must be at least %d characters", starterRemoveReasonMinRune)
	}
	return trimmed, nil
}

func discoverPresentStarterObjects(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
) ([]StarterSpineObjectSpec, map[string]struct{}) {
	canonical := CanonicalStarterSpineObjects()
	starterSet := make(map[string]struct{}, len(canonical))
	present := make([]StarterSpineObjectSpec, 0, len(canonical))
	for _, spec := range canonical {
		starterSet[spec.ID] = struct{}{}
		obj, err := sp.Read(ctx, secCtx, spec.ID)
		if err == nil && obj != nil {
			present = append(present, spec)
		}
	}
	return present, starterSet
}

func discoverStarterDependentUnlinks(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	starterSet map[string]struct{},
) ([]starterUnlinkMutation, error) {
	kinds := collectProjectObjectKinds(projectRoot)
	storageCtx := pkgctx.NewStorageContext()

	seenObjects := make(map[string]struct{})
	var unlinks []starterUnlinkMutation

	for _, kind := range kinds {
		res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.Builder(kind).Build())
		if err != nil || res == nil {
			continue
		}
		for _, obj := range res.Objects {
			id := objects.GetString(obj, objects.FieldKeyID)
			if id == emptyValue {
				continue
			}
			if _, isStarter := starterSet[id]; isStarter {
				continue
			}
			if _, dup := seenObjects[id]; dup {
				continue
			}
			seenObjects[id] = struct{}{}

			updates, fields, err := buildCombinedStarterUnlinkUpdates(obj, starterSet)
			if err != nil {
				return nil, err
			}
			if len(updates) == 0 {
				continue
			}
			unlinks = append(unlinks, starterUnlinkMutation{
				plan: StarterUnlinkPlan{
					ID:     id,
					Kind:   kind,
					Fields: fields,
				},
				updates: updates,
			})
		}
	}

	sort.Slice(unlinks, func(i, j int) bool {
		return unlinks[i].plan.ID < unlinks[j].plan.ID
	})
	return unlinks, nil
}

func collectProjectObjectKinds(projectRoot string) []string {
	kindSet := make(map[string]struct{})
	if idx := objects.TryLoadSpecIndexForProjectRoot(projectRoot); idx != nil {
		for k := range idx.Kinds {
			if strings.TrimSpace(k) != emptyValue {
				kindSet[k] = struct{}{}
			}
		}
	}
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	for _, k := range discoverObjectKinds(processDir) {
		if strings.TrimSpace(k) != emptyValue {
			kindSet[k] = struct{}{}
		}
	}
	draftDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ObjectDraftsDir)
	if entries, err := fileutil.ReadDir(draftDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				kindSet[entry.Name()] = struct{}{}
			}
		}
	}
	for _, spec := range CanonicalStarterSpineObjects() {
		kindSet[spec.Kind] = struct{}{}
	}
	kinds := make([]string, 0, len(kindSet))
	for k := range kindSet {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return kinds
}

func buildCombinedStarterUnlinkUpdates(obj map[string]any, starterSet map[string]struct{}) (map[string]any, []string, error) {
	workObj := shallowCloneObjectMap(obj)
	updates := make(map[string]any)
	starterIDs := make([]string, 0, len(starterSet))
	for id := range starterSet {
		starterIDs = append(starterIDs, id)
	}
	sort.Strings(starterIDs)

	for _, starterID := range starterIDs {
		if err := storage.UnlinkWouldStripArchivedCriteriaLineage(workObj, starterID); err != nil {
			return nil, nil, err
		}
		delta := storage.StripReferenceFieldsRemovingID(workObj, starterID)
		for k, v := range delta {
			workObj[k] = v
			updates[k] = v
		}
	}
	if len(updates) == 0 {
		return nil, nil, nil
	}
	fields := make([]string, 0, len(updates))
	for k := range updates {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	return updates, fields, nil
}

func shallowCloneObjectMap(obj map[string]any) map[string]any {
	cloned := make(map[string]any, len(obj))
	for k, v := range obj {
		cloned[k] = v
	}
	return cloned
}

func executeStarterRemove(
	ctx context.Context,
	proc *cli.Processor,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	reasonCode string,
	presentStarters []StarterSpineObjectSpec,
	unlinks []starterUnlinkMutation,
) error {
	cliBaseCtx := storage.WithSkipWriteBehind(proc.WithCLIOperation())
	updateCtx := pkgctx.WithLifecycleBreakGlassReason(cliBaseCtx, reasonCode)

	for _, u := range unlinks {
		if err := sp.Update(updateCtx, secCtx, u.plan.ID, u.updates); err != nil {
			return errfmt.Errorf("unlink starter references from %s (%s): %w", u.plan.ID, u.plan.Kind, err)
		}
	}

	// Break internal BLI <-> TST cycle before sequential leaf-to-root deletion.
	if hasStarterID(presentStarters, "TST-STARTER-COMMUNITY-001") && hasStarterID(presentStarters, "BLI-STARTER-COMMUNITY-001") {
		if err := sp.Update(updateCtx, secCtx, "TST-STARTER-COMMUNITY-001", map[string]any{
			objects.FieldKeyBacklogItemRefs: []string{},
		}); err != nil {
			return errfmt.Errorf("clear starter test_case cycle ref before delete: %w", err)
		}
	}

	if err := storage.FlushAllListingIndexesForProjectRoot(projectRoot); err != nil {
		return errfmt.Newf("flush listing indexes before starter delete").Wrap(err)
	}

	delCtx := pkgctx.WithAllowCoreObjectDelete(
		pkgctx.WithLifecycleBreakGlassReason(
			storage.WithUnlinkReferencesBeforeDelete(cliBaseCtx),
			reasonCode,
		),
	)

	var invalidatedIDs []string
	for _, u := range unlinks {
		invalidatedIDs = append(invalidatedIDs, u.plan.ID)
	}
	for _, spec := range presentStarters {
		if err := sp.Delete(delCtx, secCtx, spec.ID, false); err != nil {
			return errfmt.Errorf("delete starter object %s (%s): %w", spec.ID, spec.Kind, err)
		}
		invalidatedIDs = append(invalidatedIDs, spec.ID)
	}

	if err := storage.FlushAllListingIndexesForProjectRoot(projectRoot); err != nil {
		return errfmt.Newf("flush listing indexes after starter delete").Wrap(err)
	}
	InvalidateValidationStateCacheForObjectsWithContext(ctx, projectRoot, invalidatedIDs)
	return refreshViewsAfterStarterRemove(ctx, sp, secCtx, projectRoot)
}

func hasStarterID(specs []StarterSpineObjectSpec, target string) bool {
	for _, s := range specs {
		if s.ID == target {
			return true
		}
	}
	return false
}

func refreshViewsAfterStarterRemove(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
) error {
	wnView := whatsnext.NewWhatsNextMaterializedView(projectRoot)
	if err := wnView.ScanFromStorageWithSecurity(ctx, sp, secCtx); err != nil {
		return errfmt.Errorf("rescan whats-next materialized view: %w", err)
	}
	if err := wnView.SaveToLiteFile(); err != nil {
		return errfmt.Errorf("save whats-next materialized view: %w", err)
	}
	srView := tpm.NewStrategicReadinessView(projectRoot)
	if err := srView.ScanFromStorageWithSecurity(ctx, sp, secCtx); err != nil {
		return errfmt.Errorf("rescan strategic readiness view: %w", err)
	}
	if err := srView.SaveToLiteFile(); err != nil {
		return errfmt.Errorf("save strategic readiness view: %w", err)
	}
	if err := WarmTestDashboard(ctx, projectRoot, sp); err != nil {
		return errfmt.Errorf("refresh test dashboard cache: %w", err)
	}
	return nil
}

func buildStarterRemoveReport(dryRun bool, present []StarterSpineObjectSpec, unlinks []starterUnlinkMutation) StarterRemoveReport {
	removed := make([]string, 0, len(present))
	for _, spec := range present {
		removed = append(removed, spec.ID)
	}
	unlinkPlans := make([]StarterUnlinkPlan, 0, len(unlinks))
	for _, u := range unlinks {
		unlinkPlans = append(unlinkPlans, u.plan)
	}

	var msg string
	switch {
	case len(removed) == 0 && len(unlinkPlans) == 0:
		msg = "No starter spine objects found; nothing to remove."
	case dryRun:
		msg = fmt.Sprintf("[dry-run] Would remove %d starter object(s) and unlink references from %d user object(s).", len(removed), len(unlinkPlans))
	default:
		msg = fmt.Sprintf("Removed %d starter object(s) and unlinked references from %d user object(s).", len(removed), len(unlinkPlans))
	}

	report := StarterRemoveReport{
		DryRun:            dryRun,
		StarterFoundCount: len(removed),
		Removed:           removed,
		Unlinked:          unlinkPlans,
		Message:           msg,
	}
	if !dryRun {
		report.RemovedCount = len(removed)
		report.UnlinkedCount = len(unlinkPlans)
	}
	return report
}

func writeStarterRemoveOutput(cmd *cobra.Command, report StarterRemoveReport) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, report)
	}
	var out strings.Builder
	out.WriteString(report.Message)
	out.WriteByte('\n')
	if len(report.Unlinked) > 0 {
		out.WriteString("Unlinked user objects:\n")
		for _, u := range report.Unlinked {
			fmt.Fprintf(&out, "  • %s (%s): %s\n", u.ID, u.Kind, strings.Join(u.Fields, ", "))
		}
	}
	if len(report.Removed) > 0 {
		label := "Removed starter objects:"
		if report.DryRun {
			label = "Would remove starter objects:"
		}
		out.WriteString(label)
		out.WriteByte('\n')
		for _, id := range report.Removed {
			fmt.Fprintf(&out, "  • %s\n", id)
		}
	}
	return cli.WriteOutput(cmd, []byte(out.String()))
}
