// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// writeSealedSkillMarkdown seals content and writes SKILL.md into skillDir.
func writeSealedSkillMarkdown(t *testing.T, skillDir, raw, version, issuer string, now time.Time) string {
	t.Helper()
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatalf("ensure skill dir: %v", err)
	}
	sealed, hash := SealContent(raw, version, issuer, now)
	if hash == "" {
		t.Fatal("expected non-empty seal hash")
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "SKILL.md"), []byte(sealed)); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	return sealed
}

func TestMultiFileSeal_LegacySingleFileBackwardCompatible(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	raw := "---\nname: legacy-skill\ndescription: Single file skill\n---\n\n# Legacy Skill\nBody.\n"

	legacySealed, legacyHash := SealContent(raw, "1.0.0", "system:cli", now)
	packSealed, packHash, err := SealContentWithCompanions(raw, nil, "1.0.0", "system:cli", now)
	if err != nil {
		t.Fatalf("SealContentWithCompanions(nil) err: %v", err)
	}
	if legacyHash != packHash {
		t.Fatalf("legacy hash mismatch: legacy=%s pack=%s", legacyHash, packHash)
	}
	if legacySealed != packSealed {
		t.Fatalf("legacy sealed content mismatch:\nlegacy:\n%s\npack:\n%s", legacySealed, packSealed)
	}
	if strings.Contains(packSealed, "seal_companions_hash") {
		t.Fatalf("single-file skill must not emit seal_companions_hash:\n%s", packSealed)
	}

	dir := t.TempDir()
	skillDir := filepath.Join(dir, "legacy-skill")
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "SKILL.md"), []byte(legacySealed)); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	if res := VerifySeal(legacySealed); !res.Valid {
		t.Fatalf("VerifySeal failed on legacy skill: %s", res.Error)
	}
	if res := VerifySkillDir(skillDir); !res.Valid {
		t.Fatalf("VerifySkillDir failed on legacy skill: %s", res.Error)
	}
}

func TestMultiFileSeal_RoundTripAndDeterminism(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	raw := "---\nname: multi-pack\ndescription: Multi-file skill pack\n---\n\n# Multi Pack\nUse references/api.md.\n"

	companionsA := map[string][]byte{
		"references/api.md": []byte("# API Reference\nEndpoint /v1/items\n"),
		"scripts/check.sh":  []byte("#!/bin/sh\necho ok\n"),
		"notes.txt":         []byte("top-level note\n"),
	}
	companionsB := map[string][]byte{
		"notes.txt":         []byte("top-level note\n"),
		"scripts/check.sh":  []byte("#!/bin/sh\necho ok\n"),
		"references/api.md": []byte("# API Reference\nEndpoint /v1/items\n"),
	}

	sealedA, hashA, err := SealContentWithCompanions(raw, companionsA, "1.2.0", "system:cli", now)
	if err != nil {
		t.Fatalf("SealContentWithCompanions A err: %v", err)
	}
	sealedB, hashB, err := SealContentWithCompanions(raw, companionsB, "1.2.0", "system:cli", now)
	if err != nil {
		t.Fatalf("SealContentWithCompanions B err: %v", err)
	}
	if hashA != hashB || sealedA != sealedB {
		t.Fatalf("expected deterministic seal across map orderings:\nA=%s\nB=%s", hashA, hashB)
	}
	if !strings.Contains(sealedA, "seal_companions_hash:") {
		t.Fatalf("expected seal_companions_hash in frontmatter:\n%s", sealedA)
	}

	res := VerifySealWithCompanions(sealedA, companionsA)
	if !res.Valid {
		t.Fatalf("VerifySealWithCompanions failed: %s", res.Error)
	}
	if res.Version != "1.2.0" || res.Issuer != "system:cli" || res.CompanionsHash == "" {
		t.Fatalf("unexpected verification metadata: %+v", res)
	}
}

