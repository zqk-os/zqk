package organizational

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	orgdomain "github.com/zqk-os/zqk/pkg/domain/organizational"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NewPropagateCmd creates the propagate command from the generated builder.
func NewPropagateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewOrganizationalPropagateCommandBuilder()
	cmd.Flags().String("change", "", "Organizational change object ID")
	cmd.Flags().String("impact-analysis", "", "Impact analysis object ID (optional, defaults to latest)")
	cmd.Flags().Bool("confirm", false, "Confirm and apply propagation updates")
	cmd.Flags().Bool("dry-run", false, "Preview propagation without updating objects")
	cli.BindAsyncProgress(cmd, runPropagate)
	return cmd
}

func runPropagate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		changeID := flags.String(cmd, "change")
		impactFlag := flags.String(cmd, "impact-analysis")
		confirm := flags.Bool(cmd, "confirm")
		dryRun := flags.Bool(cmd, "dry-run")
		if err := flags.Err(); err != nil {
			return err
		}

		if changeID == emptyValue {
			return errfmt.Errorf("--change is required")
		}

		ctx, secCtx, store := proc.StorageTuple()
		domainLogger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

		changeObj, err := store.Read(ctx, secCtx, changeID)
		if err != nil {
			logging.Fluent(domainLogger).Error("Failed to read organizational change", err).
				String("change_id", changeID).
				Log()
			return errfmt.Errorf("failed to read organizational change %s: %w", changeID, err)
		}

		kind, _ := changeObj[objects.FieldKeyKind].(string)
		if kind != objects.KindOrganizationalChange {
			return errfmt.Errorf("object %s is not an %s (got %s)", changeID, objects.KindOrganizationalChange, kind)
		}

		impactAnalysisID := impactFlag
		if impactAnalysisID == emptyValue {
			impactAnalysisID = getOrCreateImpactAnalysis(ctx, store, secCtx, changeObj, changeID, domainLogger)
		}
		if impactAnalysisID == emptyValue {
			return errfmt.Errorf("no impact analysis for change %s; run 'organizational analyze-impact --change %s' first", changeID, changeID)
		}

		impactObj, err := store.Read(ctx, secCtx, impactAnalysisID)
		if err != nil {
			logging.Fluent(domainLogger).Error("Failed to read impact analysis", err).
				String("impact_id", impactAnalysisID).
				Log()
			return errfmt.Errorf("failed to read impact analysis %s: %w", impactAnalysisID, err)
		}

		affectedObjects, _ := impactObj[objects.FieldKeyAffectedObjects].(map[string]any)
		if len(affectedObjects) == 0 {
			msg := fmt.Sprintf("No affected objects for change %s.\n", changeID)
			return cli.WriteOutput(cmd, []byte(msg))
		}

		var total int
		var updated int
		summary := "Propagating organizational changes...\n"

		for objType, list := range affectedObjects {
			ids, _ := list.([]any)
			if len(ids) == 0 {
				continue
			}
			count := len(ids)
			total += count
			summary += fmt.Sprintf("  - %s: %d objects\n", objType, count)

			if confirm && !dryRun {
				for _, idAny := range ids {
					objID, ok := idAny.(string)
					if !ok || objID == emptyValue {
						continue
					}
					updates := map[string]any{"last_propagated_change_ref": changeID}
					if err := store.Update(ctx, secCtx, objID, updates); err != nil {
						logging.Fluent(domainLogger).Warn("Failed to update object for propagation").
							ObjectID(objID).
							WithError(err).
							Log()
						continue
					}
					updated++
				}
			}
		}

		switch {
		case confirm && !dryRun:
			summary += fmt.Sprintf(strutil.GlyphSuccess+" %d objects updated with last_propagated_change_ref\n", updated)
			summary += strutil.GlyphSuccess + " Change propagation complete\n"
		case dryRun:
			summary += fmt.Sprintf("Dry run: %d objects would be updated (use --confirm to apply)\n", total)
		default:
			summary += fmt.Sprintf("Use --confirm to update %d affected objects, or --dry-run to preview.\n", total)
		}

		return cli.WriteOutput(cmd, []byte(summary))
	})(cmd, args)
}

// getOrCreateImpactAnalysis returns the latest impact_analysis ID for the change, or runs AnalyzeChange if none.
func getOrCreateImpactAnalysis(ctx context.Context, store storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, changeObj map[string]any, changeID string, logger logging.Logger) string {
	refs, _ := changeObj[objects.FieldKeyImpactAnalysisRefs].([]any)
	if len(refs) > 0 {
		lastRef := refs[len(refs)-1]
		if last, ok := lastRef.(string); ok && last != emptyValue {
			return last
		}
	}

	// Since occupancy is child-owned (impact_analysis.change_ref), check for existing impact_analysis by change_ref
	if res, err := store.List(ctx, secCtx, nil, storage.ListFilter{
		Kind: objects.KindImpactAnalysis,
		Filters: map[string]any{
			objects.FieldKeyChangeRef: changeID,
		},
	}); err == nil && res != nil && len(res.Objects) > 0 {
		if id := objects.GetString(res.Objects[len(res.Objects)-1], objects.FieldKeyID); id != emptyValue {
			return id
		}
	}

	// Also check draft plane for impact_analysis objects
	if fos, ok := store.(interface{ GetProjectRoot() string }); ok {
		if draftIDs, err := storage.ListObjectDraftPlaneIDs(fos.GetProjectRoot(), objects.KindImpactAnalysis); err == nil {
			for i := len(draftIDs) - 1; i >= 0; i-- {
				dID := draftIDs[i]
				if obj, readErr := store.Read(ctx, secCtx, dID); readErr == nil && obj != nil {
					if objects.GetString(obj, objects.FieldKeyChangeRef) == changeID {
						return dID
					}
				}
			}
		}
	}

	domainLogger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	analyzer := orgdomain.NewImpactAnalyzer(defaultOrgStorageAdapterProvider(store), domainLogger, secCtx)
	impactID, err := analyzer.AnalyzeChange(ctx, changeID)
	if err != nil {
		logging.Fluent(logger).Warn("Failed to create impact analysis for propagate").
			WithError(err).
			String("change_id", changeID).
			Log()
		return ""
	}
	return impactID
}
