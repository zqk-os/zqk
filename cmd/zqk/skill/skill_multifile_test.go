// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestSkillSealAndVerify_MultiFilePack(t *testing.T) {
	t.Parallel()
	root := setupTestSkillsProject(t, map[string]string{
		"multi-pack": "---\nname: multi-pack\ndescription: Multi-file skill pack\n---\n\n# Multi Pack\nSee references/guide.md.\n",
	})

	packDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "multi-pack")
	refPath := filepath.Join(packDir, "references", "guide.md")
	scriptPath := filepath.Join(packDir, "scripts", "check.sh")
	if err := fileutil.EnsureDir(filepath.Dir(refPath)); err != nil {
		t.Fatalf("ensure references dir: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Dir(scriptPath)); err != nil {
		t.Fatalf("ensure scripts dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(refPath, []byte("# Guide\nCanonical content.\n")); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}
	if err := fileutil.WriteSecureFile(scriptPath, []byte("#!/bin/sh\necho ok\n")); err != nil {
		t.Fatalf("write check.sh: %v", err)
	}

	// Seal the multi-file pack via CLI.
	sealOut, err := runSkillCommand(t, root, "seal", "multi-pack", "--version", "1.1.0", "-f", "json")
	if err != nil {
		t.Fatalf("seal multi-pack failed: %v\n%s", err, sealOut)
	}
	var sealReport SealReport
	if jerr := json.Unmarshal([]byte(sealOut), &sealReport); jerr != nil {
		t.Fatalf("unmarshal seal report: %v", jerr)
	}
	if !sealReport.OK || sealReport.Sealed != 1 {
		t.Fatalf("unexpected seal report: %+v", sealReport)
	}

	// Verify passes on untouched multi-file pack.
	verOut, err := runSkillCommand(t, root, "verify", "multi-pack", "-f", "json")
	if err != nil {
		t.Fatalf("verify multi-pack failed: %v\n%s", err, verOut)
	}

	// Confirm SKILL.md contains seal_companions_hash and VerifySkillDir passes.
	skillMDBytes, err := fileutil.ReadFile(filepath.Join(packDir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if !strings.Contains(string(skillMDBytes), "seal_companions_hash:") {
		t.Fatalf("expected seal_companions_hash in sealed SKILL.md:\n%s", string(skillMDBytes))
	}
	if res := pkgskill.VerifySkillDir(packDir); !res.Valid {
		t.Fatalf("VerifySkillDir failed: %s", res.Error)
	}

	// Tamper companion file -> CLI verify must fail closed.
	if err := fileutil.WriteSecureFile(refPath, []byte("# Guide\nTAMPERED!\n")); err != nil {
		t.Fatalf("tamper guide.md: %v", err)
	}
	tamperOut, err := runSkillCommand(t, root, "verify", "multi-pack", "-f", "json")
	if err == nil {
		t.Fatalf("expected verify to fail on tampered companion file, got:\n%s", tamperOut)
	}
	var tamperReport VerifyReport
	if jerr := json.Unmarshal([]byte(tamperOut), &tamperReport); jerr != nil {
		t.Fatalf("unmarshal tamper report: %v", jerr)
	}
	if tamperReport.OK || tamperReport.Failed != 1 {
		t.Fatalf("expected failed=1 on companion tamper, got %+v", tamperReport)
	}

	// Re-seal after legitimate edit -> verify passes again.
	if _, err := runSkillCommand(t, root, "seal", "multi-pack", "-f", "json"); err != nil {
		t.Fatalf("re-seal multi-pack failed: %v", err)
	}
	if _, err := runSkillCommand(t, root, "verify", "multi-pack", "-f", "json"); err != nil {
		t.Fatalf("verify after re-seal failed: %v", err)
	}
}

func TestAuditSkillCommandFiles_ASTAuditor(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	files := []string{
		"skill.go",
		"skill_multifile_test.go",
		"../system/seal_skill.go",
		"../../../pkg/objects/companion_files.go",
		"../../../pkg/objects/companion_files_test.go",
		"../../../pkg/skill/seal.go",
		"../../../pkg/skill/companion_seal.go",
		"../../../pkg/skill/companion_seal_test.go",
		"../../../pkg/skill/workspace_verify.go",
		"../../../pkg/agentonboard/skills_multifile_test.go",
	}
	for _, file := range files {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) err: %v", file, err)
		}
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("%s prohibited violation [%s] %s at line %d: %s",
					file, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
	}
}
