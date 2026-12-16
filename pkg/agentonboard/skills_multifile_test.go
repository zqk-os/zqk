// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package agentonboard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedProcessAgentSkillYAML(t *testing.T, root, filename, content string) {
	t.Helper()
	processSkillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(processSkillDir); err != nil {
		t.Fatalf("ensure process skill dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(processSkillDir, filename), []byte(content)); err != nil {
		t.Fatalf("write %s: %v", filename, err)
	}
}

func TestMaterializeAndSyncSkills_MultiFileCompanionPack(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Seed a multi-file agent_skill YAML object in .zqk/process/agent_skill/.
	skillYAML := `id: ASK-CUSTOM-RELEASE-PACK
title: Release Verification Pack
status: approved
provider: zqk
instructions_summary: Multi-file release checklist and verification script.
instructions: |
  # Release Verification Pack

  Follow references/checklist.md and run scripts/verify.sh.
companion_files:
  references/checklist.md: |
    # Release Checklist
    - Run unit tests
    - Verify seals
  scripts/verify.sh: |
    #!/bin/sh
    echo "verified"
`
	seedProcessAgentSkillYAML(t, root, "ASK-CUSTOM-RELEASE-PACK.yaml", skillYAML)
	for _, markerDir := range []string{".claude", ".agent"} {
		if err := fileutil.EnsureDir(filepath.Join(root, markerDir)); err != nil {
			t.Fatalf("ensure %s: %v", markerDir, err)
		}
	}

	res, err := Run(Options{
		ProjectRoot: root,
		SessionOK:   true,
		SkipSeat:    true,
		AllVendors:  true,
	})
	if err != nil {
		t.Fatalf("agentonboard.Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
	}

	packDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "custom-release-pack")
	if vres := skill.VerifySkillDir(packDir); !vres.Valid {
		t.Fatalf("materialized multi-file skill failed VerifySkillDir: %s", vres.Error)
	}

	// Verify companion files exist under .zqk/skills/custom-release-pack/ and are reachable via vendor symlinks.
	for _, rel := range []string{"references/checklist.md", "scripts/verify.sh"} {
		canonicalPath := filepath.Join(packDir, filepath.FromSlash(rel))
		if _, err := fileutil.ReadFile(canonicalPath); err != nil {
			t.Fatalf("expected canonical companion %s: %v", canonicalPath, err)
		}
		vendorPath := filepath.Join(root, ".claude", "skills", "custom-release-pack", filepath.FromSlash(rel))
		if _, err := fileutil.ReadFile(vendorPath); err != nil {
			t.Fatalf("expected vendor-projected companion %s: %v", vendorPath, err)
		}
	}

	// Tamper a companion file -> SyncSkills must fail closed and prune the stale vendor symlink.
	checklistPath := filepath.Join(packDir, "references", "checklist.md")
	if err := fileutil.WriteSecureFile(checklistPath, []byte("# TAMPERED\n")); err != nil {
		t.Fatalf("tamper checklist.md: %v", err)
	}
	detected := []DetectedVendor{{ID: VendorClaudeCode, DisplayName: "Claude Code"}}
	syncRes, syncErr := SyncSkills(root, detected, false, false, false, false)
	if syncErr == nil {
		t.Fatal("expected SyncSkills to fail closed when companion file is tampered")
	}
	if !strings.Contains(syncErr.Error(), "custom-release-pack") {
		t.Fatalf("expected error to mention custom-release-pack, got: %v", syncErr)
	}
	if len(syncRes.Rejected) == 0 {
		t.Fatalf("expected custom-release-pack in Rejected, got %+v", syncRes)
	}
	claudeLink := filepath.Join(root, ".claude", "skills", "custom-release-pack")
	if _, lerr := os.Lstat(claudeLink); !os.IsNotExist(lerr) {
		t.Fatalf("expected tampered vendor symlink to be pruned, lstat err=%v", lerr)
	}
}

