// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package agentrules_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentrules"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDirectiveContent_UnknownHostReturnsEmpty(t *testing.T) {
	t.Parallel()

	assert.Empty(t, agentrules.DirectiveContent(agentrules.TargetHost("unknown")))
	assert.Empty(t, agentrules.DirectiveContent(agentrules.TargetHost("")))
	assert.Empty(t, agentrules.DirectiveContent(agentrules.HostAll))
}

func TestGenerateRules_EmptyProjectRootResolution(t *testing.T) {
	// Case A: working directory outside any .zqk project falls back to Getwd.
	noProjectDir := t.TempDir()
	t.Chdir(noProjectDir)

	res, err := agentrules.GenerateRules("", agentrules.RulesGenerateOptions{
		Hosts:  []string{"cursor"},
		DryRun: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".cursorrules"}, res.Written)
	assert.Contains(t, res.Previews, ".cursorrules")

	// Case B: working directory inside a .zqk project resolves nearest project root.
	projRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projRoot, paths.ProcessDir)))
	nested := filepath.Join(projRoot, "sub", "dir")
	require.NoError(t, fileutil.EnsureDir(nested))
	t.Chdir(nested)

	resNested, err := agentrules.GenerateRules("   ", agentrules.RulesGenerateOptions{
		Hosts:  []string{"cursor"},
		DryRun: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".cursorrules"}, resNested.Written)
}

func setupDirWithCursorRules(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dir, ".cursorrules"), []byte("existing")))
	return dir
}

func runRulesGenerateCmd(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	cmd := bldr.NewRulesGenerateCommandBuilder()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), buf))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestGenerateRules_DryRunExistingFilesAndUnknownHost(t *testing.T) {
	t.Parallel()

	tmpDir := setupDirWithCursorRules(t)

	// DryRun without Force marks existing as skipped and missing as written.
	res, err := agentrules.GenerateRules(tmpDir, agentrules.RulesGenerateOptions{
		Hosts:  []string{"cursor", "claude"},
		DryRun: true,
		Force:  false,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".cursorrules"}, res.Skipped)
	assert.Equal(t, []string{"CLAUDE.md"}, res.Written)
	assert.Len(t, res.Previews, 2)
	assert.NoFileExists(t, filepath.Join(tmpDir, "CLAUDE.md"))

	// DryRun with Force marks existing as written.
	resForce, err := agentrules.GenerateRules(tmpDir, agentrules.RulesGenerateOptions{
		Hosts:  []string{"cursor"},
		DryRun: true,
		Force:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".cursorrules"}, resForce.Written)
	assert.Empty(t, resForce.Skipped)

	// Unknown host produces empty result without error.
	resUnknown, err := agentrules.GenerateRules(tmpDir, agentrules.RulesGenerateOptions{
		Hosts: []string{"nonexistent-host"},
	})
	require.NoError(t, err)
	assert.Empty(t, resUnknown.Written)
	assert.Empty(t, resUnknown.Skipped)
}

