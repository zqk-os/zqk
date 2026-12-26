// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSkillCoverage_FlagErrorBoundaries(t *testing.T) {
	t.Parallel()

	// readCommonSkillFlags missing --all and missing --format
	emptyCmd := &cobra.Command{Use: "test"}
	_, _, err := readCommonSkillFlags(emptyCmd)
	require.Error(t, err)

	onlyAllCmd := &cobra.Command{Use: "test"}
	onlyAllCmd.Flags().Bool("all", false, "")
	_, _, err = readCommonSkillFlags(onlyAllCmd)
	require.Error(t, err)

	// verify RunE flag error
	verCmd := newVerifyCmd()
	verCmd.ResetFlags()
	require.Error(t, verCmd.RunE(verCmd, nil))

	// seal RunE common flags error and version/issuer error
	sealCmd := newSealCmd()
	sealCmd.ResetFlags()
	require.Error(t, sealCmd.RunE(sealCmd, nil))

	sealCmd.Flags().Bool("all", false, "")
	sealCmd.Flags().String("format", "", "")
	require.Error(t, sealCmd.RunE(sealCmd, nil))

	// eval RunE progressive flag errors: common, embedded, fixtures, strict
	evalCmd := newEvalCmd()
	evalCmd.ResetFlags()
	require.Error(t, evalCmd.RunE(evalCmd, nil))

	evalCmd.Flags().Bool("all", false, "")
	evalCmd.Flags().String("format", "", "")
	require.Error(t, evalCmd.RunE(evalCmd, nil))

	evalCmd.Flags().Bool("embedded", false, "")
	require.Error(t, evalCmd.RunE(evalCmd, nil))

	evalCmd.Flags().String("fixtures", "", "")
	require.Error(t, evalCmd.RunE(evalCmd, nil))
}

func TestSkillCoverage_EvalWriteErrorAndFormatFallback(t *testing.T) {
	t.Parallel()

	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\ndescription: Alpha skill\n---\n\n# Alpha\nBody.\n",
	})
	_, err := runSkillCommand(t, root, "seal", "alpha")
	require.NoError(t, err)

	cmd := NewSkillCmd()
	cmd.SetOut(failingSkillWriter{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--project-root", root, "eval", "alpha", "-f", "json"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "synthetic write failure")

	// resolveFormat with empty localFormat falls back to cliapp command format
	ctxCmd := &cobra.Command{Use: "ctx-format"}
	ctxCmd.Flags().String("format", "", "")
	require.NoError(t, ctxCmd.Flags().Set("format", "json"))
	assert.Equal(t, "json", resolveFormat(ctxCmd, ""))
	assert.Equal(t, "table", resolveFormat(nil, ""))
}

func TestSkillCoverage_VerifyKernelSourceAndSealErrors(t *testing.T) {
	t.Parallel()

	// 1. Sealed skill referencing a missing kernel_source fails verification when .zqk/process exists
	root := setupTestSkillsProject(t, map[string]string{
		"ks-check": "---\nname: ks-check\ndescription: Kernel source check\nkernel_source: ASK-MISSING-BOUNDARY-999\n---\n\n# KS Check\nBody.\n",
	})
	_, err := runSkillCommand(t, root, "seal", "ks-check", "-f", "json")
	require.NoError(t, err)

	processDir := filepath.Join(root, paths.ProjectDataDir, "process")
	require.NoError(t, fileutil.MkdirAll(processDir, paths.DirPerm755))

	out, err := runSkillCommand(t, root, "verify", "ks-check", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, out, "ASK-MISSING-BOUNDARY-999")

	// 2. sealSingleSkill whitespace issuer defaults to system:cli
	skillsBase := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	entry, err := sealSingleSkill(skillsBase, "ks-check", "1.0.0", "   ", time.Now().UTC().Truncate(time.Second))
	require.NoError(t, err)
	assert.Equal(t, "system:cli", entry.Issuer)

	// 3. sealSingleSkill returns error when SealSkillDir rejects an internal symlink
	symRoot := setupTestSkillsProject(t, map[string]string{
		"sym-skill": "---\nname: sym-skill\ndescription: Symlink skill\n---\n\n# Sym\nBody.\n",
	})
	symSkillsBase := filepath.Join(symRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	symPackDir := filepath.Join(symSkillsBase, "sym-skill")
	require.NoError(t, os.Symlink(filepath.Join(symPackDir, "SKILL.md"), filepath.Join(symPackDir, "loop.md")))
	_, err = sealSingleSkill(symSkillsBase, "sym-skill", "1.0.0", "tester", time.Now().UTC())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seal skill pack")

	// 4. sealSingleSkill returns error when writing sealed SKILL.md fails (read-only dir/file)
	roRoot := setupTestSkillsProject(t, map[string]string{
		"ro-skill": "---\nname: ro-skill\ndescription: Read-only skill\n---\n\n# RO\nBody.\n",
	})
	roSkillsBase := filepath.Join(roRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	roDir := filepath.Join(roSkillsBase, "ro-skill")
	roFile := filepath.Join(roDir, "SKILL.md")
	require.NoError(t, os.Chmod(roFile, 0o444))
	require.NoError(t, os.Chmod(roDir, 0o555))
	t.Cleanup(func() {
		if chmodErr := os.Chmod(roDir, 0o755); chmodErr != nil {
			t.Logf("restore roDir perms: %v", chmodErr)
		}
		if chmodErr := os.Chmod(roFile, 0o644); chmodErr != nil {
			t.Logf("restore roFile perms: %v", chmodErr)
		}
	})
	_, err = sealSingleSkill(roSkillsBase, "ro-skill", "1.0.0", "tester", time.Now().UTC())
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "write sealed skill"))
}

func TestSkillCoverage_TableWriterInlineFlushErrors(t *testing.T) {
	t.Parallel()

	failCmd := &cobra.Command{Use: "test"}
	failCmd.SetOut(failingSkillWriter{})

	// Untabbed lines force tabwriter to flush inside fmt.Fprintf(tw, ...).
	vReport := VerifyReport{
		OK:      false,
		Checked: 1,
		Failed:  1,
		Skills: []VerifyEntry{
			{Skill: "alpha", Valid: false, Status: "failed", Error: "line1\nuntabbed\n"},
		},
	}
	require.Error(t, writeVerifyReport(failCmd, "table", vReport))

	sReport := SealReport{
		OK:     true,
		Sealed: 1,
		Skills: []SealEntry{
			{Skill: "alpha", Status: "sealed", Version: "1.0.0", Issuer: "line1\nuntabbed\n", SealHash: "0123456789abcdef"},
		},
	}
	require.Error(t, writeSealReport(failCmd, "table", sReport))

	eReport := &pkgskill.EvalReport{
		OK: false,
		Skills: []pkgskill.EvalSkillResult{
			{
				Skill:    "line1\nuntabbed\n",
				Source:   "workspace",
				SealOK:   false,
				SchemaOK: true,
				RulesOK:  true,
				Passed:   false,
			},
		},
		Summary: pkgskill.EvalSummary{Total: 1, Failed: 1, SealFailed: 1},
	}
	require.Error(t, writeEvalReport(failCmd, "table", eReport))
}