func TestMultiFileSeal_DirectoryTamperMissingUnexpected(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	skillDir := filepath.Join(t.TempDir(), "pack-demo")
	if err := fileutil.EnsureDir(filepath.Join(skillDir, "references")); err != nil {
		t.Fatalf("ensure references dir: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(skillDir, "scripts")); err != nil {
		t.Fatalf("ensure scripts dir: %v", err)
	}

	rawSkill := "---\nname: pack-demo\n---\n\n# Pack Demo\nInstructions.\n"
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "SKILL.md"), []byte(rawSkill)); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	refPath := filepath.Join(skillDir, "references", "guide.md")
	scriptPath := filepath.Join(skillDir, "scripts", "run.sh")
	if err := fileutil.WriteSecureFile(refPath, []byte("# Guide\nSafe instructions.\n")); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}
	if err := fileutil.WriteSecureFile(scriptPath, []byte("#!/bin/sh\necho safe\n")); err != nil {
		t.Fatalf("write run.sh: %v", err)
	}

	sealed, _, count, err := SealSkillDir(skillDir, "1.0.0", "system:cli", now)
	if err != nil {
		t.Fatalf("SealSkillDir err: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 companions, got %d", count)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "SKILL.md"), []byte(sealed)); err != nil {
		t.Fatalf("write sealed SKILL.md: %v", err)
	}
	if res := VerifySkillDir(skillDir); !res.Valid {
		t.Fatalf("VerifySkillDir failed on freshly sealed pack: %s", res.Error)
	}

	// 1. Tamper companion file -> must fail closed.
	if err := fileutil.WriteSecureFile(refPath, []byte("# Guide\nTAMPERED!\n")); err != nil {
		t.Fatalf("tamper guide.md: %v", err)
	}
	if res := VerifySkillDir(skillDir); res.Valid || !strings.Contains(res.Error, "companion manifest hash mismatch") {
		t.Fatalf("expected companion manifest hash mismatch on tamper, got valid=%v err=%q", res.Valid, res.Error)
	}
	// Restore guide.md.
	if err := fileutil.WriteSecureFile(refPath, []byte("# Guide\nSafe instructions.\n")); err != nil {
		t.Fatalf("restore guide.md: %v", err)
	}

	// 2. Add unexpected companion file -> must fail closed.
	extraPath := filepath.Join(skillDir, "references", "injected.md")
	if err := fileutil.WriteSecureFile(extraPath, []byte("unsealed injection\n")); err != nil {
		t.Fatalf("write injected.md: %v", err)
	}
	if res := VerifySkillDir(skillDir); res.Valid || !strings.Contains(res.Error, "companion manifest hash mismatch") {
		t.Fatalf("expected failure on unexpected extra companion file, got valid=%v err=%q", res.Valid, res.Error)
	}
	if err := fileutil.Remove(extraPath); err != nil {
		t.Fatalf("remove injected.md: %v", err)
	}

	// 3. Remove one companion file -> must fail closed.
	if err := fileutil.Remove(scriptPath); err != nil {
		t.Fatalf("remove run.sh: %v", err)
	}
	if res := VerifySkillDir(skillDir); res.Valid {
		t.Fatalf("expected failure on missing companion file")
	}

	// 4. Remove remaining companion file -> must fail closed with missing companion files error.
	if err := fileutil.Remove(refPath); err != nil {
		t.Fatalf("remove guide.md: %v", err)
	}
	if res := VerifySkillDir(skillDir); res.Valid || !strings.Contains(res.Error, "missing companion files") {
		t.Fatalf("expected missing companion files error, got valid=%v err=%q", res.Valid, res.Error)
	}
}

func TestMultiFileSeal_UnexpectedCompanionInLegacySingleFileSkill(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	skillDir := filepath.Join(t.TempDir(), "single-only")
	writeSealedSkillMarkdown(t, skillDir, "---\nname: single-only\n---\n\n# Single\n", "1.0.0", "system:cli", now)
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "rogue.txt"), []byte("unsealed")); err != nil {
		t.Fatalf("write rogue.txt: %v", err)
	}

	res := VerifySkillDir(skillDir)
	if res.Valid || !strings.Contains(res.Error, "unexpected unsealed companion") {
		t.Fatalf("expected unexpected unsealed companion error, got valid=%v err=%q", res.Valid, res.Error)
	}
}

