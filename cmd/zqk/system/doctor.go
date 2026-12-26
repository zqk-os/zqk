package system

import (
	"context"

	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	doctorsvc "github.com/zqk-os/zqk/pkg/systemservice/doctor"
)

const (
	doctorFlagCheck             = "check"
	doctorFlagStrict            = "strict"
	doctorFlagFix               = "fix"
	doctorFlagMigrateAuditorKey = "migrate-auditor-key"

	// DoctorStatusPass indicates a healthy diagnostic check.
	DoctorStatusPass = doctorsvc.StatusPass
	// DoctorStatusWarn indicates a non-fatal warning condition.
	DoctorStatusWarn = doctorsvc.StatusWarn
	// DoctorStatusFail indicates a failing diagnostic check.
	DoctorStatusFail = doctorsvc.StatusFail
	// DoctorStatusUnknown indicates a check that could not be inspected in the current environment.
	DoctorStatusUnknown = doctorsvc.StatusUnknown

	doctorCheckDaemons   = doctorsvc.CheckDaemons
	doctorCheckMCP       = doctorsvc.CheckMCP
	doctorCheckSkills    = doctorsvc.CheckSkills
	doctorCheckAlignment = doctorsvc.CheckAlignment
	doctorCheckHygiene   = doctorsvc.CheckHygiene
	doctorCheckDisk      = doctorsvc.CheckDisk
)

// DoctorCheck captures the diagnostic result for a single pre-flight dimension.
type DoctorCheck = doctorsvc.Check

// DoctorReport is the structured output of `system doctor`.
type DoctorReport = doctorsvc.Report

type doctorCheckFunc = doctorsvc.CheckFunc
type doctorRemediationFunc = doctorsvc.RemediationFunc

type doctorDeps struct {
	checkDaemons       doctorCheckFunc
	checkMCP           doctorCheckFunc
	checkSkills        doctorCheckFunc
	checkAlignment     doctorCheckFunc
	checkHygiene       doctorCheckFunc
	checkDisk          doctorCheckFunc
	checkBroker        doctorCheckFunc
	checkFeed          doctorCheckFunc
	checkDocs          doctorCheckFunc
	remediateHygiene   doctorRemediationFunc
	remediateAlignment doctorRemediationFunc
	remediateDaemons   doctorRemediationFunc
	remediateDocs      doctorRemediationFunc
	migrateAuditorKey  doctorRemediationFunc
}

func defaultDoctorDeps() doctorDeps {
	return doctorDeps{
		checkDaemons:       checkDoctorDaemons,
		checkMCP:           checkDoctorMCP,
		checkSkills:        checkDoctorSkills,
		checkAlignment:     checkDoctorAlignment,
		checkHygiene:       checkDoctorHygiene,
		checkDisk:          checkDoctorDisk,
		checkBroker:        checkDoctorBroker,
		checkFeed:          checkDoctorFeed,
		checkDocs:          checkDoctorDocs,
		remediateHygiene:   remediateDoctorHygiene,
		remediateAlignment: remediateDoctorAlignment,
		remediateDaemons:   remediateDoctorDaemons,
		remediateDocs:      remediateDoctorDocs,
		migrateAuditorKey:  remediateDoctorMigrateAuditorKey,
	}
}

func toDoctorServiceDeps(deps doctorDeps) doctorsvc.Deps {
	return doctorsvc.Deps{
		CheckDaemons:       deps.checkDaemons,
		CheckMCP:           deps.checkMCP,
		CheckSkills:        deps.checkSkills,
		CheckAlignment:     deps.checkAlignment,
		CheckHygiene:       deps.checkHygiene,
		CheckDisk:          deps.checkDisk,
		CheckBroker:        deps.checkBroker,
		CheckFeed:          deps.checkFeed,
		CheckDocs:          deps.checkDocs,
		ProbeBroker:        probeBrokerForDoctor,
		RemediateHygiene:   deps.remediateHygiene,
		RemediateAlignment: deps.remediateAlignment,
		RemediateDaemons:   deps.remediateDaemons,
		RemediateDocs:      deps.remediateDocs,
		MigrateAuditorKey:  deps.migrateAuditorKey,
	}
}

