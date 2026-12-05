// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func findRepoRootForSkillTests(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("resolve abs dir: %v", err)
	}
	for {
		if fileutil.Exists(filepath.Join(dir, "go.mod")) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate repository root (go.mod)")
		}
		dir = parent
	}
}

// TestRepoKernelSkills_AllPassVerifySeal verifies that EVERY canonical skill pack
// under .zqk/skills/<name>/SKILL.md carries a valid SHA-256 frontmatter seal so
// seal drift is caught immediately in CI (issue #1535).
func TestRepoKernelSkills_AllPassVerifySeal(t *testing.T) {
	repoRoot := findRepoRootForSkillTests(t)
	skillsDir := filepath.Join(repoRoot, paths.ProjectDataDir, paths.SkillsSubdir)

	entries, err := fileutil.ReadDir(skillsDir)
	if err != nil {
		t.Fatalf("read %s: %v", skillsDir, err)
	}

	checked := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		skillPath := filepath.Join(skillsDir, entry.Name(), "SKILL.md")
		if !fileutil.Exists(skillPath) {
			continue
		}
		data, rerr := fileutil.ReadFile(skillPath)
		if rerr != nil {
			t.Fatalf("read %s: %v", skillPath, rerr)
		}
		res := VerifySeal(string(data))
		if !res.Valid {
			t.Errorf("skill %s (%s) failed VerifySeal: %s (run 'zqk skill seal %s')",
				entry.Name(), skillPath, res.Error, entry.Name())
		}
		checked++
	}
	if checked == 0 {
		t.Fatalf("expected at least one skill under %s", skillsDir)
	}
}

// TestBootstrapArchive_EmbeddedSkillsAndDefaultAgentSkills verifies that:
//  1. Any embedded SKILL.md inside pkg/bootstrap/archive/bootstrap.tar.gz passes VerifySeal.
//  2. All embedded scripts/default_agent_skills/*.yaml templates are valid YAML with
//     non-empty instructions, including the eval-backed ASK-SYSTEM-CODE-REVIEWER (#1537)
//     and ASK-COMMUNITY-ZQK-EXPERT field notes (#1535).
func TestBootstrapArchive_EmbeddedSkillsAndDefaultAgentSkills(t *testing.T) {
	repoRoot := findRepoRootForSkillTests(t)
	archivePath := filepath.Join(repoRoot, "pkg", "bootstrap", "archive", "bootstrap.tar.gz")

	raw, err := fileutil.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read bootstrap archive %s: %v", archivePath, err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	var defaultSkillCount int
	var foundCodeReviewer bool
	var foundZQKExpert bool

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar entry: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")

		if strings.HasSuffix(name, "/SKILL.md") || name == "SKILL.md" {
			data, rerr := io.ReadAll(tr)
			if rerr != nil {
				t.Fatalf("read embedded skill %s: %v", name, rerr)
			}
			res := VerifySeal(string(data))
			if !res.Valid {
				t.Errorf("embedded skill %s in bootstrap.tar.gz failed VerifySeal: %s", name, res.Error)
			}
		}

		if strings.HasPrefix(name, "scripts/default_agent_skills/") && strings.HasSuffix(name, ".yaml") {
			data, rerr := io.ReadAll(tr)
			if rerr != nil {
				t.Fatalf("read embedded default agent skill %s: %v", name, rerr)
			}
			var obj map[string]any
			if uerr := yaml.Unmarshal(data, &obj); uerr != nil {
				t.Errorf("invalid YAML in embedded %s: %v", name, uerr)
				continue
			}
			id, _ := obj["id"].(string)
			instructions, _ := obj["instructions"].(string)
			if strings.TrimSpace(id) == "" || strings.TrimSpace(instructions) == "" {
				t.Errorf("embedded default agent skill %s missing id or instructions", name)
				continue
			}
			defaultSkillCount++

			if id == "ASK-SYSTEM-CODE-REVIEWER" {
				foundCodeReviewer = true
				for _, needle := range []string{
					"RULE n: <finding> -> <required fix>",
					"PASS",
					".zqk/process/",
					"positive case",
					"negative",
					"criteria",
					"test_case",
					"Fail-closed",
					"Resource hygiene",
				} {
					if !strings.Contains(instructions, needle) {
						t.Errorf("embedded ASK-SYSTEM-CODE-REVIEWER missing required eval-backed rule text %q", needle)
					}
				}
			}
			if id == "ASK-COMMUNITY-ZQK-EXPERT" {
				foundZQKExpert = true
				for _, needle := range []string{
					"--req",
					"--goal",
					"zqk sync all",
					"zqk daemon recycle",
					"zqk object draft sweep",
					"zqk skill seal",
				} {
					if !strings.Contains(instructions, needle) {
						t.Errorf("embedded ASK-COMMUNITY-ZQK-EXPERT missing field note %q", needle)
					}
				}
			}
		}
	}

	if defaultSkillCount == 0 {
		t.Fatal("expected embedded scripts/default_agent_skills/*.yaml in bootstrap.tar.gz")
	}
	if !foundCodeReviewer {
		t.Error("expected ASK-SYSTEM-CODE-REVIEWER in bootstrap.tar.gz")
	}
	if !foundZQKExpert {
		t.Error("expected ASK-COMMUNITY-ZQK-EXPERT in bootstrap.tar.gz")
	}
}