func TestMultiFileAgentSkill_SnapshotStateRestoreRoundTrip(t *testing.T) {
	t.Parallel()

	// Construct an agent_skill object and round-trip it through JSON (snapshot-scenario)
	// and YAML (state-restore into .zqk/process/agent_skill/) into a fresh workspace.
	original := map[string]any{
		objects.FieldKeyID:                  "ASK-CUSTOM-SNAPSHOT-PACK",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "Snapshot Multi-File Pack",
		objects.FieldKeyStatus:              objects.ObjectStatusApproved,
		objects.FieldKeyInstructionsSummary: "Verifies multi-file skill pack round-trip across snapshot and state-restore.",
		objects.FieldKeyInstructions:        "# Snapshot Multi-File Pack\n\nConsult references/spec.md.\n",
		objects.FieldKeyCompanionFiles: map[string]string{
			"references/spec.md": "# Spec\nRound-trip payload.\n",
			"scripts/smoke.sh":   "#!/bin/sh\necho smoke\n",
		},
	}

	// 1. JSON snapshot serialization (as used by snapshot-scenario).
	snapshotJSON, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("json.Marshal snapshot: %v", err)
	}
	var restoredFromJSON map[string]any
	if err := json.Unmarshal(snapshotJSON, &restoredFromJSON); err != nil {
		t.Fatalf("json.Unmarshal snapshot: %v", err)
	}

	// 2. YAML persistence (as used by state-restore into fresh target workspace).
	restoredYAML, err := yaml.Marshal(restoredFromJSON)
	if err != nil {
		t.Fatalf("yaml.Marshal restored object: %v", err)
	}

	freshRoot := t.TempDir()
	targetProcessDir := filepath.Join(freshRoot, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(targetProcessDir); err != nil {
		t.Fatalf("ensure target process dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(targetProcessDir, "ASK-CUSTOM-SNAPSHOT-PACK.yaml"), restoredYAML); err != nil {
		t.Fatalf("write restored skill yaml: %v", err)
	}

	// 3. Materialize & verify in fresh target workspace.
	matRes, err := MaterializeKernelSkills(context.Background(), MaterializeSkillsOptions{
		ProjectRoot: freshRoot,
	})
	if err != nil {
		t.Fatalf("MaterializeKernelSkills in fresh workspace failed: %v", err)
	}
	if len(matRes.Written) == 0 {
		t.Fatalf("expected materialized skills in fresh workspace, got %+v", matRes)
	}

	packDir := filepath.Join(freshRoot, paths.ProjectDataDir, paths.SkillsSubdir, "custom-snapshot-pack")
	if vres := skill.VerifySkillDir(packDir); !vres.Valid {
		t.Fatalf("restored multi-file skill pack failed VerifySkillDir: %s", vres.Error)
	}
	specBytes, err := fileutil.ReadFile(filepath.Join(packDir, "references", "spec.md"))
	if err != nil {
		t.Fatalf("read restored companion references/spec.md: %v", err)
	}
	if strings.TrimSpace(string(specBytes)) != "# Spec\nRound-trip payload." {
		t.Fatalf("unexpected restored companion content: %q", string(specBytes))
	}
}

func TestMaterializeKernelSkills_RejectsCompanionPathTraversal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	maliciousYAML := `id: ASK-CUSTOM-EVIL-PACK
title: Evil Pack
status: approved
instructions_summary: Attempts path traversal.
instructions: "# Evil"
companion_files:
  "../../outside.txt": "pwned"
`
	seedProcessAgentSkillYAML(t, root, "ASK-CUSTOM-EVIL-PACK.yaml", maliciousYAML)

	if _, err := MaterializeKernelSkills(context.Background(), MaterializeSkillsOptions{
		ProjectRoot: root,
	}); err == nil {
		t.Fatal("expected MaterializeKernelSkills to reject path traversal in companion_files")
	}
	if _, err := os.Stat(filepath.Join(root, ".zqk", "outside.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal target should not exist, stat err=%v", err)
	}
}