// NewDoctorCmd creates the unified read-only pre-flight diagnostics command.
func NewDoctorCmd() *cobra.Command {
	return configureStandaloneSystemCmd(bldr_cli_cmd_v1.NewSystemDoctorCommandBuilder(), runSystemDoctor)
}

func newDoctorCmdWithDeps(deps doctorDeps) *cobra.Command {
	return configureStandaloneSystemCmd(
		bldr_cli_cmd_v1.NewSystemDoctorCommandBuilder(),
		func(cmd *cobra.Command, args []string) error {
			return runSystemDoctorWithDeps(cmd, args, deps)
		},
	)
}

func runSystemDoctor(cmd *cobra.Command, args []string) error {
	return runSystemDoctorWithDeps(cmd, args, defaultDoctorDeps())
}

func runSystemDoctorWithDeps(cmd *cobra.Command, _ []string, deps doctorDeps) error {
	rawChecks, err := cmd.Flags().GetStringArray(doctorFlagCheck)
	if err != nil {
		return err
	}
	projectRoot, err := requireInitializedSystemProjectRoot(cmd)
	if err != nil {
		return err
	}
	strict, err := cmd.Flags().GetBool(doctorFlagStrict)
	if err != nil {
		return err
	}
	fix, err := cmd.Flags().GetBool(doctorFlagFix)
	if err != nil {
		return err
	}
	migrateAuditor, err := cli.CheckedBoolFlag(cmd, doctorFlagMigrateAuditorKey)
	if err != nil {
		return err
	}

	result, err := doctorsvc.Run(concurrency.ContextOrBackground(cmd.Context()), doctorsvc.RunOptions{
		ProjectRoot:       projectRoot,
		RawChecks:         rawChecks,
		Strict:            strict,
		Fix:               fix,
		MigrateAuditorKey: migrateAuditor,
	}, toDoctorServiceDeps(deps))
	if err != nil {
		return err
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, result.Report); err != nil {
			return err
		}
	} else {
		if err := cli.WriteOutput(cmd, []byte(doctorsvc.FormatReportTable(result.Report))); err != nil {
			return err
		}
	}
	return doctorsvc.EvaluateExitError(result.Report, strict, result.RemediationErrors)
}

func evaluateDoctorReport(ctx context.Context, projectRoot string, deps doctorDeps, selectedChecks []string) *DoctorReport {
	return doctorsvc.EvaluateReport(ctx, projectRoot, toDoctorServiceDeps(deps), selectedChecks)
}

func applyDoctorRemediations(ctx context.Context, projectRoot string, report *DoctorReport, deps doctorDeps) ([]string, []string) {
	return doctorsvc.ApplyRemediations(ctx, projectRoot, report, toDoctorServiceDeps(deps))
}

func checkDoctorDaemons(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckDaemonsFunc(ctx, projectRoot)
}

func checkDoctorMCP(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckMCPFunc(ctx, projectRoot)
}

func checkDoctorSkills(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckSkillsFunc(ctx, projectRoot)
}

func checkDoctorAlignment(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckAlignmentFunc(ctx, projectRoot)
}

func checkDoctorHygiene(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckHygieneFunc(ctx, projectRoot)
}

func checkDoctorDisk(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckDiskFunc(ctx, projectRoot)
}

func mapDiskReportToDoctorCheck(report pkgsystem.DiskSpaceReport) DoctorCheck {
	return doctorsvc.MapDiskReportToCheck(report)
}

func remediateDoctorHygiene(ctx context.Context, projectRoot string) (string, error) {
	return doctorsvc.RemediateHygieneFunc(ctx, projectRoot)
}

func remediateDoctorMigrateAuditorKey(ctx context.Context, projectRoot string) (string, error) {
	return doctorsvc.RemediateMigrateAuditorKeyFunc(ctx, projectRoot)
}

func remediateDoctorAlignment(ctx context.Context, projectRoot string) (string, error) {
	return doctorsvc.RemediateAlignmentFunc(ctx, projectRoot)
}

func remediateDoctorDaemons(ctx context.Context, projectRoot string) (string, error) {
	return doctorsvc.RemediateDaemonsFunc(ctx, projectRoot)
}
