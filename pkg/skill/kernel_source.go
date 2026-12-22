// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const kernelSourceFrontmatterField = "kernel_source"

// CheckKernelSourceStatus verifies that a skill pack's declared `kernel_source` frontmatter
// resolves to an active (approved/in_progress/implemented/active) agent_skill object in
// <projectRoot>/.zqk/process/agent_skill(s).
//
// Returns ("", nil) when the pack has no kernel_source field or when <projectRoot>/.zqk/process
// does not exist (standalone skill pack fixture without a kernel process store).
func CheckKernelSourceStatus(projectRoot, skillContent string) (string, error) {
	kernelID := strings.TrimSpace(ExtractFrontmatterField(skillContent, kernelSourceFrontmatterField))
	if kernelID == "" || strings.TrimSpace(projectRoot) == "" {
		return "", nil
	}

	processDir := filepath.Join(projectRoot, paths.ProjectDataDir, "process")
	if _, err := fileutil.Stat(processDir); err != nil {
		logging.LogSwallowedError(err)
		return "", nil
	}

	status, found := lookupKernelSkillStatus(processDir, kernelID)
	if !found {
		return "", fmt.Errorf("kernel_source %s not found in kernel", kernelID)
	}
	if !isActiveKernelSkillStatus(status) {
		return status, fmt.Errorf("kernel_source %s is inactive (status: %s)", kernelID, status)
	}
	return status, nil
}

func isActiveKernelSkillStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "approved", "in_progress", "implemented", "active":
		return true
	default:
		return false
	}
}

func lookupKernelSkillStatus(processDir, kernelID string) (string, bool) {
	candidates := []struct {
		dir       string
		indexFile string
	}{
		{dir: filepath.Join(processDir, "agent_skill"), indexFile: ".agent_skill.index"},
		{dir: filepath.Join(processDir, "agent_skills"), indexFile: ".agent_skills.index"},
	}

	for _, c := range candidates {
		if _, err := fileutil.Stat(c.dir); err != nil {
			continue
		}
		// 1. Prefer CAS index if present so stale historical hash files are ignored.
		indexPath := filepath.Join(c.dir, c.indexFile)
		if rawIdx, err := fileutil.ReadFile(indexPath); err == nil {
			if status, ok := lookupStatusViaCASIndex(c.dir, rawIdx, kernelID); ok {
				return status, true
			}
			// Index exists for this directory; if the ID is not in the index, check the other dir.
			continue
		}

		// 2. Fallback: scan direct YAML files in lightweight workspaces without a CAS index.
		entries, err := fileutil.ReadDir(c.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".yaml" && ext != ".yml" {
				continue
			}
			raw, rerr := fileutil.ReadFile(filepath.Join(c.dir, ent.Name()))
			if rerr != nil {
				continue
			}
			var doc struct {
				ID     string `yaml:"id"`
				Status string `yaml:"status"`
			}
			if yaml.Unmarshal(raw, &doc) == nil && strings.EqualFold(strings.TrimSpace(doc.ID), kernelID) {
				return strings.TrimSpace(doc.Status), true
			}
		}
	}
	return "", false
}

func lookupStatusViaCASIndex(kindDir string, rawIdx []byte, kernelID string) (string, bool) {
	// Support both flat map[string]string and wrapped {"id_to_hash": map[string]string}.
	var flat map[string]string
	var hash string
	if json.Unmarshal(rawIdx, &flat) == nil && flat != nil {
		hash = strings.TrimSpace(flat[kernelID])
	}
	if hash == "" {
		var wrapped struct {
			IDToHash map[string]string `json:"id_to_hash"`
			Mappings map[string]string `json:"mappings"`
		}
		if json.Unmarshal(rawIdx, &wrapped) == nil {
			if wrapped.IDToHash != nil {
				hash = strings.TrimSpace(wrapped.IDToHash[kernelID])
			}
			if hash == "" && wrapped.Mappings != nil {
				hash = strings.TrimSpace(wrapped.Mappings[kernelID])
			}
		}
	}
	if hash == "" {
		return "", false
	}

	candidates := []string{
		filepath.Join(kindDir, hash+".yaml"),
		filepath.Join(kindDir, hash+".yml"),
	}
	if entries, err := fileutil.ReadDir(kindDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				candidates = append(candidates, filepath.Join(kindDir, ent.Name(), hash+".yaml"))
			}
		}
	}
	for _, p := range candidates {
		raw, err := fileutil.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Status string `yaml:"status"`
		}
		if yaml.Unmarshal(raw, &doc) == nil {
			return strings.TrimSpace(doc.Status), true
		}
	}
	return "", false
}
