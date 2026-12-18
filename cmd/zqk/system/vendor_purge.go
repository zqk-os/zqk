// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cleanup"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	vendorPurgeStatusOK              = "ok"
	vendorPurgeModeDryRun            = "dry_run"
	vendorPurgeModeLive              = "live"
	errVendorPurgeConfirmRequired    = "live vendor purge requires --confirm (with --execute or --dry-run=false)"
	errVendorPurgeUnsupportedOSScope = "unsupported --os %q (allowed: darwin, linux, or empty for host GOOS)"
)

// NewVendorPurgeCmd creates the system vendor-purge command.
// Spec: .zqk/cli/specs/system/vendor_purge_command.yaml
func NewVendorPurgeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemVendorPurgeCommandBuilder()
	cmd.RunE = runVendorPurge
	return cmd
}

func runVendorPurge(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, _ *cli.Processor) error {
		dryRun, err := cmd.Flags().GetBool("dry-run")
		if err != nil {
			return err
		}
		execute, err := cmd.Flags().GetBool("execute")
		if err != nil {
			return err
		}
		confirm, err := cmd.Flags().GetBool("confirm")
		if err != nil {
			return err
		}
		if execute {
			dryRun = false
		}

		vendors, err := cmd.Flags().GetStringArray("vendor")
		if err != nil {
			return err
		}
		goos, err := cmd.Flags().GetString("os")
		if err != nil {
			return err
		}
		if goos != "" && goos != "darwin" && goos != "linux" {
			return errfmt.Errorf(errVendorPurgeUnsupportedOSScope, goos)
		}
		home, err := cmd.Flags().GetString("home")
		if err != nil {
			return err
		}

		if dryRun {
			report, planErr := cleanup.DryRunPlan(cleanup.DryRunOptions{
				Home:    home,
				GOOS:    goos,
				Vendors: vendors,
			})
			if planErr != nil {
				return errfmt.Newf("vendor-purge dry-run").Wrap(planErr)
			}
			payload := map[string]any{
				"status":                 vendorPurgeStatusOK,
				"mode":                   vendorPurgeModeDryRun,
				"dry_run":                report.DryRun,
				"vendors":                report.Vendors,
				"goos":                   report.GOOS,
				"home":                   report.Home,
				"preserved":              report.Preserved,
				"candidates":             report.Candidates,
				"scrub_candidates":       report.ScrubCandidates,
				objects.FieldKeyEntries:  report.Classifications,
				"preserved_count":        len(report.Preserved),
				"candidates_count":       len(report.Candidates),
				"scrub_candidates_count": len(report.ScrubCandidates),
				"never_unlink_warning":   "Do not unlink OAuth, MCP, credential, or settings paths listed under preserved.",
				"claude_headless_hint":   "Prefer --no-session-persistence when spawning headless Claude workers.",
			}
			return cli.FormatOutput(cmd, payload)
		}

		if !confirm {
			return errfmt.Errorf("%s", errVendorPurgeConfirmRequired)
		}

		liveReport, liveErr := cleanup.LivePurge(cmd.Context(), cleanup.LivePurgeOptions{
			Home:    home,
			GOOS:    goos,
			Vendors: vendors,
		})
		if liveErr != nil {
			return errfmt.Newf("vendor-purge live").Wrap(liveErr)
		}
		payload := map[string]any{
			"status":                 vendorPurgeStatusOK,
			"mode":                   vendorPurgeModeLive,
			"dry_run":                liveReport.DryRun,
			"vendors":                liveReport.Vendors,
			"goos":                   liveReport.GOOS,
			"home":                   liveReport.Home,
			"preserved":              liveReport.Preserved,
			"candidates":             liveReport.Candidates,
			"scrub_candidates":       liveReport.ScrubCandidates,
			"purged":                 liveReport.Purged,
			"scrubbed":               liveReport.Scrubbed,
			"preserved_count":        len(liveReport.Preserved),
			"candidates_count":       len(liveReport.Candidates),
			"scrub_candidates_count": len(liveReport.ScrubCandidates),
			"purged_count":           len(liveReport.Purged),
			"scrubbed_count":         len(liveReport.Scrubbed),
			"never_unlink_warning":   "Do not unlink OAuth, MCP, credential, or settings paths listed under preserved.",
			"claude_headless_hint":   "Prefer --no-session-persistence when spawning headless Claude workers.",
		}
		return cli.FormatOutput(cmd, payload)
	})(cmd, args)
}
