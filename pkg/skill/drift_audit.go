package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type DriftIssue struct {
	SkillName   string
	IssueType   string // "MissingInPrimary", "MissingInSecondary", "MtimeMismatch"
	Description string
}

type Auditor struct {
	PrimaryDir   string
	SecondaryDir string
}

func NewDriftAuditor(projectRoot string) *Auditor {
	return &Auditor{
		PrimaryDir:   filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir),
		SecondaryDir: filepath.Join(projectRoot, "skills"),
	}
}

func (a *Auditor) Audit() ([]DriftIssue, error) {
	if a == nil {
		return nil, fmt.Errorf("skill drift auditor is nil")
	}
	var issues []DriftIssue

	primarySkills, err := a.readSkills(a.PrimaryDir)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read primary skills: %w", err)
	}

	secondarySkills, err := a.readSkills(a.SecondaryDir)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read secondary skills: %w", err)
	}

	for name, primaryMtime := range primarySkills {
		secondaryMtime, exists := secondarySkills[name]
		if !exists {
			issues = append(issues, DriftIssue{
				SkillName:   name,
				IssueType:   "MissingInSecondary",
				Description: fmt.Sprintf("Skill %s is in %s but missing in %s", name, a.PrimaryDir, a.SecondaryDir),
			})
			continue
		}

		// Check mtime alignment, allow small tolerance if needed but default to equal
		if !primaryMtime.Equal(secondaryMtime) {
			issues = append(issues, DriftIssue{
				SkillName:   name,
				IssueType:   "MtimeMismatch",
				Description: fmt.Sprintf("Skill %s has mtime mismatch (primary: %s, secondary: %s)", name, primaryMtime.UTC().Format(time.RFC3339), secondaryMtime.UTC().Format(time.RFC3339)),
			})
		}
	}

	for name := range secondarySkills {
		if _, exists := primarySkills[name]; !exists {
			issues = append(issues, DriftIssue{
				SkillName:   name,
				IssueType:   "MissingInPrimary",
				Description: fmt.Sprintf("Skill %s is in %s but missing in %s", name, a.SecondaryDir, a.PrimaryDir),
			})
		}
	}

	sort.Slice(issues, func(i, j int) bool {
		if issues[i].SkillName != issues[j].SkillName {
			return issues[i].SkillName < issues[j].SkillName
		}
		return issues[i].IssueType < issues[j].IssueType
	})

	return issues, nil
}

func (a *Auditor) readSkills(dir string) (map[string]time.Time, error) {
	skills := make(map[string]time.Time)
	if strings.TrimSpace(dir) == "" {
		return skills, nil
	}

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return skills, err
	}

	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}

		skillMdPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		stat, err := fileutil.Stat(skillMdPath)
		if err == nil {
			skills[entry.Name()] = stat.ModTime().UTC()
		}
	}

	return skills, nil
}
