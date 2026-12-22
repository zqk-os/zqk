// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDryRunPlan_AuditTelemetryFields(t *testing.T) {
	t.Parallel()

	report, err := DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{"cursor"},
	})
	require.NoError(t, err)
	require.NotNil(t, report)

	assert.Equal(t, PurgeModeDryRun, report.Mode)
	assert.True(t, report.DryRun)
	assert.Equal(t, len(report.Preserved), report.PreservedCount)
	assert.Equal(t, len(report.Candidates), report.CandidatesCount)
	assert.Equal(t, len(report.ScrubCandidates), report.ScrubCandidatesCount)
	assert.Empty(t, report.Purged)
	assert.Equal(t, 0, report.PurgedCount)
	assert.NotNil(t, report.GateResults)
	assert.Empty(t, report.GateResults)
	assert.Equal(t, report.Preserved, report.Skipped)
	assert.Equal(t, len(report.Skipped), report.SkippedCount)

	payload := report.CLIAuditMap()
	assert.Equal(t, string(PurgeModeDryRun), payload["mode"])
	assert.Equal(t, true, payload["dry_run"])
	assert.Contains(t, payload, "preserved")
	assert.Contains(t, payload, "candidates")
	assert.Contains(t, payload, "scrub_candidates")
	assert.Contains(t, payload, "purged")
	assert.Contains(t, payload, "skipped")
	assert.Contains(t, payload, "gate_results")
	assert.Equal(t, report.PreservedCount, payload["preserved_count"])
	assert.Equal(t, report.CandidatesCount, payload["candidates_count"])
	assert.Equal(t, report.ScrubCandidatesCount, payload["scrub_candidates_count"])
	assert.Equal(t, 0, payload["purged_count"])
	assert.Equal(t, report.SkippedCount, payload["skipped_count"])
}

func TestBuildLivePurgeReport_AuditTelemetryFields(t *testing.T) {
	t.Parallel()

	plan, err := DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "darwin",
		Vendors: []string{"cursor"},
	})
	require.NoError(t, err)

	gates := []GateResult{
		{Gate: 1, Name: GateNameProcessGroup, Passed: true, Detail: "pgid drained"},
		{Gate: 2, Name: GateNameOpenAgentFD, Passed: true},
		{Gate: 3, Name: GateNameWALStability, Passed: true},
		{Gate: 4, Name: GateNameLockProbe, Passed: true},
	}
	purged := []string{plan.Candidates[0]}
	scrubbed := []string{}
	if len(plan.ScrubCandidates) > 0 {
		scrubbed = []string{plan.ScrubCandidates[0]}
	}

	live := BuildLivePurgeReport(plan, LivePurgeOutcomes{
		GateResults: gates,
		Purged:      purged,
		Scrubbed:    scrubbed,
		Mutated:     true,
	})
	require.NotNil(t, live)

	assert.Equal(t, PurgeModeLive, live.Mode)
	assert.False(t, live.DryRun)
	assert.True(t, live.Mutated)
	assert.True(t, live.GatesPassed)
	assert.Equal(t, purged, live.Purged)
	assert.Equal(t, len(purged), live.PurgedCount)
	assert.Equal(t, scrubbed, live.Scrubbed)
	assert.Equal(t, len(scrubbed), live.ScrubbedCount)
	assert.Equal(t, plan.Preserved, live.Preserved)
	assert.Equal(t, plan.Preserved, live.Skipped)
	assert.Equal(t, len(live.Skipped), live.SkippedCount)
	assert.Equal(t, gates, live.GateResults)
	assert.Equal(t, plan.PreservedCount, live.PreservedCount)
	assert.Equal(t, plan.CandidatesCount, live.CandidatesCount)
	assert.Equal(t, plan.ScrubCandidatesCount, live.ScrubCandidatesCount)

	payload := live.CLIAuditMap()
	assert.Equal(t, string(PurgeModeLive), payload["mode"])
	assert.Equal(t, false, payload["dry_run"])
	assert.Equal(t, true, payload["mutated"])
	assert.Equal(t, true, payload["gates_passed"])
	assert.Equal(t, purged, payload["purged"])
	assert.Equal(t, plan.Preserved, payload["skipped"])
	assert.Equal(t, gates, payload["gate_results"])
	assert.Equal(t, len(purged), payload["purged_count"])
	assert.Equal(t, len(plan.Preserved), payload["skipped_count"])
}

func TestBuildLivePurgeReport_GateFailureBlocksMutationTelemetry(t *testing.T) {
	t.Parallel()

	plan, err := DryRunPlan(DryRunOptions{
		Home:    t.TempDir(),
		GOOS:    "linux",
		Vendors: []string{"claude"},
	})
	require.NoError(t, err)

	gates := []GateResult{
		{Gate: 1, Name: GateNameProcessGroup, Passed: true},
		{Gate: 2, Name: GateNameOpenAgentFD, Passed: false, Detail: "open FD under target"},
		{Gate: 3, Name: GateNameWALStability, Passed: true},
		{Gate: 4, Name: GateNameLockProbe, Passed: true},
	}
	live := BuildLivePurgeReport(plan, LivePurgeOutcomes{
		GateResults: gates,
		Purged:      nil,
		Mutated:     false,
	})
	require.NotNil(t, live)
	assert.False(t, live.GatesPassed)
	assert.False(t, live.Mutated)
	assert.Empty(t, live.Purged)
	assert.Equal(t, 0, live.PurgedCount)
	assert.Equal(t, plan.Preserved, live.Skipped)
}

func TestVendorPurgeTelemetry_NilReceiversAndEmptyGates(t *testing.T) {
	t.Parallel()

	liveNilPlan := BuildLivePurgeReport(nil, LivePurgeOutcomes{})
	require.NotNil(t, liveNilPlan)
	assert.Equal(t, PurgeModeLive, liveNilPlan.Mode)
	assert.Empty(t, liveNilPlan.GateResults)
	assert.Empty(t, liveNilPlan.Purged)

	var nilDry *DryRunReport
	dryMap := nilDry.CLIAuditMap()
	assert.Equal(t, string(PurgeModeDryRun), dryMap["mode"])
	assert.Equal(t, true, dryMap["dry_run"])

	var nilLive *LivePurgeReport
	liveMap := nilLive.CLIAuditMap()
	assert.Equal(t, string(PurgeModeLive), liveMap["mode"])
	assert.Equal(t, false, liveMap["dry_run"])
	assert.Equal(t, false, liveMap["gates_passed"])

	assert.False(t, allGatesPassed(nil))
	assert.Empty(t, nonNilGateResults(nil))
}
