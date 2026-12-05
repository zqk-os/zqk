// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupTestSkillsProject(t *testing.T, skills map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range skills {
		dir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, name)
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write SKILL.md for %s: %v", name, err)
		}
	}
	return root
}

func runSkillCommand(t *testing.T, projectRoot string, args ...string) (string, error) {
	t.Helper()
	cmd := NewSkillCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(append([]string{"--project-root", projectRoot}, args...))
	err := cmd.Execute()
	return outBuf.String(), err
}

func TestSkillSealAndVerify_SingleAndAll(t *testing.T) {
	t.Parallel()
	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\ndescription: Alpha skill\n---\n\n# Alpha\nBody one.\n",
		"beta":  "---\nname: beta\ndescription: Beta skill\n---\n\n# Beta\nBody two.\n",
	})

	// Unsealed skill must fail verification.
	out, err := runSkillCommand(t, root, "verify", "alpha", "-f", "json")
	if err == nil {
		t.Fatalf("expected verify to fail on unsealed skill, got output:\n%s", out)
	}
	var failReport VerifyReport
	if jerr := json.Unmarshal([]byte(out), &failReport); jerr != nil {
		t.Fatalf("parse verify fail json: %v (raw=%s)", jerr, out)
	}
	if failReport.OK || failReport.Failed != 1 {
		t.Fatalf("expected failed=1 ok=false, got %+v", failReport)
	}

	// Seal single skill with explicit version.
	sealOut, err := runSkillCommand(t, root, "seal", "alpha", "--version", "1.2.0", "-f", "json")
	if err != nil {
		t.Fatalf("seal alpha failed: %v\n%s", err, sealOut)
	}
	var sealReport SealReport
	if jerr := json.Unmarshal([]byte(sealOut), &sealReport); jerr != nil {
		t.Fatalf("parse seal json: %v (raw=%s)", jerr, sealOut)
	}
	if !sealReport.OK || sealReport.Sealed != 1 || sealReport.Skills[0].Version != "1.2.0" {
		t.Fatalf("unexpected seal report: %+v", sealReport)
	}

	// Verify single skill now passes (YAML output).
	verOut, err := runSkillCommand(t, root, "verify", "alpha", "-f", "yaml")
	if err != nil {
		t.Fatalf("verify alpha failed after sealing: %v\n%s", err, verOut)
	}
	var yamlReport VerifyReport
	if yerr := yaml.Unmarshal([]byte(verOut), &yamlReport); yerr != nil {
		t.Fatalf("parse verify yaml: %v (raw=%s)", yerr, verOut)
	}
	if !yamlReport.OK || yamlReport.Checked != 1 || yamlReport.Failed != 0 {
		t.Fatalf("unexpected yaml verify report: %+v", yamlReport)
	}

	// Seal --all seals both alpha (preserving version 1.2.0) and beta (defaulting to 1.0.0).
	sealAllOut, err := runSkillCommand(t, root, "seal", "--all", "-f", "table")
	if err != nil {
		t.Fatalf("seal --all failed: %v\n%s", err, sealAllOut)
	}
	if !strings.Contains(sealAllOut, "alpha") || !strings.Contains(sealAllOut, "beta") {
		t.Fatalf("expected table output to list alpha and beta, got:\n%s", sealAllOut)
	}

	// Verify --all now passes.
	verAllOut, err := runSkillCommand(t, root, "verify", "--all", "-f", "json")
	if err != nil {
		t.Fatalf("verify --all failed: %v\n%s", err, verAllOut)
	}
	var allReport VerifyReport
	if jerr := json.Unmarshal([]byte(verAllOut), &allReport); jerr != nil {
		t.Fatalf("parse verify --all json: %v", jerr)
	}
	if !allReport.OK || allReport.Checked != 2 || allReport.Failed != 0 {
		t.Fatalf("unexpected verify --all report: %+v", allReport)
	}

	// Tamper with beta body: verify --all must fail closed.
	betaPath := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "beta", "SKILL.md")
	raw, rerr := fileutil.ReadFile(betaPath)
	if rerr != nil {
		t.Fatalf("read beta: %v", rerr)
	}
	if werr := fileutil.WriteFile(betaPath, append(raw, []byte("\nTampered!\n")...), paths.FilePerm644); werr != nil {
		t.Fatalf("write tampered beta: %v", werr)
	}
	tamperOut, err := runSkillCommand(t, root, "verify", "--all", "-f", "json")
	if err == nil {
		t.Fatalf("expected verify --all to fail after tamper, got:\n%s", tamperOut)
	}
	var tamperReport VerifyReport
	if jerr := json.Unmarshal([]byte(tamperOut), &tamperReport); jerr != nil {
		t.Fatalf("parse tamper json: %v", jerr)
	}
	if tamperReport.OK || tamperReport.Failed != 1 {
		t.Fatalf("expected failed=1 after tamper, got %+v", tamperReport)
	}

	// Double-check pkgskill.VerifySeal directly on alpha.
	alphaBytes, err := fileutil.ReadFile(filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "alpha", "SKILL.md"))
	if err != nil {
		t.Fatalf("read alpha: %v", err)
	}
	if res := pkgskill.VerifySeal(string(alphaBytes)); !res.Valid || res.Version != "1.2.0" {
		t.Fatalf("expected valid seal with preserved version 1.2.0, got %+v", res)
	}
}

