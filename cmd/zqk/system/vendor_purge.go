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
	errVendorPurgeLiveNotEnabled     = "live vendor purge is not enabled; pass --dry-run to list preserved vs candidate paths"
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
		if !dryRun {
			return errfmt.Errorf("%s", errVendorPurgeLiveNotEnabled)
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

		report, err := cleanup.DryRunPlan(cleanup.DryRunOptions{
			Home:    home,
			GOOS:    goos,
			Vendors: vendors,
		})
		if err != nil {
			return errfmt.Newf("vendor-purge dry-run").Wrap(err)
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
	})(cmd, args)
}
