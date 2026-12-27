package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	launchResultSchema   = "zqk.agent_launch.v1"
	launchStatusHealthy  = "healthy"
	launchStatusSeated   = "seated"
	launchStatusFinished = "finished"
	launchStatusFailed   = "failed"
	launchDefaultProbe   = 2 * time.Minute
)

type launchOptions struct {
	provider         ossharness.Provider
	endpoint         string
	model            string
	apiKeyEnv        string
	seat             string
	personaRef       string
	resumeFrom       string
	taskID           string
	prompt           string
	startServer      bool
	warm             bool
	dryRun           bool
	noRun            bool
	probeTimeout     time.Duration
	maxContinuations int
}

type launchResult struct {
	Schema        string                  `json:"schema"`
	Status        string                  `json:"status"`
	Health        ossharness.HealthReport `json:"health"`
	ServerStarted bool                    `json:"server_started,omitempty"`
	Seat          *launchSeat             `json:"seat,omitempty"`
	Handoff       *ossharness.ResumeBrief `json:"handoff,omitempty"`
	HandoffText   string                  `json:"handoff_text,omitempty"`
	Run           *launchRunReport        `json:"run,omitempty"`
	Warnings      []string                `json:"warnings,omitempty"`
}

// NewLaunchCmd builds `zqk agent launch`: discover an installed open-source model,
// seat it in the kernel and run it on the kernel handoff behind the agent hooks.
func NewLaunchCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentLaunchCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		opts, err := parseLaunchOptions(cmd)
		if err != nil {
			return err
		}
		return runLaunch(cmd, proc, opts)
	})
	return cmd
}

func parseLaunchOptions(cmd *cobra.Command) (launchOptions, error) {
	provider, err := ossharness.ParseProvider(flagutil.StringTrimmed(cmd, "provider"))
	if err != nil {
		return launchOptions{}, err
	}
	opts := launchOptions{
		provider:         provider,
		endpoint:         flagutil.StringTrimmed(cmd, "endpoint"),
		model:            flagutil.StringTrimmed(cmd, "model"),
		apiKeyEnv:        flagutil.StringTrimmed(cmd, "api-key-env"),
		personaRef:       flagutil.StringTrimmed(cmd, "persona-ref"),
		resumeFrom:       flagutil.StringTrimmed(cmd, "resume-from"),
		taskID:           flagutil.StringTrimmed(cmd, "task-id"),
		prompt:           flagutil.StringTrimmed(cmd, "prompt"),
		startServer:      flagutil.Bool(cmd, "start-server"),
		warm:             flagutil.Bool(cmd, "warm"),
		dryRun:           flagutil.Bool(cmd, "dry-run"),
		noRun:            flagutil.Bool(cmd, "no-run"),
		probeTimeout:     launchDefaultProbe,
		maxContinuations: flagutil.Int(cmd, "max-continuations"),
	}
	if cmd.Flags().Changed("probe-timeout") {
		opts.probeTimeout = flagutil.Duration(cmd, "probe-timeout")
	}
	if opts.probeTimeout <= 0 {
		return launchOptions{}, errfmt.Errorf("--probe-timeout must be positive, got %s", opts.probeTimeout)
	}
	if opts.maxContinuations < 0 {
		return launchOptions{}, errfmt.Errorf("--max-continuations must be >= 0, got %d", opts.maxContinuations)
	}
	seatRaw := flagutil.StringTrimmed(cmd, "seat")
	if seatRaw == "" {
		seatRaw = ossharness.DefaultSeatID(provider)
	}
	if opts.seat, err = ossharness.SanitizeSeatID(seatRaw); err != nil {
		return launchOptions{}, err
	}
	return opts, nil
}

