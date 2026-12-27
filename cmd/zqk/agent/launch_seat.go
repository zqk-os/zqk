package agent

import (
	"context"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/paths"
)

// launchPersonaFallbacks are tried in order when --persona-ref is not given.
var launchPersonaFallbacks = []string{"PER-COMMUNITY-SOFTWARE-ENGINEER", objects.ConstPersonaDefaultAgent}

// Seating seams; tests replace them to keep the onboard pipeline hermetic.
var (
	launchOnboard                                 = agentonboard.Run
	launchSeatingPack       agentonboard.SeatFunc = system.SeedDefaultAgentSeatingPack
	launchEnsureSeatAccount                       = system.EnsureAgentSeatAccountKeepingExisting
)

type launchSeat struct {
	SeatID        string `json:"seat_id"`
	PersonaRef    string `json:"persona_ref"`
	AccountID     string `json:"account_id"`
	Vendor        string `json:"vendor"`
	ProfilePath   string `json:"profile_path"`
	OnboardStatus string `json:"onboard_status"`
}

func launchOnboardVendor(p ossharness.Provider) agentonboard.VendorID {
	if p == ossharness.ProviderOllama {
		return agentonboard.VendorOllama
	}
	return agentonboard.VendorAgentsMD
}

// seatLaunchedModel seats the model the way agent-onboard seats every other host:
// default seating pack, boot directive for the host vendor, scoped seat account,
// and a verified persona. The seat profile records the endpoint but never the key.
func seatLaunchedModel(ctx context.Context, proc *cli.Processor, opts launchOptions, target ossharness.Target) (launchSeat, error) {
	root := proc.ProjectRoot()
	if strings.TrimSpace(root) == "" {
		return launchSeat{}, errfmt.Errorf("project root not found; run %s first", paths.CLIUsage("init"))
	}
	logger := logging.GetLoggerFromProfile(proc.Context().Profile)
	vendor := launchOnboardVendor(opts.provider)
	onboard, err := launchOnboard(agentonboard.Options{
		ProjectRoot:   root,
		Logger:        logger,
		Seat:          launchSeatingPack,
		SkipSpecsSync: true,
		VendorFilter:  map[agentonboard.VendorID]struct{}{vendor: {}},
		SessionOK:     true,
	})
	if err != nil {
		return launchSeat{}, errfmt.Newf("seat %s: agent-onboard", opts.seat).Wrap(err)
	}
	if onboard.Status == agentonboard.ResultBlocked || onboard.Status == agentonboard.ResultFailed {
		return launchSeat{}, errfmt.Errorf("seat %s: agent-onboard %s: %s (fail-closed)", opts.seat, onboard.Status, onboardFailureDetail(onboard))
	}

	persona, err := resolveLaunchPersona(ctx, proc, opts.personaRef)
	if err != nil {
		return launchSeat{}, err
	}
	accountID, err := launchEnsureSeatAccount(ctx, root, proc.Storage(), opts.seat, logger)
	if err != nil {
		return launchSeat{}, errfmt.Newf("seat %s: provision seat account", opts.seat).Wrap(err)
	}
	profilePath, err := ossharness.WriteProfile(root, ossharness.Profile{
		SeatID:     opts.seat,
		PersonaRef: persona,
		AccountID:  accountID,
		Provider:   target.Provider,
		Endpoint:   target.Endpoint,
		APIBaseURL: target.APIBaseURL,
		Model:      target.Model,
		APIKeyEnv:  opts.apiKeyEnv,
		MCPCommand: paths.MCPServeCommandLine("", root),
		Vendor:     string(vendor),
	})
	if err != nil {
		return launchSeat{}, err
	}
	return launchSeat{
		SeatID:        opts.seat,
		PersonaRef:    persona,
		AccountID:     accountID,
		Vendor:        string(vendor),
		ProfilePath:   profilePath,
		OnboardStatus: onboard.Status,
	}, nil
}

func resolveLaunchPersona(ctx context.Context, proc *cli.Processor, explicit string) (string, error) {
	sp, sec := proc.Storage(), procSecurity(proc)
	if sp == nil {
		return "", errfmt.Errorf("kernel storage unavailable; cannot verify the seat persona (fail-closed)")
	}
	if explicit != "" {
		if _, err := sp.Read(ctx, sec, explicit); err != nil {
			return "", errfmt.Newf("--persona-ref %s is not a kernel persona (fail-closed)", explicit).Wrap(err)
		}
		return explicit, nil
	}
	for _, id := range launchPersonaFallbacks {
		if _, err := sp.Read(ctx, sec, id); err == nil {
			return id, nil
		}
	}
	return "", errfmt.Errorf("no seat persona found (tried %s); pass --persona-ref or run %s system agent-onboard --apply",
		strings.Join(launchPersonaFallbacks, ", "), brand.ExecutableName())
}

func onboardFailureDetail(res *agentonboard.Result) string {
	var parts []string
	for name, stage := range res.Stages {
		if stage.Status == agentonboard.StageFailed {
			parts = append(parts, name+": "+stage.Error)
		}
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return strings.Join(res.NextSteps, "; ")
	}
	return strings.Join(parts, "; ")
}
