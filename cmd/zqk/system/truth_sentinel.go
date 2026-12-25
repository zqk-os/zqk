package system

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// NewTruthSentinelCmd creates a new truth-sentinel command
func NewTruthSentinelCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemTruthSentinelCommandBuilder()
	cli.RequireStorage(cmd, true)
	cmd.RunE = runTruthSentinel
	return cmd
}

func runTruthSentinel(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		projectRoot := proc.ProjectRoot()
		if projectRoot == "" {
			return errors.New(truthSentinelErrProjectRoot)
		}

		// 1. Initialize WAL
		wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
		if err != nil {
			return fmt.Errorf(truthSentinelErrWalInit, err)
		}

		// 2. Initialize Signer (prefers ZQK_TRAY_SIGNING_KEY, then existing local or external ~/.config/zqk/auditor.priv)
		privKeyPath := qa.ResolveAuditorPrivKeyPath(projectRoot)
		signer, err := qa.NewAuditorSigner(privKeyPath)
		if err != nil {
			return fmt.Errorf(truthSentinelErrSignerInit, err)
		}

		// 3. Initialize Helpers
		emitter := qa.NewInterruptEmitter(projectRoot)
		engine := qa.NewGuidanceEngine()
		gate := qa.NewAuditorGateForProject(proc.Storage(), projectRoot)

		// 4. Create Service
		svc := qa.NewAuditorService(wal, proc.Storage(), signer, emitter, engine, gate)

		var flags clipkg.FlagBag
		once := flags.Bool(cmd, truthSentinelFlagOnce)
		ids := flags.StringArray(cmd, truthSentinelFlagIDs)
		if err := flags.Err(); err != nil {
			return err
		}
		if once {
			if len(ids) == 0 {
				return errors.New(truthSentinelErrOnceNeedsIDs)
			}
			ctx := proc.OperationContext()
			secCtx := pkgctx.NewSystemSecurityContext()
			for _, id := range ids {
				kind := objects.KindBacklogItem
				if obj, err := proc.Storage().Read(ctx, secCtx, id); err == nil && obj != nil {
					if k, _ := obj[objects.FieldKeyKind].(string); k != "" {
						kind = k
					}
				}
				svc.AuditNow(ctx, id, kind)
			}
			flushCtx, cancelFlush := storage.DurabilityFlushContext()
			defer cancelFlush()
			if flushErr := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, proc.Storage(), projectRoot, []string{qa.KindQASuccess}); flushErr != nil {
				// Log visibility error but don't fail once audit
				logging.LogSwallowedError(flushErr)
			}
			verify := func(id string) error { return gate.VerifyQASuccess(ctx, id) }
			report := formatOnceVerdicts(ids, verify, emitter.LastDisparity)
			return cli.WriteOutput(cmd, []byte(report+fmt.Sprintf(truthSentinelOnceDoneFmt, len(ids))))
		}

		if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(truthSentinelStatusMsgFmt, projectRoot))); err != nil {
			return err
		}

		return svc.Run(proc.OperationContext())
	})(cmd, args)
}

// formatOnceVerdicts renders one line per audited id: whether a verified QASuccess
// now exists and, when withheld, the auditor's disparity reason (falling back to
// the gate error when the auditor recorded none, e.g. skipped for missing artifacts).
func formatOnceVerdicts(ids []string, verify func(string) error, lastReason func(string) (string, bool)) string {
	var b strings.Builder
	for _, id := range ids {
		err := verify(id)
		if err == nil {
			fmt.Fprintf(&b, truthSentinelVerdictIssued, id)
			continue
		}
		reason := err.Error()
		if r, ok := lastReason(id); ok && strings.TrimSpace(r) != "" {
			reason = r
		}
		fmt.Fprintf(&b, truthSentinelVerdictWithheld, id, reason)
	}
	return b.String()
}
