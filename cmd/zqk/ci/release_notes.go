// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ci

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/releasegate"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagFrom             = "from"
	flagTo               = "to"
	flagDate             = "date"
	flagOutput           = "output"
	flagDryRun           = "dry-run"
	flagForce            = "force"
	flagStripInternalIDs = "strip-internal-ids"

	defaultReleasesSubdir = "docs/releases"
)

type releaseNotesCLIOutput struct {
	*releasegate.ReleaseNotesDraft
	OutputPath string `json:"output_path,omitempty" yaml:"output_path,omitempty"`
	DryRun     bool   `json:"dry_run" yaml:"dry_run"`
	Written    bool   `json:"written" yaml:"written"`
}

func newReleaseNotesCmd() *cobra.Command {
	cmd := bldr.NewCiReleaseNotesCommandBuilder()
	cli.BindAsyncProgress(cmd, runReleaseNotes)
	return cmd
}

func resolveRepoRootFlag(cmd *cobra.Command) (string, error) {
	var f clipkg.FlagBag
	repoRoot := f.StringTrimmed(cmd, flagRepoRoot)
	if err := f.Err(); err != nil {
		return "", err
	}
	if repoRoot != "" {
		return repoRoot, nil
	}
	return resolveStudioRoot()
}

func runReleaseNotes(cmd *cobra.Command, _ []string) error {
	repoRoot, err := resolveRepoRootFlag(cmd)
	if err != nil {
		return err
	}

	if err := ensureGitRepoWithCommit(repoRoot, "ci release-notes"); err != nil {
		return errfmt.Errorf("release notes synthesis failed: %w", err)
	}

	var f clipkg.FlagBag
	version := f.StringTrimmed(cmd, flagVersion)
	fromRef := f.StringTrimmed(cmd, flagFrom)
	toRef := f.StringTrimmed(cmd, flagTo)
	dateOverride := f.StringTrimmed(cmd, flagDate)
	outputFlag := f.String(cmd, flagOutput)
	dryRun := f.Bool(cmd, flagDryRun)
	force := f.Bool(cmd, flagForce)
	stripInternalIDs := f.Bool(cmd, flagStripInternalIDs)
	if err := f.Err(); err != nil {
		return errfmt.Errorf("release notes synthesis failed: %w", err)
	}

	draft, err := releasegate.SynthesizeReleaseNotes(releasegate.ReleaseNotesSynthOptions{
		RepoRoot:         repoRoot,
		Version:          version,
		FromRef:          fromRef,
		ToRef:            toRef,
		Date:             dateOverride,
		StripInternalIDs: stripInternalIDs,
	})
	if err != nil {
		return errfmt.Errorf("release notes synthesis failed: %w", err)
	}

	outPath := resolveReleaseNotesOutputPath(repoRoot, draft.Version, outputFlag)
	written := false

	if !dryRun {
		if fileutil.Exists(outPath) && !force {
			return errfmt.Errorf("release notes synthesis failed: output file %s already exists (pass --force to overwrite or --dry-run to preview)", outPath)
		}
		if err := fileutil.MkdirAll(filepath.Dir(outPath), paths.DirPerm755); err != nil {
			return errfmt.Errorf("release notes synthesis failed: create output directory: %w", err)
		}
		if err := fileutil.WriteFileAtomic(outPath, []byte(draft.Markdown), paths.FilePerm644); err != nil {
			return errfmt.Errorf("release notes synthesis failed: write %s: %w", outPath, err)
		}
		written = true
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		payload := releaseNotesCLIOutput{
			ReleaseNotesDraft: draft,
			OutputPath:        outPath,
			DryRun:            dryRun,
			Written:           written,
		}
		return writeReleaseNotesStructured(cmd, format, payload)
	}

	if dryRun {
		return writeReleaseNotesStdout(cmd, []byte(draft.Markdown))
	}

	msg := fmt.Sprintf("Synthesized release notes for %s (%s, %d commit(s)) -> %s\n", draft.Version, draft.CommitRange, draft.CommitCount, outPath)
	return writeReleaseNotesStdout(cmd, []byte(msg))
}

func writeReleaseNotesStructured(cmd *cobra.Command, format cli.OutputFormat, payload any) error {
	handler := cli.GetFormatHandler(format)
	if handler == nil {
		return errfmt.Errorf("unsupported output format: %s", format)
	}
	formatted, err := handler.Format(payload)
	if err != nil {
		return errfmt.Errorf("failed to format release notes output: %w", err)
	}
	return writeReleaseNotesStdout(cmd, formatted)
}

func writeReleaseNotesStdout(cmd *cobra.Command, data []byte) error {
	writer := cli.CommandOutputWriter(cmd, cmd.Context())
	_, err := writer.Write(data)
	return err
}

func resolveReleaseNotesOutputPath(repoRoot, version, outputFlag string) string {
	trimmed := strings.TrimSpace(outputFlag)
	if trimmed == "" {
		return filepath.Join(repoRoot, filepath.FromSlash(defaultReleasesSubdir), version+".md")
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	return filepath.Join(repoRoot, trimmed)
}
