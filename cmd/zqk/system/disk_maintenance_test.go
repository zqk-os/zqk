package system

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/diskmaint"
)

func sampleDiskMaintenanceReport() *diskmaint.Report {
	const gib = int64(1 << 30)
	return &diskmaint.Report{
		DryRun: true, VolumePath: "/vol", TotalBytes: 100 * gib, FreeBefore: 8 * gib, FreeAfter: 9 * gib,
		ThresholdBytes: 20 * gib, Level: 2, ReclaimedBytes: gib,
		Limits: &diskmaint.Level{CacheMaxAge: 48 * time.Hour, ScratchMaxAge: 6 * time.Hour},
		Categories: []diskmaint.CategoryResult{
			{Category: diskmaint.CategoryGoBuildCache, Target: "/cache/go-build", Entries: 12, Bytes: gib / 2},
			{Category: diskmaint.CategoryWorktrees, Target: "/repo", Entries: 1, Bytes: gib / 2,
				Removals: []diskmaint.Removal{{Path: "/wt/ATK-1", Bytes: gib / 2, Task: "ATK-1", Branch: "agent/ATK-1"}},
				Skipped: []diskmaint.Skip{
					{Path: "/repo", Reason: diskmaint.SkipPrimaryCheckout},
					{Path: "/wt/ATK-2", Reason: diskmaint.SkipDirty, Detail: "M a.go"},
					{Path: "/wt/ATK-3", Reason: diskmaint.SkipDirty},
				}},
		},
		StillLow: true, Alert: "ALERT: free space on /vol would be 9.0 GiB after maintenance",
	}
}

func TestRenderDiskMaintenance_DryRunPlan(t *testing.T) {
	var out bytes.Buffer
	renderDiskMaintenance(&out, sampleDiskMaintenanceReport(), false)
	text := out.String()
	for _, want := range []string{
		"Disk maintenance (dry run, nothing removed)",
		"Level 2: cache entries unused for 48h0m0s, scratch older than 6h0m0s",
		"go_build_cache /cache/go-build",
		"- /wt/ATK-1 (512MiB) task ATK-1, branch agent/ATK-1",
		"kept: dirty 2, primary_checkout 1",
		"Would reclaim 1.0GiB; free after 9.0GiB",
		"ALERT: free space",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	out.Reset()
	renderDiskMaintenance(&out, sampleDiskMaintenanceReport(), true)
	if !strings.Contains(out.String(), "kept /wt/ATK-2: dirty M a.go") {
		t.Errorf("--verbose-skips must list each kept path:\n%s", out.String())
	}
}

func TestRenderDiskMaintenance_Interrupted(t *testing.T) {
	rep := sampleDiskMaintenanceReport()
	rep.Alert, rep.StillLow, rep.Interrupted = "", false, "context deadline exceeded"
	rep.Categories = append(rep.Categories, diskmaint.CategoryResult{Category: diskmaint.CategoryWorktrees, Error: "not run: context deadline exceeded"})
	var out bytes.Buffer
	renderDiskMaintenance(&out, rep, false)
	for _, want := range []string{"error: not run: context deadline exceeded", "Interrupted (context deadline exceeded)", "longer --timeout"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if diskMaintenanceStatus(rep) != "interrupted" {
		t.Errorf("status = %q, want interrupted", diskMaintenanceStatus(rep))
	}
}

func TestRenderDiskMaintenance_AboveThreshold(t *testing.T) {
	var out bytes.Buffer
	renderDiskMaintenance(&out, &diskmaint.Report{VolumePath: "/vol", FreeBefore: 1 << 40, ThresholdBytes: 20 << 30}, false)
	if !strings.Contains(out.String(), "nothing to do") || diskMaintenanceStatus(&diskmaint.Report{StillLow: true}) != "low_space" {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}