func TestGenerateRules_FailClosedUnwritableTargets(t *testing.T) {
	t.Parallel()

	// Regular file at .agents blocks EnsureDir for .agents/AGENTS.md cross-platform.
	dirBlocked := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dirBlocked, ".agents"), []byte("blocker")))

	_, err := agentrules.GenerateRules(dirBlocked, agentrules.RulesGenerateOptions{
		Hosts: []string{"agents"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ensure directory")

	// Non-empty directory at .cursorrules blocks WriteSecureFile with Force=true cross-platform.
	fileBlocked := t.TempDir()
	cursorDir := filepath.Join(fileBlocked, ".cursorrules")
	require.NoError(t, fileutil.EnsureDir(cursorDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(cursorDir, "keep.txt"), []byte("keep")))

	_, err = agentrules.GenerateRules(fileBlocked, agentrules.RulesGenerateOptions{
		Hosts: []string{"cursor"},
		Force: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write directive file")
}

func TestRunRulesGenerate_DryRunSkippedAndErrorPaths(t *testing.T) {
	t.Parallel()

	tmpDir := setupDirWithCursorRules(t)

	// 1. Dry-run with one existing file and one new file covers both [WOULD WRITE] and [WOULD SKIP].
	dryOut, err := runRulesGenerateCmd(t, tmpDir, "--host", "cursor,claude", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, dryOut, "[WOULD WRITE]")
	assert.Contains(t, dryOut, "[WOULD SKIP]")
	assert.NoFileExists(t, filepath.Join(tmpDir, "CLAUDE.md"))

	// 2. Real run with one existing file and one new file covers both Wrote and Skipped branches.
	runOut, err := runRulesGenerateCmd(t, tmpDir, "--host", "cursor,claude")
	require.NoError(t, err)
	assert.Contains(t, runOut, "Wrote CLAUDE.md")
	assert.Contains(t, runOut, "Skipped .cursorrules")
	assert.FileExists(t, filepath.Join(tmpDir, "CLAUDE.md"))

	// 3. GenerateRules failure propagates cleanly through RunRulesGenerate.
	blockedDir := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blockedDir, ".agents"), []byte("blocker")))
	_, err = runRulesGenerateCmd(t, blockedDir, "--host", "agents")
	require.Error(t, err)
}

func TestRunRulesGenerate_MissingFlagsAndFallbackRoot(t *testing.T) {
	// Missing --host flag fails closed.
	cmdNoFlags := &cobra.Command{Use: "generate"}
	err := agentrules.RunRulesGenerate(cmdNoFlags, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--host")

	// Missing --dry-run flag fails closed.
	cmdOnlyHost := &cobra.Command{Use: "generate"}
	cmdOnlyHost.Flags().String("host", "cursor", "")
	err = agentrules.RunRulesGenerate(cmdOnlyHost, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--dry-run")

	// Missing --force flag fails closed.
	cmdNoForce := &cobra.Command{Use: "generate"}
	cmdNoForce.Flags().String("host", "cursor", "")
	cmdNoForce.Flags().Bool("dry-run", true, "")
	err = agentrules.RunRulesGenerate(cmdNoForce, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")

	// Fallback root resolution (no cli.SetContext, outside any .zqk project) uses Getwd safely with --dry-run.
	isolatedDir := t.TempDir()
	t.Chdir(isolatedDir)

	fallbackCmd := &cobra.Command{Use: "generate"}
	buf := &bytes.Buffer{}
	fallbackCmd.SetOut(buf)
	fallbackCmd.SetErr(buf)
	fallbackCmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), buf))
	fallbackCmd.Flags().String("host", "cursor", "")
	fallbackCmd.Flags().Bool("dry-run", true, "")
	fallbackCmd.Flags().Bool("force", false, "")
	fallbackCmd.Flags().String("format", "text", "")

	require.NoError(t, agentrules.RunRulesGenerate(fallbackCmd, nil))
	assert.Contains(t, buf.String(), "DRY-RUN")
	assert.NoFileExists(t, filepath.Join(isolatedDir, ".cursorrules"))
}

func TestWriteManifestFromDisk_FailClosedUnwritableTargets(t *testing.T) {
	t.Parallel()

	// Case 1: Regular file at .zqk blocks EnsureDir for manifest parent directory.
	dirBlocked := t.TempDir()
	rulesDir1 := filepath.Join(dirBlocked, ".cursor", "rules")
	require.NoError(t, fileutil.EnsureDir(rulesDir1))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(rulesDir1, "a.mdc"), []byte("# rule")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dirBlocked, paths.ProjectDataDir), []byte("blocker")))

	err := agentrules.WriteManifestFromDisk(dirBlocked, ".cursor/rules")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mkdir for manifest")

	// Case 2: Non-empty directory at ManifestPath blocks WriteSecureFile.
	fileBlocked := t.TempDir()
	rulesDir2 := filepath.Join(fileBlocked, ".cursor", "rules")
	require.NoError(t, fileutil.EnsureDir(rulesDir2))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(rulesDir2, "a.mdc"), []byte("# rule")))
	manifestDir := agentrules.ManifestPath(fileBlocked)
	require.NoError(t, fileutil.EnsureDir(manifestDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(manifestDir, "keep.txt"), []byte("keep")))

	err = agentrules.WriteManifestFromDisk(fileBlocked, ".cursor/rules")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write ")
}
