package system

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck/integrity"
)

// NewKernelIntegrityCmd reports Kernel Mutation Pipeline coverage and optional dangling-ref heal.
// Command structure from .zqk/cli/specs/system/kernel_integrity_command.yaml (+ subcommands).
func NewKernelIntegrityCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemKernelIntegrityCommandBuilder()
	cmd.AddCommand(newKernelIntegrityReportCmd())
	cmd.AddCommand(newKernelIntegrityHealDanglingCmd())
	cmd.AddCommand(newKernelIntegrityComposeCmd())
	cmd.AddCommand(newKernelIntegrityBackfillWorkEnvelopeCmd())
	return cmd
}

func newKernelIntegrityReportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemKernelIntegrityReportCommandBuilder()
	cmd.RunE = runKernelIntegrityReport
	return cmd
}

func newKernelIntegrityHealDanglingCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemKernelIntegrityHealDanglingCommandBuilder()
	cmd.RunE = runKernelIntegrityHealDangling
	return cmd
}

func newKernelIntegrityBackfillWorkEnvelopeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemKernelIntegrityBackfillWorkEnvelopeCommandBuilder()
	cmd.RunE = runKernelIntegrityBackfillWorkEnvelope
	return cmd
}

type danglingRefHit = integrity.DanglingRefHit

var (
	isRefFieldName     = integrity.IsRefFieldName
	refIDsFromValue    = integrity.RefIDsFromValue
	scanDanglingRefs   = integrity.ScanDanglingRefs
	buildUnlinkUpdates = integrity.BuildUnlinkUpdates
)

func runKernelIntegrityReport(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		payload, err := integrity.BuildKernelIntegrityReport(
			proc.OperationContext(),
			proc.ProjectRoot(),
			proc.Storage(),
			proc.SecurityContext(),
		)
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, payload)
	})(cmd, args)
}

type kernelIntegrityHealResult struct {
	DryRun         bool             `json:"dry_run"`
	Planned        int              `json:"planned"`
	Applied        int              `json:"applied"`
	SkippedLineage int              `json:"skipped_lineage"`
	Errors         []string         `json:"errors,omitempty"`
	Hits           []danglingRefHit `json:"hits"`
}

func parseKernelIntegrityFlags(cmd *cobra.Command) (dryRun bool, limit int) {
	apply := wave9OptionalBoolFlag(cmd, "apply", nil)
	dryRun = wave9OptionalBoolFlag(cmd, "dry-run", nil)
	if apply {
		dryRun = false
	}
	limit = wave9OptionalIntFlag(cmd, "limit", nil)
	return dryRun, limit
}

func runKernelIntegrityHealDangling(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		dryRun, limit := parseKernelIntegrityFlags(cmd)

		ctx := proc.OperationContext()
		sec := proc.SecurityContext()
		store := proc.Storage()
		hits := scanDanglingRefs(ctx, sec, store, 0)
		if limit > 0 && len(hits) > limit {
			hits = hits[:limit]
		}

		out := kernelIntegrityHealResult{DryRun: dryRun, Planned: len(hits), Hits: hits}
		if dryRun {
			out.SkippedLineage = countDryRunSkippedCriteriaLineage(ctx, sec, store, hits)
			return cli.FormatOutput(cmd, out)
		}

		applyKernelIntegrityDanglingRefHeals(ctx, sec, store, hits, &out)
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func countDryRunSkippedCriteriaLineage(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	hits []danglingRefHit,
) int {
	skipped := 0
	for _, h := range hits {
		obj, err := store.Read(ctx, sec, h.ObjectID)
		if err != nil || obj == nil {
			continue
		}
		if err := storage.UnlinkWouldStripArchivedCriteriaLineage(obj, h.MissingRef); err != nil {
			skipped++
		}
	}
	return skipped
}

func applyKernelIntegrityDanglingRefHeals(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	hits []danglingRefHit,
	out *kernelIntegrityHealResult,
) {
	objectIDs := make(map[string]struct{}, len(hits))
	for _, h := range hits {
		objectIDs[h.ObjectID] = struct{}{}
	}

	opCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(
		context.WithoutCancel(ctx),
		"kernel-integrity heal-dangling unlink missing refs",
	))
	if opCtx.Err() != nil {
		opCtx = pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(context.Background(), "kernel-integrity heal-dangling unlink missing refs"))
	}

	for id := range objectIDs {
		healSingleObjectDanglingRefs(ctx, opCtx, sec, store, id, out)
	}
}

func healSingleObjectDanglingRefs(
	ctx context.Context,
	opCtx context.Context,
	sec *pkgctx.SecurityContext,
	store storage.ObjectStorageProvider,
	id string,
	out *kernelIntegrityHealResult,
) {
	obj, err := store.Read(ctx, sec, id)
	if err != nil {
		out.Errors = append(out.Errors, fmt.Sprintf("%s: read: %v", id, err))
		return
	}
	// Clear every missing *_ref/_refs on this object in one Update so validation
	// does not fail on sibling dangling fields left behind.
	updates := map[string]any{}
	for field, val := range obj {
		if !isRefFieldName(field) {
			continue
		}
		missing := map[string]struct{}{}
		for _, refID := range refIDsFromValue(val) {
			exists, existsErr := store.Exists(ctx, sec, refID)
			if existsErr != nil || exists {
				continue
			}
			if lineageErr := storage.UnlinkWouldStripArchivedCriteriaLineage(obj, refID); lineageErr != nil {
				out.SkippedLineage++
				out.Errors = append(out.Errors, lineageErr.Error()+"; restore the CAS blob — do not strip complete-BLI criteria lineage")
				continue
			}
			missing[refID] = struct{}{}
		}
		if len(missing) == 0 {
			continue
		}
		part, unlinkErr := buildUnlinkUpdates(obj, field, missing)
		if unlinkErr != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("%s.%s: %v", id, field, unlinkErr))
			continue
		}
		for k, v := range part {
			updates[k] = v
		}
	}
	if len(updates) == 0 {
		return
	}
	if err := store.Update(opCtx, sec, id, updates); err != nil {
		out.Errors = append(out.Errors, fmt.Sprintf("%s: update: %v", id, err))
		return
	}
	out.Applied++
}

func runKernelIntegrityBackfillWorkEnvelope(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		dryRun, limit := parseKernelIntegrityFlags(cmd)
		out := storage.BackfillWorkEnvelopeCompletedAt(
			proc.OperationContext(),
			proc.SecurityContext(),
			proc.Storage(),
			dryRun,
			limit,
		)
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}