func TestSkillSealAndVerify_NegativeCases(t *testing.T) {
	t.Parallel()
	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\n---\n\n# Alpha\n",
	})

	// Missing args and --all on seal.
	if _, err := runSkillCommand(t, root, "seal"); err == nil {
		t.Fatal("expected error when neither skill name nor --all is provided")
	}

	// Both name and --all on seal.
	if _, err := runSkillCommand(t, root, "seal", "alpha", "--all"); err == nil {
		t.Fatal("expected error when both skill name and --all are provided")
	}

	// Non-existent skill.
	if _, err := runSkillCommand(t, root, "verify", "does-not-exist"); err == nil {
		t.Fatal("expected error verifying non-existent skill")
	}

	// Path traversal rejection.
	if _, err := runSkillCommand(t, root, "verify", "../escape"); err == nil {
		t.Fatal("expected error on path traversal in verify")
	}
	if _, err := runSkillCommand(t, root, "seal", "../escape"); err == nil {
		t.Fatal("expected error on path traversal in seal")
	}
	if _, err := runSkillCommand(t, root, "eval", "../escape"); err == nil {
		t.Fatal("expected error on path traversal in eval")
	}
}

func TestSkillEval_WorkspaceFormatsAndStrictFlag(t *testing.T) {
	t.Parallel()
	root := setupTestSkillsProject(t, map[string]string{
		"alpha": "---\nname: alpha\ndescription: Alpha skill\n---\n\n# Alpha\n\n## Protocol\nNever edit " + paths.ProcessDir + " directly.\n",
		"beta":  "---\nname: beta\ndescription: Beta skill\n---\n\n# Beta\n\n## Empty\n\n## Content\nHello.\n",
	})

	// Seal both skills first so seal_ok is true.
	if out, err := runSkillCommand(t, root, "seal", "--all"); err != nil {
		t.Fatalf("seal --all failed: %v\n%s", err, out)
	}

	// Single passing skill (JSON).
	out, err := runSkillCommand(t, root, "eval", "alpha", "-f", "json")
	if err != nil {
		t.Fatalf("eval alpha failed: %v\n%s", err, out)
	}
	var alphaReport pkgskill.EvalReport
	if jerr := json.Unmarshal([]byte(out), &alphaReport); jerr != nil {
		t.Fatalf("parse eval json: %v (raw=%s)", jerr, out)
	}
	if !alphaReport.OK || alphaReport.Summary.Total != 1 || alphaReport.Summary.Passed != 1 {
		t.Fatalf("unexpected alpha eval report: %+v", alphaReport)
	}

	// Strict eval --all fails because beta has an empty section.
	failOut, err := runSkillCommand(t, root, "eval", "--all", "-f", "yaml")
	if err == nil {
		t.Fatalf("expected strict eval --all to fail on beta empty section, got:\n%s", failOut)
	}
	var yamlReport pkgskill.EvalReport
	if yerr := yaml.Unmarshal([]byte(failOut), &yamlReport); yerr != nil {
		t.Fatalf("parse eval yaml: %v (raw=%s)", yerr, failOut)
	}
	if yamlReport.OK || yamlReport.Summary.Failed != 1 || yamlReport.Summary.RulesFailed != 1 {
		t.Fatalf("unexpected yaml eval failure report: %+v", yamlReport)
	}

	// Non-strict (--strict=false) emits table report and exits 0.
	nonStrictOut, err := runSkillCommand(t, root, "eval", "--all", "--strict=false", "-f", "table")
	if err != nil {
		t.Fatalf("expected --strict=false to exit 0, got %v\n%s", err, nonStrictOut)
	}
	if !strings.Contains(nonStrictOut, "Summary: 1/2 passed") || !strings.Contains(nonStrictOut, "empty_section") {
		t.Fatalf("unexpected table output:\n%s", nonStrictOut)
	}
}

func TestSkillEval_EmbeddedAndFixtures(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Embedded mode validates built-in bootstrap skills cleanly.
	embOut, err := runSkillCommand(t, root, "eval", "--embedded", "-f", "json")
	if err != nil {
		t.Fatalf("eval --embedded failed: %v\n%s", err, embOut)
	}
	var embReport pkgskill.EvalReport
	if jerr := json.Unmarshal([]byte(embOut), &embReport); jerr != nil {
		t.Fatalf("parse embedded eval json: %v", jerr)
	}
	if !embReport.OK || embReport.Summary.Total == 0 || embReport.Summary.Failed != 0 {
		t.Fatalf("expected all embedded skills to pass, got %+v", embReport)
	}

	// External --fixtures failure case.
	fixturesDir := filepath.Join(root, "fixtures")
	if err := fileutil.MkdirAll(fixturesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir fixtures: %v", err)
	}
	if err := fileutil.WriteFile(
		filepath.Join(fixturesDir, "zqk_expert.yaml"),
		[]byte("skill: ASK-COMMUNITY-ZQK-EXPERT\nmust_contain:\n  - nonexistent-sentinel-directive\n"),
		paths.FilePerm644,
	); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := runSkillCommand(t, root, "eval", "--embedded", "ASK-COMMUNITY-ZQK-EXPERT", "--fixtures", fixturesDir, "-f", "json"); err == nil {
		t.Fatal("expected eval with failing external fixture to return error in strict mode")
	}

	// Conflicting skill name + --all fails cleanly.
	if _, err := runSkillCommand(t, root, "eval", "alpha", "--all"); err == nil {
		t.Fatal("expected error when both skill name and --all are specified")
	}
}
