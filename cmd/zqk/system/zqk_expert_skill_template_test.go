package system

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestZQKExpertSkillContent_VerifySeal(t *testing.T) {
	t.Parallel()
	res := skill.VerifySeal(ZQKExpertSkillContent)
	if !res.Valid {
		t.Fatalf("ZQKExpertSkillContent failed VerifySeal: %s", res.Error)
	}
	if res.Version != "1.2.0" {
		t.Errorf("expected seal_version 1.2.0, got %q", res.Version)
	}
	if res.Issuer != "system:cli" {
		t.Errorf("expected seal_issuer system:cli, got %q", res.Issuer)
	}
}

func TestZQKExpertSkillContent_IncludesNativePrimitiveMap(t *testing.T) {
	t.Parallel()
	required := []string{
		"zqk --help",
		"zqk eval validate|run|matrix",
		"zqk gate stage|review|approve|reject",
		"zqk test discover",
		"zqk test bind",
		"zqk test run --all",
		"zqk test dashboard",
		"zqk new object-spec",
		"zqk pack",
	}
	for _, needle := range required {
		if !strings.Contains(ZQKExpertSkillContent, needle) {
			t.Errorf("ZQKExpertSkillContent missing native primitive directive %q", needle)
		}
	}
}

func TestZQKExpertSkillContent_IncludesFieldNotes(t *testing.T) {
	t.Parallel()
	required := []string{
		"zqk new bli --cas",
		"--req <REQ-id>",
		"zqk sync all --dry-run",
		"zqk daemon recycle",
		"zqk object draft sweep",
		"zqk object promote",
		"dual-plane split-brain",
		"zqk skill seal",
		"zqk skill verify",
	}
	for _, needle := range required {
		if !strings.Contains(ZQKExpertSkillContent, needle) {
			t.Errorf("ZQKExpertSkillContent missing field note %q", needle)
		}
	}
}

func TestSyncBuiltinSkills_RefreshesUnmodifiedPreservesUserModified(t *testing.T) {
	// Not parallel: subtest temporarily mutates knownBuiltinZQKExpertSealHashes.

	// 1. Fresh project: dry-run detects missing zqk-expert, live install writes valid sealed copy.
	t.Run("fresh_install", func(t *testing.T) {
		root := t.TempDir()
		dryRes, err := SyncBuiltinSkills(root, true)
		if err != nil {
			t.Fatalf("dry-run failed: %v", err)
		}
		if len(dryRes.Outdated) != 1 || dryRes.Outdated[0] != "zqk-expert" {
			t.Fatalf("expected zqk-expert outdated on fresh dir, got %+v", dryRes)
		}

		liveRes, err := SyncBuiltinSkills(root, false)
		if err != nil {
			t.Fatalf("live sync failed: %v", err)
		}
		if len(liveRes.Updated) != 1 || liveRes.Updated[0] != "zqk-expert" {
			t.Fatalf("expected zqk-expert updated, got %+v", liveRes)
		}

		skillPath := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert", "SKILL.md")
		raw, rerr := fileutil.ReadFile(skillPath)
		if rerr != nil {
			t.Fatalf("read installed skill: %v", rerr)
		}
		if vres := skill.VerifySeal(string(raw)); !vres.Valid {
			t.Fatalf("installed skill failed VerifySeal: %s", vres.Error)
		}
	})

	// 2. Stale unmodified built-in copy from previous release (known seal_hash + valid seal) is refreshed.
	t.Run("refresh_stale_builtin", func(t *testing.T) {
		root := t.TempDir()
		skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert")
		if err := fileutil.EnsureDir(skillDir); err != nil {
			t.Fatalf("ensure dir: %v", err)
		}

		oldBuiltin, oldHash := skill.SealContent("---\nname: zqk-expert\n---\n\n# Previous built-in zqk-expert\n", "1.1.0", "system:cli", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		knownBuiltinZQKExpertSealHashes[oldHash] = true
		defer delete(knownBuiltinZQKExpertSealHashes, oldHash)

		skillPath := filepath.Join(skillDir, "SKILL.md")
		if err := fileutil.WriteFile(skillPath, []byte(oldBuiltin), paths.FilePerm644); err != nil {
			t.Fatalf("write oldBuiltin: %v", err)
		}

		dryRes, err := SyncBuiltinSkills(root, true)
		if err != nil {
			t.Fatalf("dry-run failed: %v", err)
		}
		if len(dryRes.Outdated) != 1 || dryRes.Outdated[0] != "zqk-expert" {
			t.Fatalf("expected stale built-in zqk-expert outdated on dry-run, got %+v", dryRes)
		}

		liveRes, err := SyncBuiltinSkills(root, false)
		if err != nil {
			t.Fatalf("live sync failed: %v", err)
		}
		if len(liveRes.Updated) != 1 || liveRes.Updated[0] != "zqk-expert" {
			t.Fatalf("expected stale built-in zqk-expert updated, got %+v", liveRes)
		}
		after, err := fileutil.ReadFile(skillPath)
		if err != nil {
			t.Fatalf("read after sync: %v", err)
		}
		if string(after) != ZQKExpertSkillContent {
			t.Fatalf("expected skill to be refreshed to ZQKExpertSkillContent")
		}
	})

	// 3. User-customized copy (even with system:cli header) is NEVER clobbered.
	t.Run("preserve_user_modified", func(t *testing.T) {
		root := t.TempDir()
		skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert")
		if err := fileutil.EnsureDir(skillDir); err != nil {
			t.Fatalf("ensure dir: %v", err)
		}
		userModified := "---\nname: zqk-expert\nseal_hash: 53d963ff3c8a861178125d60a75a428378c0b59951d265cc8877b1c65b5674d9\nseal_version: 1.0.0\nseal_issuer: system:cli\nseal_date: 2026-09-29T00:35:33-07:00\n---\n\n# User customized zqk-expert\n"
		skillPath := filepath.Join(skillDir, "SKILL.md")
		if err := fileutil.WriteFile(skillPath, []byte(userModified), paths.FilePerm644); err != nil {
			t.Fatalf("write userModified: %v", err)
		}

		res, err := SyncBuiltinSkills(root, false)
		if err != nil {
			t.Fatalf("sync failed: %v", err)
		}
		if len(res.Skipped) != 1 || res.Skipped[0] != "zqk-expert" {
			t.Fatalf("expected user-modified zqk-expert to be skipped, got %+v", res)
		}
		after, err := fileutil.ReadFile(skillPath)
		if err != nil {
			t.Fatalf("read after sync: %v", err)
		}
		if string(after) != userModified {
			t.Fatalf("user-modified skill was overwritten!")
		}
	})
}
