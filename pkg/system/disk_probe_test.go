// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"math"
	"path/filepath"
	"testing"
)

func TestDefaultDiskSpaceThresholds(t *testing.T) {
	t.Parallel()

	got := DefaultDiskSpaceThresholds()
	wantWarn := uint64(5) * bytesPerGiB
	wantFail := uint64(1) * bytesPerGiB

	if got.WarnBelowBytes != wantWarn {
		t.Fatalf("WarnBelowBytes = %d, want %d", got.WarnBelowBytes, wantWarn)
	}
	if got.FailBelowBytes != wantFail {
		t.Fatalf("FailBelowBytes = %d, want %d", got.FailBelowBytes, wantFail)
	}
}

func TestEvaluateDiskSpace(t *testing.T) {
	t.Parallel()

	defaults := DefaultDiskSpaceThresholds()
	const (
		total100GiB = 100 * bytesPerGiB
		avail50GiB  = 50 * bytesPerGiB
		avail5GiB   = 5 * bytesPerGiB
		avail3GiB   = 3 * bytesPerGiB
		avail1GiB   = 1 * bytesPerGiB
		avail512MiB = 512 * bytesPerMiB
	)

	tests := []struct {
		name            string
		path            string
		totalBytes      uint64
		availBytes      uint64
		thresholds      DiskSpaceThresholds
		wantStatus      string
		wantUsedPercent float64
		wantRemediation bool
	}{
		{
			name:            "pass_well_above_warn_threshold",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      avail50GiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusPass,
			wantUsedPercent: 50.0,
			wantRemediation: false,
		},
		{
			name:            "pass_exactly_at_warn_threshold",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      avail5GiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusPass,
			wantUsedPercent: 95.0,
			wantRemediation: false,
		},
		{
			name:            "warn_between_fail_and_warn_thresholds",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      avail3GiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusWarn,
			wantUsedPercent: 97.0,
			wantRemediation: true,
		},
		{
			name:            "warn_exactly_at_fail_threshold",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      avail1GiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusWarn,
			wantUsedPercent: 99.0,
			wantRemediation: true,
		},
		{
			name:            "fail_below_fail_threshold",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      avail512MiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusFail,
			wantUsedPercent: 99.5,
			wantRemediation: true,
		},
		{
			name:            "fail_zero_available_bytes",
			path:            "/workspace",
			totalBytes:      total100GiB,
			availBytes:      0,
			thresholds:      defaults,
			wantStatus:      DiskStatusFail,
			wantUsedPercent: 100.0,
			wantRemediation: true,
		},
		{
			name:            "fail_zero_total_defensive_boundary",
			path:            "/workspace",
			totalBytes:      0,
			availBytes:      0,
			thresholds:      defaults,
			wantStatus:      DiskStatusFail,
			wantUsedPercent: 0.0,
			wantRemediation: true,
		},
		{
			name:            "defensive_avail_exceeds_total_clamps_used_percent",
			path:            "/workspace",
			totalBytes:      avail5GiB,
			availBytes:      avail50GiB,
			thresholds:      defaults,
			wantStatus:      DiskStatusPass,
			wantUsedPercent: 0.0,
			wantRemediation: false,
		},
		{
			name:       "custom_thresholds_warn",
			path:       "/custom",
			totalBytes: total100GiB,
			availBytes: 15 * bytesPerGiB,
			thresholds: DiskSpaceThresholds{
				WarnBelowBytes: 20 * bytesPerGiB,
				FailBelowBytes: 10 * bytesPerGiB,
			},
			wantStatus:      DiskStatusWarn,
			wantUsedPercent: 85.0,
			wantRemediation: true,
		},
		{
			name:       "custom_thresholds_fail",
			path:       "/custom",
			totalBytes: total100GiB,
			availBytes: 8 * bytesPerGiB,
			thresholds: DiskSpaceThresholds{
				WarnBelowBytes: 20 * bytesPerGiB,
				FailBelowBytes: 10 * bytesPerGiB,
			},
			wantStatus:      DiskStatusFail,
			wantUsedPercent: 92.0,
			wantRemediation: true,
		},
		{
			name:       "custom_thresholds_inverted_fails_closed",
			path:       "/custom",
			totalBytes: total100GiB,
			availBytes: 8 * bytesPerGiB,
			thresholds: DiskSpaceThresholds{
				WarnBelowBytes: 5 * bytesPerGiB,
				FailBelowBytes: 10 * bytesPerGiB,
			},
			wantStatus:      DiskStatusFail,
			wantUsedPercent: 92.0,
			wantRemediation: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := EvaluateDiskSpace(tc.path, tc.totalBytes, tc.availBytes, tc.thresholds)
			if got.Path != tc.path {
				t.Errorf("Path = %q, want %q", got.Path, tc.path)
			}
			if got.TotalBytes != tc.totalBytes {
				t.Errorf("TotalBytes = %d, want %d", got.TotalBytes, tc.totalBytes)
			}
			if got.AvailableBytes != tc.availBytes {
				t.Errorf("AvailableBytes = %d, want %d", got.AvailableBytes, tc.availBytes)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q (detail: %s)", got.Status, tc.wantStatus, got.Detail)
			}
			if math.IsNaN(got.UsedPercent) || math.IsInf(got.UsedPercent, 0) {
				t.Fatalf("UsedPercent is invalid: %v", got.UsedPercent)
			}
			if math.Abs(got.UsedPercent-tc.wantUsedPercent) > 1e-6 {
				t.Errorf("UsedPercent = %f, want %f", got.UsedPercent, tc.wantUsedPercent)
			}
			if got.Detail == "" {
				t.Errorf("Detail must not be empty")
			}
			if tc.wantRemediation && got.Remediation == "" {
				t.Errorf("Remediation expected for status %q, got empty", got.Status)
			}
			if !tc.wantRemediation && got.Remediation != "" {
				t.Errorf("Remediation should be empty for status %q, got %q", got.Status, got.Remediation)
			}
		})
	}
}

func TestProbeDiskSpaceLive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	report, err := ProbeDiskSpace(dir, DefaultDiskSpaceThresholds())
	if err != nil {
		t.Fatalf("ProbeDiskSpace(%q) returned unexpected error: %v", dir, err)
	}
	if report.TotalBytes == 0 {
		t.Errorf("TotalBytes = 0, want > 0")
	}
	if report.AvailableBytes > report.TotalBytes {
		t.Errorf("AvailableBytes (%d) > TotalBytes (%d)", report.AvailableBytes, report.TotalBytes)
	}
	if report.UsedPercent < 0 || report.UsedPercent > percentScale {
		t.Errorf("UsedPercent = %f, want within [0, 100]", report.UsedPercent)
	}
	switch report.Status {
	case DiskStatusPass, DiskStatusWarn, DiskStatusFail:
	default:
		t.Errorf("Status = %q, want one of PASS, WARN, FAIL", report.Status)
	}
	if report.Detail == "" {
		t.Errorf("Detail must not be empty")
	}
}

func TestProbeDiskSpaceInvalidPaths(t *testing.T) {
	t.Parallel()

	nonExistent := filepath.Join(t.TempDir(), "does-not-exist-subdir")
	cases := []struct {
		name string
		path string
	}{
		{name: "empty_path", path: ""},
		{name: "whitespace_path", path: "   \t\n  "},
		{name: "non_existent_path", path: nonExistent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := ProbeDiskSpace(tc.path, DefaultDiskSpaceThresholds()); err == nil {
				t.Fatalf("ProbeDiskSpace(%q) expected error, got nil", tc.path)
			}
		})
	}
}
