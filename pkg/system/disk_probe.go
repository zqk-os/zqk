// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	bytesPerKiB uint64 = 1024
	bytesPerMiB uint64 = bytesPerKiB * 1024
	bytesPerGiB uint64 = bytesPerMiB * 1024

	defaultDiskWarnGiB uint64 = 5
	defaultDiskFailGiB uint64 = 1

	percentScale float64 = 100.0

	// DiskStatusPass indicates available disk space meets or exceeds the warning threshold.
	DiskStatusPass = "PASS"
	// DiskStatusWarn indicates available disk space is below the warning threshold but at or above the fail threshold.
	DiskStatusWarn = "WARN"
	// DiskStatusFail indicates available disk space is below the fail threshold or the volume capacity is invalid.
	DiskStatusFail = "FAIL"

	diskRemediationWarn = "Free disk space with 'zqk system disk-maintenance' (preview with --dry-run; trims unused Go/golangci-lint cache entries, stale scratch, and ended merged agent worktrees); also prune unused container images."
	diskRemediationFail = "Critically low disk space; builds and swarm runs risk ENOSPC failure. Run 'zqk system disk-maintenance' and free host volume space before continuing; see docs/guides/DISK_MAINTENANCE_GUIDE.md."
	diskRemediationZero = "Verify the workspace path resides on a mounted, healthy filesystem with nonzero capacity."
)

// DiskSpaceThresholds defines the available-byte thresholds governing WARN and
// FAIL verdicts for workspace disk-space probes.
type DiskSpaceThresholds struct {
	WarnBelowBytes uint64 `json:"warn_below_bytes" yaml:"warn_below_bytes"`
	FailBelowBytes uint64 `json:"fail_below_bytes" yaml:"fail_below_bytes"`
}

// DefaultDiskSpaceThresholds returns the canonical workspace disk-space
// thresholds (WARN below 5 GiB, FAIL below 1 GiB).
func DefaultDiskSpaceThresholds() DiskSpaceThresholds {
	return DiskSpaceThresholds{
		WarnBelowBytes: defaultDiskWarnGiB * bytesPerGiB,
		FailBelowBytes: defaultDiskFailGiB * bytesPerGiB,
	}
}

// DiskSpaceReport captures the evaluated volume capacity and diagnostic status
// for a probed workspace path.
type DiskSpaceReport struct {
	Path           string  `json:"path" yaml:"path"`
	TotalBytes     uint64  `json:"total_bytes" yaml:"total_bytes"`
	AvailableBytes uint64  `json:"available_bytes" yaml:"available_bytes"`
	UsedPercent    float64 `json:"used_percent" yaml:"used_percent"`
	Status         string  `json:"status" yaml:"status"`
	Detail         string  `json:"detail" yaml:"detail"`
	Remediation    string  `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// ProbeDiskSpace inspects the volume backing path and evaluates its available
// capacity against thresholds.
func ProbeDiskSpace(path string, thresholds DiskSpaceThresholds) (DiskSpaceReport, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return DiskSpaceReport{}, errors.New("disk space probe path must not be empty")
	}
	cleanPath := filepath.Clean(trimmed)
	if _, err := fileutil.Stat(cleanPath); err != nil {
		return DiskSpaceReport{}, fmt.Errorf("stat disk probe path %q: %w", cleanPath, err)
	}

	totalBytes, availBytes, err := statVolumeBytes(cleanPath)
	if err != nil {
		return DiskSpaceReport{}, fmt.Errorf("probe disk space for %q: %w", cleanPath, err)
	}
	return EvaluateDiskSpace(cleanPath, totalBytes, availBytes, thresholds), nil
}

// EvaluateDiskSpace deterministically classifies volume capacity against
// thresholds without performing filesystem I/O.
func EvaluateDiskSpace(path string, totalBytes, availBytes uint64, thresholds DiskSpaceThresholds) DiskSpaceReport {
	report := DiskSpaceReport{
		Path:           path,
		TotalBytes:     totalBytes,
		AvailableBytes: availBytes,
	}

	if totalBytes == 0 {
		report.Status = DiskStatusFail
		report.Detail = fmt.Sprintf("volume for %q reported 0 total bytes", path)
		report.Remediation = diskRemediationZero
		return report
	}

	effectiveAvail := min(availBytes, totalBytes)
	usedBytes := totalBytes - effectiveAvail
	report.UsedPercent = (float64(usedBytes) / float64(totalBytes)) * percentScale

	switch {
	case availBytes < thresholds.FailBelowBytes:
		report.Status = DiskStatusFail
		report.Detail = fmt.Sprintf(
			"available disk space %s is below fail threshold %s (total %s, %.1f%% used)",
			strutil.FormatBytesGiB(availBytes),
			strutil.FormatBytesGiB(thresholds.FailBelowBytes),
			strutil.FormatBytesGiB(totalBytes),
			report.UsedPercent,
		)
		report.Remediation = diskRemediationFail
	case availBytes < thresholds.WarnBelowBytes:
		report.Status = DiskStatusWarn
		report.Detail = fmt.Sprintf(
			"available disk space %s is below warn threshold %s (total %s, %.1f%% used)",
			strutil.FormatBytesGiB(availBytes),
			strutil.FormatBytesGiB(thresholds.WarnBelowBytes),
			strutil.FormatBytesGiB(totalBytes),
			report.UsedPercent,
		)
		report.Remediation = diskRemediationWarn
	default:
		report.Status = DiskStatusPass
		report.Detail = fmt.Sprintf(
			"available disk space %s of %s (%.1f%% used)",
			strutil.FormatBytesGiB(availBytes),
			strutil.FormatBytesGiB(totalBytes),
			report.UsedPercent,
		)
	}

	return report
}
