package agentonboard

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// VerifyAgentsOptions configures verification of exported host agents and bound skill packs.
type VerifyAgentsOptions struct {
	ProjectRoot     string
	Vendor          VendorID
	Storage         storage.ObjectStorageProvider
	SecurityContext *pkgctx.SecurityContext
}

// VerifyAgentsResult summarizes verification of exported persona agents and skill packs.
type VerifyAgentsResult struct {
	OK            bool     `json:"ok"`
	Vendor        VendorID `json:"vendor"`
	PersonaCount  int      `json:"persona_count"`
	CheckedSkills int      `json:"checked_skills"`
	CheckedAgents int      `json:"checked_agents"`
	StaleSkills   []string `json:"stale_skills,omitempty"`
	StaleAgents   []string `json:"stale_agents,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}

// VerifyHostAgents verifies that exported host-native subagent files and their bound
// kernel skill packs exist, pass seal verification, and are fresh relative to kernel objects.
func VerifyHostAgents(ctx context.Context, opts VerifyAgentsOptions) (*VerifyAgentsResult, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	vendor := normalizeExportVendor(opts.Vendor)
	if vendor != VendorClaudeCode {
		return nil, errfmt.Errorf("unsupported roster verify vendor %q: currently supported: %s", opts.Vendor, VendorClaudeCode)
	}
	_, readyPersonas, skillsByID, err := loadReadyExportPersonas(ctx, opts.ProjectRoot, opts.Storage, opts.SecurityContext, nil)
	if err != nil {
		return nil, err
	}

	res := &VerifyAgentsResult{
		OK:           true,
		Vendor:       vendor,
		PersonaCount: len(readyPersonas),
	}

	packPaths := verifyBoundSkillPacks(opts.ProjectRoot, readyPersonas, skillsByID, res)
	verifyExportedPersonaAgents(opts.ProjectRoot, readyPersonas, skillsByID, packPaths, res)
	res.OK = len(res.Errors) == 0
	return res, nil
}

func verifyBoundSkillPacks(
	projectRoot string,
	personas []map[string]any,
	skillsByID map[string]map[string]any,
	res *VerifyAgentsResult,
) map[string]string {
	owners, ids := sortedBoundSkillOwners(personas)
	packPaths := make(map[string]string, len(owners))
	if len(owners) == 0 {
		return packPaths
	}
	slugOwners := materializableSlugOwners(skillsByID)

	for _, id := range ids {
		skillObj := skillsByID[id]
		if skillObj == nil || objects.IsPlaceholderSkillInstructions(skillObj) || !isActiveExportableSkill(skillObj) {
			continue
		}
		res.CheckedSkills++
		relSlash, slug, ok := resolveExpectedSkillPackRel(projectRoot, id, skillObj, slugOwners)
		if !ok {
			continue
		}
		packPaths[id] = relSlash
		absPath := filepath.Join(projectRoot, filepath.FromSlash(relSlash))
		rawBytes, readErr := fileutil.ReadFile(absPath)
		if readErr != nil {
			res.StaleSkills = append(res.StaleSkills, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("missing skill pack %s for %s", relSlash, id))
			continue
		}
		skillDirAbs := filepath.Dir(absPath)
		if vres := skill.VerifySkillDir(skillDirAbs); !vres.Valid {
			res.StaleSkills = append(res.StaleSkills, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("skill pack %s failed seal verification: %s", relSlash, vres.Error))
			continue
		}
		rawContent := string(rawBytes)
		body, hasFM := skill.ExtractBody(rawContent)
		if !hasFM {
			body = rawContent
		}
		companions, compErr := objects.ExtractCompanionFiles(skillObj)
		if compErr != nil {
			res.StaleSkills = append(res.StaleSkills, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("invalid companion_files on %s: %v", id, compErr))
			continue
		}
		renderedBody := renderKernelSkillBody(slug, skillObj)
		if isExportedSkillPackStale(rawContent, skill.ComputeBodyHash(body), slug, skillObj, renderedBody, companions) {
			res.StaleSkills = append(res.StaleSkills, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("skill pack %s is stale relative to %s (run '%s' to refresh)", relSlash, id, paths.CLIUsage("agent", "roster", "export")))
		}
	}
	return packPaths
}

func resolveExpectedSkillPackRel(projectRoot, id string, skillObj map[string]any, slugOwners map[string]string) (string, string, bool) {
	slug := DeriveSkillSlug(skillObj)
	if declared := declaredSkillPackPath(skillObj); declared != "" && pathExists(filepath.Join(projectRoot, filepath.FromSlash(declared))) {
		return declared, slug, true
	}
	if slug == "" || slugOwners[slug] != id {
		return "", "", false
	}
	relSlash := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, slug, skillFilename))
	return relSlash, slug, true
}

func verifyExportedPersonaAgents(
	projectRoot string,
	personas []map[string]any,
	skillsByID map[string]map[string]any,
	packPaths map[string]string,
	res *VerifyAgentsResult,
) {
	usedSlugs := make(map[string]int, len(personas))
	for _, persona := range personas {
		baseSlug := derivePersonaAgentSlug(persona)
		slug := baseSlug
		if n := usedSlugs[baseSlug]; n > 0 {
			slug = fmt.Sprintf("%s-%d", baseSlug, n+1)
		}
		usedSlugs[baseSlug]++

		relSlash := filepath.ToSlash(filepath.Join(claudeAgentsRelDir, slug+".md"))
		res.CheckedAgents++
		abs := filepath.Join(projectRoot, filepath.FromSlash(relSlash))
		rawBytes, readErr := fileutil.ReadFile(abs)
		if readErr != nil {
			res.StaleAgents = append(res.StaleAgents, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("missing exported agent %s", relSlash))
			continue
		}
		recordedHash, existingBody, hasMarker := parseGeneratedDirective(string(rawBytes))
		if !hasMarker {
			continue
		}
		desiredHash := directiveBodyHash(renderClaudeCodeAgentMarkdown(persona, slug, skillsByID, packPaths))
		actualHash := directiveBodyHash(existingBody)
		if actualHash != recordedHash || actualHash != desiredHash {
			res.StaleAgents = append(res.StaleAgents, relSlash)
			res.Errors = append(res.Errors, fmt.Sprintf("exported agent %s is stale or locally modified (run '%s' to refresh)", relSlash, paths.CLIUsage("agent", "roster", "export")))
		}
	}
}
