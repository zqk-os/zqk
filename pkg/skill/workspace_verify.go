// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	legacyWorkspaceAgentDirName = ".agent"
)

// WorkspaceSkillSealFailure describes one workspace skill pack that failed seal verification.
type WorkspaceSkillSealFailure struct {
	Skill string
	Error string
}

// WorkspaceSkillSealSummary captures the canonical outcome of discovering and verifying
// sealed workspace skill packs under a project root (preferring `.zqk/skills`, falling
// back to `.agent/skills`). Shared by `system self-test` and `system doctor`.
type WorkspaceSkillSealSummary struct {
	SkillsDir   string
	DirFound    bool
	SkillNames  []string
	Verified    int
	Failed      []WorkspaceSkillSealFailure
	FailedNames []string
}

func isSkillDirectoryEntry(skillsBase string, entry fileutil.DirEntry) bool {
	if strings.HasPrefix(entry.Name(), ".") {
		return false
	}
	if entry.IsDir() {
		return true
	}
	if entry.Type()&fileutil.ModeSymlink != 0 {
		info, err := fileutil.Stat(filepath.Join(skillsBase, entry.Name()))
		return err == nil && info.IsDir()
	}
	return false
}

// ResolveWorkspaceSkillsDir returns the canonical workspace skills directory for
// projectRoot, preferring `<projectRoot>/.zqk/skills` and falling back to
// `<projectRoot>/.agent/skills`. When both exist, it prefers the first candidate
// that contains at least one discovered skill pack; if neither contains skill
// packs, it returns the first existing directory.
func ResolveWorkspaceSkillsDir(projectRoot string) (string, bool) {
	candidates := []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir),
		filepath.Join(projectRoot, legacyWorkspaceAgentDirName, paths.SkillsSubdir),
	}
	firstExisting := ""
	for _, dir := range candidates {
		info, err := fileutil.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if firstExisting == "" {
			firstExisting = dir
		}
		if names, derr := DiscoverWorkspaceSkillNames(dir); derr == nil && len(names) > 0 {
			return dir, true
		}
	}
	if firstExisting != "" {
		return firstExisting, true
	}
	return "", false
}

// VerifyWorkspaceSkillSeals discovers workspace skill packs under projectRoot
// (preferring `.zqk/skills`, falling back to `.agent/skills`, and resolving
// symlinked skill directories) and verifies each pack's cryptographic seal via
// VerifySeal.
func VerifyWorkspaceSkillSeals(projectRoot string) (*WorkspaceSkillSealSummary, error) {
	skillsDir, found := ResolveWorkspaceSkillsDir(projectRoot)
	if !found {
		return &WorkspaceSkillSealSummary{
			DirFound: false,
		}, nil
	}

	names, err := DiscoverWorkspaceSkillNames(skillsDir)
	if err != nil {
		return nil, err
	}

	summary := &WorkspaceSkillSealSummary{
		SkillsDir:  skillsDir,
		DirFound:   true,
		SkillNames: names,
	}

	for _, name := range names {
		if filepath.Base(name) != name || name == "." || name == ".." {
			summary.Failed = append(summary.Failed, WorkspaceSkillSealFailure{
				Skill: name,
				Error: fmt.Sprintf("invalid skill name %q", name),
			})
			summary.FailedNames = append(summary.FailedNames, name)
			continue
		}
		skillDir := filepath.Join(skillsDir, name)
		res := VerifySkillDir(skillDir)
		if !res.Valid {
			summary.Failed = append(summary.Failed, WorkspaceSkillSealFailure{
				Skill: name,
				Error: res.Error,
			})
			summary.FailedNames = append(summary.FailedNames, name)
			continue
		}
		if raw, rerr := fileutil.ReadFile(filepath.Join(skillDir, "SKILL.md")); rerr == nil {
			if _, ksErr := CheckKernelSourceStatus(projectRoot, string(raw)); ksErr != nil {
				summary.Failed = append(summary.Failed, WorkspaceSkillSealFailure{
					Skill: name,
					Error: ksErr.Error(),
				})
				summary.FailedNames = append(summary.FailedNames, name)
				continue
			}
		}
		summary.Verified++
	}

	return summary, nil
}