// resolveLaunchTarget reads the API key from the named environment variable; the
// key only ever lives in memory and never reaches output, profiles or logs.
func resolveLaunchTarget(opts launchOptions) (ossharness.Target, error) {
	root, apiBase, err := ossharness.ResolveEndpoint(opts.provider, opts.endpoint, zqkenv.Get("OLLAMA_HOST").OrDefault(""))
	if err != nil {
		return ossharness.Target{}, err
	}
	target := ossharness.Target{Provider: opts.provider, Endpoint: root, APIBaseURL: apiBase, Model: opts.model}
	if opts.apiKeyEnv != "" {
		target.APIKey = strings.TrimSpace(zqkenv.Get(opts.apiKeyEnv).OrDefault(""))
		if target.APIKey == "" {
			return ossharness.Target{}, errfmt.Errorf("--api-key-env %s is set but that environment variable is empty (fail-closed)", opts.apiKeyEnv)
		}
	}
	return target, nil
}

func runLaunch(cmd *cobra.Command, proc *cli.Processor, opts launchOptions) error {
	ctx := proc.OperationContext()
	target, err := resolveLaunchTarget(opts)
	if err != nil {
		return err
	}
	health, started, err := discoverLaunchTarget(ctx, proc.ProjectRoot(), target, opts)
	if err != nil {
		return err
	}
	target.Model = health.Model
	res := &launchResult{Schema: launchResultSchema, Status: launchStatusHealthy, Health: health, ServerStarted: started}
	if opts.dryRun {
		return writeLaunchResult(cmd, proc, res)
	}

	seat, err := seatLaunchedModel(ctx, proc, opts, target)
	if err != nil {
		return err
	}
	res.Seat, res.Status = &seat, launchStatusSeated

	brief, warnings := assembleLaunchBrief(ctx, proc, seat, opts)
	res.Handoff, res.Warnings = &brief, warnings
	handoff := brief.Render()
	if opts.noRun {
		res.HandoffText = handoff
		return writeLaunchResult(cmd, proc, res)
	}

	report, runErr := runLaunchedModel(ctx, cmd, proc, target, seat, brief, handoff, opts)
	res.Run = &report
	res.Status = launchStatusFinished
	if runErr != nil {
		res.Status = launchStatusFailed
	}
	if err := writeLaunchResult(cmd, proc, res); err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to write agent launch result").WithError(err).Log()
	}
	return runErr
}

func writeLaunchResult(cmd *cobra.Command, proc *cli.Processor, res *launchResult) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatYAML, cli.FormatJSONL:
		return cli.FormatOutput(cmd, res)
	}
	writeExecuteOutput(cmd, proc, renderLaunchResult(res))
	return nil
}

func renderLaunchResult(res *launchResult) string {
	var sb strings.Builder
	h := res.Health
	fmt.Fprintf(&sb, "Endpoint: %s (%s) healthy in %dms\n", h.Endpoint, h.Provider, h.LatencyMs)
	if res.ServerStarted {
		sb.WriteString("Server:   started the installed ollama serve (it keeps running after this command)\n")
	}
	fmt.Fprintf(&sb, "Model:    %s (warmed=%t; installed: %s)\n", h.Model, h.Warmed, strings.Join(h.Models, ", "))
	if res.Seat == nil {
		fmt.Fprintf(&sb, "Dry run:  not seated. Re-run without --dry-run to seat and start: %s agent launch\n", brand.ExecutableName())
		return sb.String()
	}
	s := res.Seat
	fmt.Fprintf(&sb, "Seat:     %s as %s (account %s, boot directive vendor %s)\n", s.SeatID, s.PersonaRef, s.AccountID, s.Vendor)
	fmt.Fprintf(&sb, "Profile:  %s\n", s.ProfilePath)
	for _, w := range res.Warnings {
		fmt.Fprintf(&sb, "Warning:  %s\n", w)
	}
	if res.HandoffText != "" {
		sb.WriteString("\n" + res.HandoffText)
	}
	if res.Run != nil {
		sb.WriteString("\n" + res.Run.render())
	}
	return sb.String()
}
