package tui

import (
	"strings"
	"testing"
)

func TestReleaseCoverageExtraFormatEventBadge(t *testing.T) {
	cases := map[string]string{
		"SYSTEM_CONFIG_CHANGE":    "⚡ CONFIG",
		" command_execution ":     "⚡ EXEC",
		"SCHEDULER_JOB_COMPLETED": "⚡ JOB_DONE",
		"OBJECT_CREATION":         "⚡ CREATE",
		"OBJECT_UPDATE":           "⚡ UPDATE",
		"OBJECT_DELETION":         "⚡ DELETE",
		"PROCESS_LIFECYCLE":       "⚡ PROC",
		"AGENT_INSTRUCTION":       "⚡ INSTR",
		"custom":                  "⚡ CUSTOM",
		"verylongcustomtype":      "⚡ VERYLONG",
	}
	for input, want := range cases {
		if got := FormatEventBadge(input); got != want {
			t.Errorf("FormatEventBadge(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestReleaseCoverageExtraRenderPMTab(t *testing.T) {
	model := &UIModel{
		Width:  60,
		Height: 45,
		BacklogSummary: PMBacklogSummary{
			Total: 9, Planned: 2, InProgress: 3, Blocked: 1, Done: 3, Claimed: 4,
		},
		PriorityPlans: []PMPlanRow{
			{ID: "PRI-1", Title: "First plan", Status: "in_progress", BLICount: 2},
			{ID: "PRI-2", Title: "Second plan", Status: "complete", Workstreams: []string{"core"}, BLICount: 1},
			{ID: "PRI-3", Title: "Third plan", Status: "done", Workstreams: []string{"pm", "qa"}, BLICount: 4},
			{ID: "PRI-4", Title: "Fourth plan", Status: "planned", BLICount: 5},
		},
		Blockers: []PMBlockerRow{
			{ID: "BLK-1", Title: "Low risk", Severity: "low", Status: "active"},
			{ID: "BLK-2", Title: "Medium risk", Severity: "medium", Status: "active"},
			{ID: "BLK-3", Title: "High risk", Severity: "high", Status: "open"},
			{ID: "BLK-4", Title: "Info risk", Severity: "info", Status: "open"},
		},
		RecentBacklog: []PMBacklogRow{
			{ID: "BLI-1", Title: "Work unit", Status: "in_progress", Priority: "P0", ClaimedBy: "agent"},
			{ID: "BLI-2", Title: "Done unit", Status: "done", Priority: "P1"},
			{ID: "BLI-3", Title: "Blocked unit", Status: "blocked", Priority: "P1", ClaimedBy: "<nil>"},
			{ID: "BLI-4", Title: "Planned unit", Status: "planned", Priority: "P2", ClaimedBy: "unassigned"},
			{ID: "BLI-5", Title: "Completed unit", Status: "completed", Priority: "P2"},
			{ID: "BLI-6", Title: "Ready unit", Status: "ready", Priority: "P3"},
			{ID: "BLI-7", Title: "Other unit", Status: "custom", Priority: "P3"},
		},
		TechnicalDebt: []PMDebtRow{
			{ID: "DEBT-1", Title: "Debt item", Category: "hygiene", Status: "identified", Priority: "medium"},
			{ID: "DEBT-2", Title: "Second debt", Category: "tests", Status: "identified", Priority: "low"},
			{ID: "DEBT-3", Title: "Third debt", Category: "docs", Status: "identified", Priority: "high"},
			{ID: "DEBT-4", Title: "Fourth debt", Category: "code", Status: "identified", Priority: "high"},
			{ID: "DEBT-5", Title: "Fifth debt", Category: "code", Status: "identified", Priority: "low"},
		},
		SelectedIndex: 3,
	}

	var b strings.Builder
	renderPMTab(&b, model)
	out := b.String()
	for _, want := range []string{
		"PM & Process Administration",
		"Continuous Autonomous Development",
		"BLI Pipeline (9)",
		"ACTIVE PRIORITY PLANS",
		"PRI-4",
		"ACTIVE RISKS & BLOCKERS",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("PM tab missing %q:\n%s", want, out)
		}
	}

	model.MissionTitle = "Release mission"
	model.Height = 20
	model.SelectedIndex = len(model.PriorityPlans) + 3
	model.SearchQuery = "risk"
	b.Reset()
	renderPMTab(&b, model)
	filtered := b.String()
	if !strings.Contains(filtered, "Release mission") {
		t.Errorf("PM tab missing mission title:\n%s", filtered)
	}
	if strings.Contains(filtered, "PRI-1") {
		t.Errorf("search query did not filter priority plans:\n%s", filtered)
	}
	if !strings.Contains(filtered, "BLK-") {
		t.Errorf("search query removed matching blockers:\n%s", filtered)
	}

	for _, selection := range []int{len(model.PriorityPlans) + len(model.Blockers) + 6, len(model.PriorityPlans) + len(model.Blockers) + len(model.RecentBacklog) + 4} {
		for _, height := range []int{20, 35, 45} {
			model.SearchQuery = ""
			model.SelectedIndex = selection
			model.Height = height
			b.Reset()
			renderPMTab(&b, model)
			rendered := b.String()
			if !strings.Contains(rendered, "RECENT WORK UNITS") || !strings.Contains(rendered, "TECHNICAL DEBT") {
				t.Errorf("selection %d height %d omitted backlog or debt sections:\n%s", selection, height, rendered)
			}
		}
	}
	if !strings.Contains(b.String(), "DEBT-5") {
		t.Errorf("selected debt row was not visible:\n%s", b.String())
	}

	empty := &UIModel{Width: 120, Height: 30}
	b.Reset()
	renderPMTab(&b, empty)
	if strings.Contains(b.String(), "ACTIVE PRIORITY PLANS") || strings.Contains(b.String(), "ACTIVE RISKS & BLOCKERS") {
		t.Errorf("empty PM tab rendered populated sections:\n%s", b.String())
	}
}
