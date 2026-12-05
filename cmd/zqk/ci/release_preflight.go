// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ci

import (
	"strings"

	"github.com/spf13/cobra"

	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/releasegate"
)

const (
	flagVersion  = "version"
	flagRepoRoot = "repo-root"
	flagSkipGit  = "skip-git"
)

func newReleasePreflightCmd() *cobra.Command {
	cmd := bldr.NewCiReleasePreflightCommandBuilder()
	cli.BindAsyncProgress(cmd, runReleasePreflight)
	return cmd
}

func runReleasePreflight(cmd *cobra.Command, _ []string) error {
	repoRoot, _ := cmd.Flags().GetString(flagRepoRoot)
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		resolved, err := resolveStudioRoot()
		if err != nil {
			return err
		}
		repoRoot = resolved
	}

	version, _ := cmd.Flags().GetString(flagVersion)
	skipGit, _ := cmd.Flags().GetBool(flagSkipGit)

	report, runErr := releasegate.RunPreflight(releasegate.PreflightOptions{
		ProjectRoot:          repoRoot,
		Version:              strings.TrimSpace(version),
		RequireCleanWorktree: !skipGit,
	})

	if report != nil {
		if writeErr := writePreflightReport(cmd, report); writeErr != nil {
			return writeErr
		}
	}

	if runErr != nil {
		return errfmt.Errorf("release pre-flight failed: %w", runErr)
	}
	if report == nil || !report.Passed {
		summary := "blocking pre-flight checks failed"
		if report != nil && strings.TrimSpace(report.Summary) != "" {
			summary = report.Summary
		}
		return errfmt.Errorf("release pre-flight failed: %s", summary)
	}

	return nil
}

func writePreflightReport(cmd *cobra.Command, report *releasegate.PreflightReport) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, report)
	}
	return cli.WriteOutput(cmd, []byte(releasegate.FormatPreflightReport(report)))
}
