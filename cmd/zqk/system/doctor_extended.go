package system

import (
	"context"
	"fmt"
	"strings"

	brokercmd "github.com/zqk-os/zqk/cmd/zqk/broker"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	doctorCheckBroker = "broker"
	doctorCheckFeed   = "feed"
)

func checkDoctorBroker(ctx context.Context, projectRoot string) DoctorCheck {
	report := brokercmd.RunDoctor(ctx, projectRoot, emptyValue)
	if len(report.Failures) > 0 {
		return DoctorCheck{
			Name:        doctorCheckBroker,
			Status:      DoctorStatusFail,
			Detail:      strings.Join(report.Failures, "; "),
			Remediation: paths.CLIUsage("broker", "doctor"),
		}
	}
	if !report.Socket.Exists {
		return DoctorCheck{
			Name:   doctorCheckBroker,
			Status: DoctorStatusPass,
			Detail: fmt.Sprintf("broker not configured (socket absent; %s; audit chain verified)", report.CapabilityGrants.Detail),
		}
	}
	if len(report.Warnings) > 0 {
		return DoctorCheck{
			Name:        doctorCheckBroker,
			Status:      DoctorStatusWarn,
			Detail:      strings.Join(report.Warnings, "; "),
			Remediation: paths.CLIUsage("broker", "doctor"),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckBroker,
		Status: DoctorStatusPass,
		Detail: fmt.Sprintf("broker listening (%s; audit chain verified)", report.CapabilityGrants.Detail),
	}
}

func checkDoctorFeed(_ context.Context, projectRoot string) DoctorCheck {
	var failures []string
	var warnings []string
	var remediations []string

	tailRes, tailErr := agentfeed.TailEvents(projectRoot, agentfeed.TailFilter{
		Limit: 1,
		Since: agentfeed.MaxTailLookback,
	})
	if tailErr != nil {
		failures = append(failures, fmt.Sprintf("agent feed unreadable: %v", tailErr))
		remediations = append(remediations, paths.CLIUsage("feed", "doctor"))
	} else if tailRes.CorruptLines > 0 || tailRes.OversizeLine > 0 {
		failures = append(failures, fmt.Sprintf("agent feed has %d corrupt and %d oversize line(s)", tailRes.CorruptLines, tailRes.OversizeLine))
		remediations = append(remediations, paths.CLIUsage("feed", "doctor"))
	}

	dlqPath := bridge.DefaultDLQPath(projectRoot)
	bridgeStatus := bridge.InspectBridgeStatus(dlqPath, nil)
	if !bridgeStatus.Healthy {
		errDetail := strings.TrimSpace(bridgeStatus.DLQError)
		if errDetail == emptyValue {
			errDetail = "bridge DLQ inspection failed"
		}
		failures = append(failures, fmt.Sprintf("bridge DLQ error: %s", errDetail))
		remediations = append(remediations, paths.CLIUsage("feed", "bridge", "dlq-list"))
	} else if bridgeStatus.DLQCount > 0 {
		warnings = append(warnings, fmt.Sprintf("bridge DLQ has %d pending dead-letter message(s)", bridgeStatus.DLQCount))
		remediations = append(remediations, paths.CLIUsage("feed", "bridge", "dlq-list"))
	}

	if len(failures) > 0 {
		issues := append(failures, warnings...)
		return DoctorCheck{
			Name:        doctorCheckFeed,
			Status:      DoctorStatusFail,
			Detail:      strings.Join(issues, "; "),
			Remediation: strings.Join(dedupeDoctorStrings(remediations), "; "),
		}
	}
	if len(warnings) > 0 {
		return DoctorCheck{
			Name:        doctorCheckFeed,
			Status:      DoctorStatusWarn,
			Detail:      strings.Join(warnings, "; "),
			Remediation: strings.Join(dedupeDoctorStrings(remediations), "; "),
		}
	}
	if !tailRes.FeedExists {
		return DoctorCheck{
			Name:   doctorCheckFeed,
			Status: DoctorStatusPass,
			Detail: "agent feed log not initialized; bridge healthy (dlq_depth=0)",
		}
	}
	return DoctorCheck{
		Name:   doctorCheckFeed,
		Status: DoctorStatusPass,
		Detail: fmt.Sprintf("agent feed healthy (%d event(s) scanned); bridge healthy (dlq_depth=0)", tailRes.Scanned),
	}
}

func dedupeDoctorStrings(items []string) []string {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}
