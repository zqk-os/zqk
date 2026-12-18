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
)

const (
	vendorPurgeStatusOK              = "ok"
	errVendorPurgeLiveNotEnabled     = "live vendor purge is not enabled; pass --dry-run to list preserved vs candidate paths"
	errVendorPurgeUnsupportedOSScope = "unsupported --os %q (allowed: darwin, linux, or empty for host GOOS)"
	vendorPurgeNeverUnlinkWarning    = "Do not unlink OAuth, MCP, credential, or settings paths listed under preserved."
	vendorPurgeClaudeHeadlessHint    = "Prefer --no-session-persistence when spawning headless Claude workers."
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

		payload := vendorPurgeAuditPayload(report.CLIAuditMap())
		return cli.FormatOutput(cmd, payload)
	})(cmd, args)
}

// vendorPurgeAuditPayload merges shared preserved-vs-purged audit telemetry with
// operator guidance fields. Used for dry-run today; live mode reuses the same shape
// via cleanup.LivePurgeReport.CLIAuditMap once mutation is enabled.
func vendorPurgeAuditPayload(audit map[string]any) map[string]any {
	payload := make(map[string]any, len(audit)+3)
	for k, v := range audit {
		payload[k] = v
	}
	payload["status"] = vendorPurgeStatusOK
	payload["never_unlink_warning"] = vendorPurgeNeverUnlinkWarning
	payload["claude_headless_hint"] = vendorPurgeClaudeHeadlessHint
	return payload
}
