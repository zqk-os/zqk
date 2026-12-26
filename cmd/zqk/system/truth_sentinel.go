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

type truthSentinelVerdict struct {
	ID     string `json:"id" yaml:"id"`
	Status string `json:"status" yaml:"status"`
	Reason string `json:"reason,omitempty" yaml:"reason,omitempty"`
}

type truthSentinelOnceReport struct {
	Audited  int                    `json:"audited" yaml:"audited"`
	Issued   int                    `json:"issued" yaml:"issued"`
	Withheld int                    `json:"withheld" yaml:"withheld"`
	Verdicts []truthSentinelVerdict `json:"verdicts" yaml:"verdicts"`
}

type truthSentinelRuntime struct {
	proc        *cli.Processor
	projectRoot string
	svc         *qa.AuditorService
	gate        *qa.AuditorGate
	emitter     *qa.InterruptEmitter
}

// NewTruthSentinelCmd creates a new truth-sentinel command
func NewTruthSentinelCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemTruthSentinelCommandBuilder()
	cli.RequireStorage(cmd, true)
	cmd.RunE = runTruthSentinel
	return cmd
}

func runTruthSentinel(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		rt, err := initTruthSentinelRuntime(proc)
		if err != nil {
			return err
		}

		var flags clipkg.FlagBag
		once := flags.Bool(cmd, truthSentinelFlagOnce)
		ids := flags.StringArray(cmd, truthSentinelFlagIDs)
		if err := flags.Err(); err != nil {
			return err
		}
		if once {
			return runTruthSentinelOnce(cmd, rt, ids)
		}

		if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(truthSentinelStatusMsgFmt, rt.projectRoot))); err != nil {
			return err
		}

		return rt.svc.Run(proc.OperationContext())
	})(cmd, args)
}

func initTruthSentinelRuntime(proc *cli.Processor) (*truthSentinelRuntime, error) {
	projectRoot := proc.ProjectRoot()
	if projectRoot == "" {
		return nil, errors.New(truthSentinelErrProjectRoot)
	}

	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		return nil, fmt.Errorf(truthSentinelErrWalInit, err)
	}

	// Prefers ZQK_TRAY_SIGNING_KEY, then existing local or external ~/.config/zqk/auditor.priv.
	privKeyPath := qa.ResolveAuditorPrivKeyPath(projectRoot)
	signer, err := qa.NewAuditorSigner(privKeyPath)
	if err != nil {
		return nil, fmt.Errorf(truthSentinelErrSignerInit, err)
	}

	emitter := qa.NewInterruptEmitter(projectRoot)
	engine := qa.NewGuidanceEngine()
	gate := qa.NewAuditorGateForProject(proc.Storage(), projectRoot)
	svc := qa.NewAuditorService(wal, proc.Storage(), signer, emitter, engine, gate)

	return &truthSentinelRuntime{
		proc:        proc,
		projectRoot: projectRoot,
		svc:         svc,
		gate:        gate,
		emitter:     emitter,
	}, nil
}

func runTruthSentinelOnce(cmd *cobra.Command, rt *truthSentinelRuntime, ids []string) error {
	if len(ids) == 0 {
		return errors.New(truthSentinelErrOnceNeedsIDs)
	}
	ctx := rt.proc.OperationContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, id := range ids {
		kind := objects.KindBacklogItem
		if obj, err := rt.proc.Storage().Read(ctx, secCtx, id); err == nil && obj != nil {
			if k, _ := obj[objects.FieldKeyKind].(string); k != "" {
				kind = k
			}
		}
		rt.svc.AuditNow(ctx, id, kind)
	}
	flushCtx, cancelFlush := storage.DurabilityFlushContext()
	defer cancelFlush()
	if flushErr := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, rt.proc.Storage(), rt.projectRoot, []string{qa.KindQASuccess}); flushErr != nil {
		// Log visibility error but don't fail once audit
		logging.LogSwallowedError(flushErr)
	}
	verify := func(id string) error { return rt.gate.VerifyQASuccess(ctx, id) }
	report := buildOnceVerdictReport(ids, verify, rt.emitter.LastDisparity)
	return writeOnceVerdictOutput(cmd, report)
}

func buildOnceVerdictReport(ids []string, verify func(string) error, lastReason func(string) (string, bool)) truthSentinelOnceReport {
	report := truthSentinelOnceReport{
		Audited:  len(ids),
		Verdicts: make([]truthSentinelVerdict, 0, len(ids)),
	}
	for _, id := range ids {
		err := verify(id)
		if err == nil {
			report.Issued++
			report.Verdicts = append(report.Verdicts, truthSentinelVerdict{
				ID:     id,
				Status: truthSentinelStatusIssued,
			})
			continue
		}
		reason := err.Error()
		if lastReason != nil {
			if r, ok := lastReason(id); ok {
				if trimmed := strings.TrimSpace(r); trimmed != "" {
					reason = trimmed
				}
			}
		}
		report.Withheld++
		report.Verdicts = append(report.Verdicts, truthSentinelVerdict{
			ID:     id,
			Status: truthSentinelStatusWithheld,
			Reason: reason,
		})
	}
	return report
}

func renderOnceVerdictsText(report truthSentinelOnceReport) string {
	var b strings.Builder
	for _, v := range report.Verdicts {
		if v.Status == truthSentinelStatusIssued {
			fmt.Fprintf(&b, truthSentinelVerdictIssued, v.ID)
			continue
		}
		fmt.Fprintf(&b, truthSentinelVerdictWithheld, v.ID, v.Reason)
	}
	return b.String()
}

func resolveOnceVerdictOutputFormat(cmd *cobra.Command) (cli.OutputFormat, bool) {
	raw := string(cli.GetFormat(cmd))
	if outFmt, ok := parseStructuredOutputFormat(raw); ok {
		return outFmt, true
	}
	if strings.EqualFold(strings.TrimSpace(raw), string(cli.FormatJSONL)) {
		return cli.FormatJSONL, true
	}
	return "", false
}

func writeOnceVerdictOutput(cmd *cobra.Command, report truthSentinelOnceReport) error {
	if outFmt, ok := resolveOnceVerdictOutputFormat(cmd); ok {
		if outFmt == cli.GetFormat(cmd) {
			return cli.FormatOutput(cmd, report)
		}
		return cli.FormatOutputAs(cmd, outFmt, report)
	}
	output := renderOnceVerdictsText(report) + fmt.Sprintf(truthSentinelOnceDoneFmt, report.Audited)
	return cli.WriteOutput(cmd, []byte(output))
}

// formatOnceVerdicts renders one line per audited id: whether a verified QASuccess
// now exists and, when withheld, the auditor's disparity reason (falling back to
// the gate error when the auditor recorded none, e.g. skipped for missing artifacts).
func formatOnceVerdicts(ids []string, verify func(string) error, lastReason func(string) (string, bool)) string {
	return renderOnceVerdictsText(buildOnceVerdictReport(ids, verify, lastReason))
}
