package mcp

import (
	"bytes"
	"strings"
	"testing"

	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
)

func requireContains(t *testing.T, output string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
}

func TestReleaseCoverageRenderDoctorHuman(t *testing.T) {
	var out bytes.Buffer
	if err := renderDoctorHuman(&out, &mcppkg.DoctorReport{
		OK:              true,
		Host:            "cursor",
		ProjectRoot:     "/workspace",
		ConfigPath:      "/workspace/.cursor/mcp.json",
		ServerKey:       "zqk",
		ToolCount:       18,
		SchemaBytes:     2048,
		EstimatedTokens: 512,
		Checks: []mcppkg.DoctorCheck{
			{Name: "config", Status: "pass", Detail: "config is project local"},
			{Name: "server", Status: "fail", Detail: "server missing"},
		},
		Probes: []mcppkg.DoctorProbeResult{
			{ProbeIndex: 1, OK: true, DurationMS: 12, ToolCount: 18, SchemaBytes: 2048, EstimatedTokens: 512, ServerName: "zqk", ServerVersion: "0.15.2"},
			{ProbeIndex: 2, Skipped: true, Error: "probe disabled"},
			{ProbeIndex: 3, DurationMS: 30, Error: "handshake timeout"},
		},
		CrossRootAudit: mcppkg.DoctorCrossRootAudit{
			ForeignProjectPins: []mcppkg.DoctorPinEntry{{Label: "cursor", Path: "/other/mcp.json", PinnedRoot: "/other"}},
			HostGlobalPins: []mcppkg.DoctorPinEntry{
				{Label: "global-match", Path: "/home/mcp.json", PinnedRoot: "/workspace", Matches: true},
				{Label: "global-other", Path: "/home/other.json", PinnedRoot: "/elsewhere"},
			},
		},
	}); err != nil {
		t.Fatalf("renderDoctorHuman failed: %v", err)
	}
	requireContains(t, out.String(),
		"MCP Doctor [PASS] host=cursor root=/workspace",
		"Config: /workspace/.cursor/mcp.json (server=zqk)",
		"Tools: 18 (schema_bytes=2048, estimated_tokens=~512)",
		"[PASS] config",
		"[FAIL] server",
		"[PASS] probe #1: 12ms",
		"[SKIP] probe #2: probe disabled",
		"[FAIL] probe #3: 30ms, error=handshake timeout",
		"Foreign Project Pins:",
		"[FAIL] cursor (/other/mcp.json) -> /other",
		"Host-Global Pins:",
		"[MATCH] global-match",
		"[OTHER] global-other",
	)

	out.Reset()
	if err := renderDoctorHuman(&out, &mcppkg.DoctorReport{
		OK:   false,
		Host: "claude",
		SideEffects: &mcppkg.DoctorSideEffectsReport{
			Command:        []string{"zqk", "mcp", "doctor"},
			ExitCode:       1,
			WatchedConfigs: 2,
			CommandError:   "command failed",
			Changes: []mcppkg.DoctorSideEffectChange{
				{ChangeType: "modified", Path: "/home/.cursor/mcp.json", Label: "cursor"},
			},
		},
	}); err != nil {
		t.Fatalf("renderDoctorHuman(side-effects) failed: %v", err)
	}
	requireContains(t, out.String(),
		"MCP Doctor [FAIL] host=claude",
		`Side-Effects Guard: cmd="zqk mcp doctor" exit=1 watched=2 changes=1`,
		"[FAIL] command error: command failed",
		"[FAIL] modified /home/.cursor/mcp.json (cursor)",
	)
	if strings.Contains(out.String(), "Checks:") {
		t.Errorf("side-effects report should return before checks:\n%s", out.String())
	}

	out.Reset()
	if err := renderDoctorHuman(&out, &mcppkg.DoctorReport{
		OK: true,
		SideEffects: &mcppkg.DoctorSideEffectsReport{
			Command:        []string{"true"},
			WatchedConfigs: 1,
		},
	}); err != nil {
		t.Fatalf("renderDoctorHuman(clean side-effects) failed: %v", err)
	}
	requireContains(t, out.String(), "[PASS] zero host-global config mutations detected")
}

func TestReleaseCoverageRenderPruneHuman(t *testing.T) {
	var out bytes.Buffer
	if err := renderPruneHuman(&out, &mcppkg.PruneReport{ScannedFiles: 3}); err != nil {
		t.Fatalf("renderPruneHuman(empty) failed: %v", err)
	}
	requireContains(t, out.String(),
		"MCP Prune [APPLY] scope=workspace scanned=3 pruned=0",
		"No stale ZQK-managed MCP entries found.",
	)

	out.Reset()
	entry := mcppkg.PrunedEntry{
		ConfigLabel: "cursor",
		ConfigPath:  "/workspace/.cursor/mcp.json",
		ServerKey:   "zqk",
		PinnedRoot:  "/missing",
		Reason:      "pinned root missing",
	}
	if err := renderPruneHuman(&out, &mcppkg.PruneReport{
		DryRun:       true,
		Global:       true,
		ScannedFiles: 2,
		PrunedCount:  1,
		Pruned:       []mcppkg.PrunedEntry{entry},
	}); err != nil {
		t.Fatalf("renderPruneHuman(dry-run) failed: %v", err)
	}
	requireContains(t, out.String(),
		"MCP Prune [DRY-RUN] scope=global scanned=2 pruned=1",
		"[WOULD PRUNE] cursor (/workspace/.cursor/mcp.json) key=zqk pinned_root=/missing (pinned root missing)",
	)

	out.Reset()
	if err := renderPruneHuman(&out, &mcppkg.PruneReport{PrunedCount: 1, Pruned: []mcppkg.PrunedEntry{entry}}); err != nil {
		t.Fatalf("renderPruneHuman(apply) failed: %v", err)
	}
	requireContains(t, out.String(), "[PRUNED] cursor")
}
