// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingSkillWriter struct{}

func (failingSkillWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("synthetic write failure")
}

func TestSkillVerifyAndSeal_TableYAMLAndEdgePaths(t *testing.T) {
	t.Parallel()
	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\ndescription: Alpha skill\n---\n\n# Alpha\nBody.\n",
		"beta":  "---\nname: beta\ndescription: Beta skill\n---\n\n# Beta\nBody.\n",
	})

	// Seal alpha with YAML output (testing "yml" alias and explicit --issuer).
	sealYAMLOut, err := runSkillCommand(t, root, "seal", "alpha", "--issuer", "ops:release", "-f", "yml")
	if err != nil {
		t.Fatalf("seal alpha yaml failed: %v\n%s", err, sealYAMLOut)
	}
	var sealReport SealReport
	if yerr := yaml.Unmarshal([]byte(sealYAMLOut), &sealReport); yerr != nil {
		t.Fatalf("parse seal yaml: %v (raw=%s)", yerr, sealYAMLOut)
	}
	if !sealReport.OK || sealReport.Sealed != 1 || sealReport.Skills[0].Issuer != "ops:release" {
		t.Fatalf("unexpected seal yaml report: %+v", sealReport)
	}

	// Verify --all in table format: alpha passes (truncated hash), beta fails (shows error).
	tableOut, err := runSkillCommand(t, root, "verify", "--all", "-f", "table")
	if err == nil {
		t.Fatalf("expected verify --all table to fail because beta is unsealed, got:\n%s", tableOut)
	}
	if !strings.Contains(tableOut, "SKILL") || !strings.Contains(tableOut, "alpha") || !strings.Contains(tableOut, "beta") || !strings.Contains(tableOut, "failed") {
		t.Fatalf("unexpected verify table output:\n%s", tableOut)
	}

	// Verify with conflicting name + --all fails cleanly.
	if _, err := runSkillCommand(t, root, "verify", "alpha", "--all"); err == nil {
		t.Fatal("expected error when verify specifies both skill name and --all")
	}

	// Seal non-existent skill fails cleanly.
	if _, err := runSkillCommand(t, root, "seal", "does-not-exist"); err == nil {
		t.Fatal("expected error sealing non-existent skill")
	}

	// Empty .zqk/skills directory yields "no skill packs found".
	emptyRoot := t.TempDir()
	emptySkillsDir := filepath.Join(emptyRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	if err := fileutil.MkdirAll(emptySkillsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir empty skills dir: %v", err)
	}
	if _, err := runSkillCommand(t, emptyRoot, "verify", "--all"); err == nil || !strings.Contains(err.Error(), "no skill packs found") {
		t.Fatalf("expected no skill packs found error, got: %v", err)
	}

	// Missing .zqk/skills directory fails discoverSkillNames.
	missingRoot := t.TempDir()
	if _, err := runSkillCommand(t, missingRoot, "verify", "--all"); err == nil {
		t.Fatal("expected error when .zqk/skills directory does not exist")
	}
}

func TestSkillHelpers_ResolveAndWriterErrorPaths(t *testing.T) {
	t.Parallel()

	// resolveFormat covers yml, yaml, json, and default table fallback.
	if got := resolveFormat(nil, "yml"); got != "yaml" {
		t.Fatalf("expected yaml for yml alias, got %q", got)
	}
	if got := resolveFormat(nil, "JSON"); got != "json" {
		t.Fatalf("expected json, got %q", got)
	}
	if got := resolveFormat(nil, "invalid-format"); got != "table" {
		t.Fatalf("expected table fallback, got %q", got)
	}

	// resolveProjectRoot fallback when cmd is nil or has empty --project-root.
	if root := resolveProjectRoot(nil); strings.TrimSpace(root) == "" {
		t.Fatal("expected non-empty fallback project root for nil cmd")
	}
	cmdNoFlag := &cobra.Command{Use: "test"}
	if root := resolveProjectRoot(cmdNoFlag); strings.TrimSpace(root) == "" {
		t.Fatal("expected non-empty fallback project root for command without flag")
	}

	// Writer error propagation across verify, seal, and eval reports.
	failCmd := &cobra.Command{Use: "test"}
	failCmd.SetOut(failingSkillWriter{})

	vReport := VerifyReport{
		OK:      true,
		Checked: 1,
		Skills:  []VerifyEntry{{Skill: "alpha", Valid: true, Status: "ok", SealHash: "0123456789abcdef"}},
	}
	for _, f := range []string{"json", "yaml", "table"} {
		if err := writeVerifyReport(failCmd, f, vReport); err == nil {
			t.Fatalf("expected writeVerifyReport(%s) to propagate writer error", f)
		}
	}

	sReport := SealReport{
		OK:     true,
		Sealed: 1,
		Skills: []SealEntry{{Skill: "alpha", Status: "sealed", SealHash: "0123456789abcdef"}},
	}
	for _, f := range []string{"json", "yaml", "table"} {
		if err := writeSealReport(failCmd, f, sReport); err == nil {
			t.Fatalf("expected writeSealReport(%s) to propagate writer error", f)
		}
	}

	eReport := &pkgskill.EvalReport{
		OK: false,
		Skills: []pkgskill.EvalSkillResult{
			{Skill: "alpha", Source: "workspace", SealOK: true, SchemaOK: false, RulesOK: true, Passed: false},
		},
		Summary: pkgskill.EvalSummary{Total: 1, Failed: 1, SchemaFailed: 1},
	}
	for _, f := range []string{"json", "yaml", "table"} {
		if err := writeEvalReport(failCmd, f, eReport); err == nil {
			t.Fatalf("expected writeEvalReport(%s) to propagate writer error", f)
		}
	}

	// Verify eval writer error propagates cleanly from RunE as well.
	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\ndescription: Alpha skill\n---\n\n# Alpha\nBody.\n",
	})
	cmd := NewSkillCmd()
	cmd.SetOut(failingSkillWriter{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--project-root", root, "verify", "alpha", "-f", "json"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "synthetic write failure") {
		t.Fatalf("expected synthetic write failure from verify RunE, got: %v", err)
	}
}