func TestMultiFileSeal_PathTraversalAndSymlinkRejection(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	raw := "---\nname: secure-pack\n---\n\n# Secure\n"

	traversalCases := []string{
		"../escape.txt",
		"references/../../etc/passwd",
		"/etc/passwd",
		"SKILL.md",
	}
	for _, badPath := range traversalCases {
		if _, err := ComputeCompanionsManifestHash(map[string][]byte{badPath: []byte("x")}); err == nil {
			t.Errorf("expected ComputeCompanionsManifestHash to reject %q", badPath)
		}
		if _, _, err := SealContentWithCompanions(raw, map[string][]byte{badPath: []byte("x")}, "1.0.0", "system:cli", now); err == nil {
			t.Errorf("expected SealContentWithCompanions to reject %q", badPath)
		}
	}

	// Symlink inside skill pack directory must be rejected fail-closed.
	root := t.TempDir()
	outsideFile := filepath.Join(root, "secret.txt")
	if err := fileutil.WriteSecureFile(outsideFile, []byte("top-secret")); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	skillDir := filepath.Join(root, "skill-with-symlink")
	if err := fileutil.EnsureDir(filepath.Join(skillDir, "references")); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	writeSealedSkillMarkdown(t, skillDir, raw, "1.0.0", "system:cli", now)
	if err := fileutil.Symlink(outsideFile, filepath.Join(skillDir, "references", "leak.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, _, _, err := SealSkillDir(skillDir, "1.0.0", "system:cli", now); err == nil {
		t.Fatal("expected SealSkillDir to reject escaping symlink")
	}
	if res := VerifySkillDir(skillDir); res.Valid {
		t.Fatal("expected VerifySkillDir to reject escaping symlink")
	}
	// Replace escaping symlink with an intra-pack symlink -> must still be rejected fail-closed.
	if err := fileutil.Remove(filepath.Join(skillDir, "references", "leak.txt")); err != nil {
		t.Fatalf("remove escaping symlink: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(skillDir, "SKILL.md"), filepath.Join(skillDir, "references", "alias.md")); err != nil {
		t.Fatalf("intra-pack symlink: %v", err)
	}
	if _, _, _, err := SealSkillDir(skillDir, "1.0.0", "system:cli", now); err == nil || !strings.Contains(err.Error(), "symlink not allowed") {
		t.Fatalf("expected SealSkillDir intra-pack symlink rejection, got: %v", err)
	}
	if res := VerifySkillDir(skillDir); res.Valid || !strings.Contains(res.Error, "symlink not allowed") {
		t.Fatalf("expected VerifySkillDir intra-pack symlink rejection, got valid=%v err=%q", res.Valid, res.Error)
	}
}

func TestMultiFileSeal_SymlinkedSkillPackRootStillVerifies(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	root := t.TempDir()
	canonicalDir := filepath.Join(root, ".zqk", "skills", "linked-pack")
	vendorDir := filepath.Join(root, ".claude", "skills")
	if err := fileutil.EnsureDir(filepath.Join(canonicalDir, "references")); err != nil {
		t.Fatalf("ensure canonical dir: %v", err)
	}
	if err := fileutil.EnsureDir(vendorDir); err != nil {
		t.Fatalf("ensure vendor dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(canonicalDir, "SKILL.md"), []byte("---\nname: linked-pack\n---\n\n# Linked\n")); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(canonicalDir, "references", "doc.md"), []byte("# Doc\n")); err != nil {
		t.Fatalf("write doc.md: %v", err)
	}
	sealed, _, _, err := SealSkillDir(canonicalDir, "1.0.0", "system:cli", now)
	if err != nil {
		t.Fatalf("SealSkillDir err: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(canonicalDir, "SKILL.md"), []byte(sealed)); err != nil {
		t.Fatalf("write sealed SKILL.md: %v", err)
	}

	linkPath := filepath.Join(vendorDir, "linked-pack")
	if err := fileutil.Symlink(canonicalDir, linkPath); err != nil {
		t.Fatalf("symlink vendor dir: %v", err)
	}
	if res := VerifySkillDir(linkPath); !res.Valid {
		t.Fatalf("expected symlinked skill root to pass VerifySkillDir, got: %s", res.Error)
	}
}