func renderSkillTableForTest(t *testing.T, write func(*cobra.Command) error) string {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := write(cmd); err != nil {
		t.Fatalf("render table: %v", err)
	}
	return out.String()
}

func TestSkillTableReports_PinLayout(t *testing.T) {
	t.Parallel()
	verify := renderSkillTableForTest(t, func(cmd *cobra.Command) error {
		return writeVerifyReport(cmd, "table", VerifyReport{Skills: []VerifyEntry{
			{Skill: "arch-design", Valid: true, Status: "sealed", Version: "2.0.0", Issuer: "system:agent-onboard", SealHash: "a76ec89520f7242aacf7"},
			{Skill: "code-craftsman", Status: "invalid", Error: "seal mismatch"},
		}})
	})
	seal := renderSkillTableForTest(t, func(cmd *cobra.Command) error {
		return writeSealReport(cmd, "table", SealReport{Skills: []SealEntry{
			{Skill: "arch-design", Status: "sealed", Version: "2.0.0", Issuer: "system", SealHash: "a76ec89520f7242aacf7"},
			{Skill: "tiny", Status: "sealed", Version: "1", Issuer: "op", SealHash: "abc"},
		}})
	})
	eval := renderSkillTableForTest(t, func(cmd *cobra.Command) error {
		return writeEvalReport(cmd, "table", &pkgskill.EvalReport{
			Summary: pkgskill.EvalSummary{Total: 2, Passed: 1, Failed: 1, RulesFailed: 1},
			Skills: []pkgskill.EvalSkillResult{
				{Skill: "arch-design", Source: "kernel", SealOK: true, SchemaOK: true, RulesOK: true, Passed: true},
				{Skill: "x", Source: "local", SealOK: true, SchemaOK: true, Issues: []pkgskill.EvalIssue{{Code: "R1"}, {Code: "R2"}}},
			},
		})
	})
	const wantVerify = "SKILL           STATUS   VERSION  ISSUER                DETAIL\n" +
		"arch-design     sealed   2.0.0    system:agent-onboard  a76ec89520f7\n" +
		"code-craftsman  invalid                                 seal mismatch\n"
	const wantSeal = "SKILL        STATUS  VERSION  ISSUER  SEAL_HASH\n" +
		"arch-design  sealed  2.0.0    system  a76ec89520f7\n" +
		"tiny         sealed  1        op      abc\n"
	const wantEval = "SKILL        SOURCE  SEAL  SCHEMA  RULES  STATUS  ISSUES\n" +
		"arch-design  kernel  ok    ok      ok     pass    -\n" +
		"x            local   ok    ok      FAIL   fail    R1,R2\n" +
		"\nSummary: 1/2 passed (1 failed: seal=0 schema=0 rules=1)\n"
	for name, pair := range map[string][2]string{"verify": {verify, wantVerify}, "seal": {seal, wantSeal}, "eval": {eval, wantEval}} {
		if pair[0] != pair[1] {
			t.Errorf("%s table:\n got: %q\nwant: %q", name, pair[0], pair[1])
		}
	}
}
