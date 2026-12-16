package agentonboard

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultEmbeddedSkillsDir = "scripts/default_agent_skills"
	defaultSkillSealVersion  = "1.0.0"
	defaultSkillSealIssuer   = "system:agent-onboard"
	skillFieldSlug           = "slug"
	skillFieldKernelSource   = "kernel_source"
	skillFilename            = "SKILL.md"
)

// generatedNanosHexSkillIDPattern matches auto-generated user-minted agent_skill IDs
// of the form ASK-<digits>-<hex> so slug derivation prefers the human title/name.
var generatedNanosHexSkillIDPattern = regexp.MustCompile(`(?i)^ASK-[0-9]{6,}-[0-9a-f]{4,}$`)

// SkillSyncResult summarizes the projection of kernel skills into workspace roots
// and the pruning of unmanaged snowflakes.
type SkillSyncResult struct {
	Dests        []string `json:"dests,omitempty"`
	Materialized []string `json:"materialized,omitempty"`
	Linked       []string `json:"linked,omitempty"`
	Skipped      []string `json:"skipped,omitempty"`
	Pruned       []string `json:"pruned,omitempty"`
	Rejected     []string `json:"rejected,omitempty"`
}

// MaterializeSkillsOptions configures materialization of kernel agent_skill objects
// into canonical .zqk/skills/<slug>/SKILL.md files.
type MaterializeSkillsOptions struct {
	ProjectRoot     string
	Storage         storage.ObjectStorageProvider // optional; falls back to storage factory + .zqk/process YAML + embedded defaults
	SecurityContext *pkgctx.SecurityContext       // optional; defaults to system security context
	DryRun          bool
	Force           bool
}

// MaterializeSkillsResult summarizes kernel skill materialization into .zqk/skills/.
type MaterializeSkillsResult struct {
	Written  []string `json:"written,omitempty"`
	Skipped  []string `json:"skipped,omitempty"`
	Pruned   []string `json:"pruned,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

type namedKernelSkill struct {
	slug string
	obj  map[string]any
}

type existingSkillDirInfo struct {
	slug         string
	rawContent   string
	bodyHash     string
	trimBodyHash string
}

type existingSkillDirIndex struct {
	bySlug         map[string]existingSkillDirInfo
	byKernelSource map[string]string
	byBodyHash     map[string]string
	byTrimBodyHash map[string]string
}

func scanExistingKernelSkillDirs(kernelSkillsDir string) existingSkillDirIndex {
	idx := existingSkillDirIndex{
		bySlug:         map[string]existingSkillDirInfo{},
		byKernelSource: map[string]string{},
		byBodyHash:     map[string]string{},
		byTrimBodyHash: map[string]string{},
	}
	if !pathExists(kernelSkillsDir) {
		return idx
	}
	entries, err := fileutil.ReadDir(kernelSkillsDir)
	if err != nil {
		return idx
	}
	dirNames := make([]string, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		dirNames = append(dirNames, ent.Name())
	}
	sort.Strings(dirNames)

	for _, dirName := range dirNames {
		skillPath := filepath.Join(kernelSkillsDir, dirName, skillFilename)
		rawBytes, rerr := fileutil.ReadFile(skillPath)
		if rerr != nil {
			continue
		}
		raw := string(rawBytes)
		body, _ := skill.ExtractBody(raw)
		bodyHash := skill.ComputeBodyHash(body)
		trimBodyHash := ""
		if trimmed := strings.TrimSpace(body); trimmed != "" {
			trimBodyHash = skill.ComputeBodyHash(trimmed)
		}
		idx.bySlug[dirName] = existingSkillDirInfo{
			slug:         dirName,
			rawContent:   raw,
			bodyHash:     bodyHash,
			trimBodyHash: trimBodyHash,
		}
		if ks := strings.TrimSpace(skill.ExtractFrontmatterField(raw, skillFieldKernelSource)); ks != "" {
			if _, exists := idx.byKernelSource[ks]; !exists {
				idx.byKernelSource[ks] = dirName
			}
		}
		if _, exists := idx.byBodyHash[bodyHash]; !exists {
			idx.byBodyHash[bodyHash] = dirName
		}
		if trimBodyHash != "" {
			if _, exists := idx.byTrimBodyHash[trimBodyHash]; !exists {
				idx.byTrimBodyHash[trimBodyHash] = dirName
			}
		}
	}
	return idx
}

func (idx existingSkillDirIndex) matchExistingSlug(skillID, renderedBody string) (string, bool) {
	if skillID != "" {
		if slug, ok := idx.byKernelSource[skillID]; ok {
			return slug, true
		}
	}
	bodyHash := skill.ComputeBodyHash(renderedBody)
	if slug, ok := idx.byBodyHash[bodyHash]; ok {
		return slug, true
	}
	if trimmed := strings.TrimSpace(renderedBody); trimmed != "" {
		if slug, ok := idx.byTrimBodyHash[skill.ComputeBodyHash(trimmed)]; ok {
			return slug, true
		}
	}
	return "", false
}

// MaterializeKernelSkills materializes all kernel agent_skill objects (from CAS storage,
// .zqk/process/agent_skill YAML files, and embedded default skills) into canonical
// .zqk/skills/<slug>/SKILL.md files with valid cryptographic seals (passing skill.VerifySeal).
// Existing SKILL.md files are preserved untouched unless Force is true. If an existing
// .zqk/skills/<other>/SKILL.md already matches an ASK object by kernel_source or body hash,
// it is adopted in place instead of creating a duplicate skill directory.
func MaterializeKernelSkills(ctx context.Context, opts MaterializeSkillsOptions) (*MaterializeSkillsResult, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	ctx, sec := ensureExportContext(ctx, opts.SecurityContext)

	skills, err := loadKernelAgentSkills(ctx, opts.ProjectRoot, opts.Storage, sec)
	if err != nil {
		return nil, err
	}

	kernelSkillsDir := filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	existingIdx := scanExistingKernelSkillDirs(kernelSkillsDir)

	res := &MaterializeSkillsResult{}
	activeSlugs := make(map[string]bool, len(skills))
	for _, item := range skills {
		targetSlug := item.slug
		relSlash := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, targetSlug, skillFilename))
		absPath := filepath.Join(opts.ProjectRoot, filepath.FromSlash(relSlash))

		skillID := strings.TrimSpace(objects.GetString(item.obj, objects.FieldKeyID))
		renderedBody := renderKernelSkillBody(targetSlug, item.obj)
		adopted := false
		if !pathExists(absPath) {
			if existingSlug, ok := existingIdx.matchExistingSlug(skillID, renderedBody); ok {
				targetSlug = existingSlug
				relSlash = filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, targetSlug, skillFilename))
				absPath = filepath.Join(opts.ProjectRoot, filepath.FromSlash(relSlash))
				adopted = true
			}
		}
		activeSlugs[targetSlug] = true

		if pathExists(absPath) && !opts.Force {
			shouldRefreshAdopted := false
			if adopted {
				if info, ok := existingIdx.bySlug[targetSlug]; ok {
					renderedTrimHash := skill.ComputeBodyHash(strings.TrimSpace(renderedBody))
					bodyMatches := info.bodyHash == skill.ComputeBodyHash(renderedBody) ||
						(info.trimBodyHash != "" && info.trimBodyHash == renderedTrimHash)
					if bodyMatches && !skill.VerifySeal(info.rawContent).Valid {
						shouldRefreshAdopted = true
					}
				}
			}
			if !shouldRefreshAdopted {
				res.Skipped = append(res.Skipped, relSlash)
				continue
			}
		}

		companions, compErr := objects.ExtractCompanionFiles(item.obj)
		if compErr != nil {
			return res, errfmt.Newf("invalid companion_files for %s", targetSlug).Wrap(compErr)
		}

		if opts.DryRun {
			res.Written = append(res.Written, relSlash)
			continue
		}

		content, renderErr := renderKernelSkillMarkdownWithCompanions(targetSlug, item.obj, companions)
		if renderErr != nil {
			return res, errfmt.Newf("render skill pack %s", targetSlug).Wrap(renderErr)
		}
		skillDirAbs := filepath.Dir(absPath)
		if err := fileutil.EnsureDir(skillDirAbs); err != nil {
			return res, errfmt.Newf("ensure skill dir for %s", targetSlug).Wrap(err)
		}
		if err := fileutil.WriteSecureFile(absPath, []byte(content)); err != nil {
			return res, errfmt.Newf("write skill file %s", relSlash).Wrap(err)
		}
		if err := materializeSkillCompanionFiles(skillDirAbs, companions); err != nil {
			return res, errfmt.Newf("materialize companion files for %s", targetSlug).Wrap(err)
		}
		res.Written = append(res.Written, relSlash)
	}

	// Prune previously materialized kernel skill packs whose kernel_source is no longer active (#2721).
	// Hand-authored packs (no kernel_source) are never removed; hand-edited kernel packs (broken seal)
	// are left alone and reported as warnings unless Force is set.
	existingSlugs := make([]string, 0, len(existingIdx.bySlug))
	for slug := range existingIdx.bySlug {
		existingSlugs = append(existingSlugs, slug)
	}
	sort.Strings(existingSlugs)
	for _, slug := range existingSlugs {
		if activeSlugs[slug] {
			continue
		}
		info := existingIdx.bySlug[slug]
		ks := strings.TrimSpace(skill.ExtractFrontmatterField(info.rawContent, skillFieldKernelSource))
		if ks == "" {
			continue
		}
		relDirSlash := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, slug))
		dirAbs := filepath.Join(opts.ProjectRoot, filepath.FromSlash(relDirSlash))
		if !opts.Force && !skill.VerifySkillDir(dirAbs).Valid {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s has local edits (kernel_source %s is no longer active); leaving untouched — re-run with --force to prune", relDirSlash, ks))
			continue
		}
		res.Pruned = append(res.Pruned, relDirSlash)
		if !opts.DryRun {
			if err := paths.MustNotDestroyProjectRoot(opts.ProjectRoot, dirAbs); err != nil {
				return res, err
			}
			if err := fileutil.RemoveAll(dirAbs); err != nil {
				return res, errfmt.Newf("prune inactive skill dir %s", relDirSlash).Wrap(err)
			}
		}
	}

	return res, nil
}

func resolveKernelSkillMeta(slug string, skillObj map[string]any) (string, string) {
	title := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyTitle))
	if title == "" {
		title = slug
	}
	desc := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyInstructionsSummary))
	if desc == "" {
		desc = conciseSummaryLine(objects.GetString(skillObj, objects.FieldKeyDescription))
	}
	if desc == "" {
		desc = title
	}
	desc = strings.ReplaceAll(strings.Join(strings.Fields(desc), " "), "---", "--")
	return title, desc
}

func renderKernelSkillBody(slug string, skillObj map[string]any) string {
	title, desc := resolveKernelSkillMeta(slug, skillObj)

	instructions := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyInstructions))
	if instructions == "" {
		instructions = fmt.Sprintf("# %s\n\n%s", title, desc)
	}
	instructions = paths.RewriteCanonicalCLIInvocations(instructions)
	return "\n\n" + instructions + "\n"
}

// RenderKernelSkillMarkdown renders a canonical, sealed SKILL.md document from a kernel
// agent_skill object. When companion_files are declared on skillObj, their deterministic
// manifest hash is bound into the frontmatter seal. The rendered document always passes
// skill.VerifySeal (and skill.VerifySkillDir once companions are materialized).
func RenderKernelSkillMarkdown(slug string, skillObj map[string]any) string {
	companions, err := objects.ExtractCompanionFiles(skillObj)
	if err != nil {
		companions = nil
	}
	rendered, renderErr := renderKernelSkillMarkdownWithCompanions(slug, skillObj, companions)
	if renderErr != nil {
		rendered, _ = renderKernelSkillMarkdownWithCompanions(slug, skillObj, nil)
	}
	return rendered
}

func renderKernelSkillMarkdownWithCompanions(slug string, skillObj map[string]any, companions map[string]string) (string, error) {
	_, desc := resolveKernelSkillMeta(slug, skillObj)
	body := renderKernelSkillBody(slug, skillObj)

	version := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeySchemaVersion))
	if version == "" {
		version = defaultSkillSealVersion
	}

	sealDate := time.Now().UTC().Truncate(time.Second)
	for _, field := range []string{objects.FieldKeyUpdatedAt, objects.FieldKeyCreatedAt} {
		if rawDate := strings.TrimSpace(objects.GetString(skillObj, field)); rawDate != "" {
			if parsed, err := time.Parse(time.RFC3339, rawDate); err == nil {
				sealDate = parsed.UTC()
				break
			}
		}
	}

	sealData, _, err := skill.GenerateSealDataWithCompanions(
		body,
		skill.CompanionBytesFromStrings(companions),
		version,
		defaultSkillSealIssuer,
		sealDate,
	)
	if err != nil {
		return "", err
	}
	var header strings.Builder
	header.WriteString("---\n")
	header.WriteString("name: " + slug + "\n")
	header.WriteString("description: " + strconv.Quote(desc) + "\n")
	if id := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyID)); id != "" {
		header.WriteString(skillFieldKernelSource + ": " + id + "\n")
	}
	header.WriteString(sealData + "\n")
	header.WriteString("---")
	header.WriteString(body)
	return header.String(), nil
}

func materializeSkillCompanionFiles(skillDir string, companions map[string]string) error {
	if len(companions) == 0 {
		return nil
	}
	relPaths := make([]string, 0, len(companions))
	for relPath := range companions {
		relPaths = append(relPaths, relPath)
	}
	sort.Strings(relPaths)

	for _, relPath := range relPaths {
		cleanRel, err := objects.ValidateCompanionFilePath(relPath)
		if err != nil {
			return err
		}
		destAbs, err := safepath.JoinUnderRoot(skillDir, filepath.FromSlash(cleanRel))
		if err != nil {
			return err
		}
		if err := fileutil.EnsureDir(filepath.Dir(destAbs)); err != nil {
			return errfmt.Newf("ensure companion dir for %s", cleanRel).Wrap(err)
		}
		if err := fileutil.WriteSecureFile(destAbs, []byte(companions[relPath])); err != nil {
			return errfmt.Newf("write companion file %s", cleanRel).Wrap(err)
		}
	}
	return nil
}

// DeriveSkillSlug derives a clean kebab-case skill directory and frontmatter slug
// from an agent_skill object. Explicit slug/name fields win; semantic IDs like
// ASK-SYSTEM-ARCH-DESIGN produce short slugs (arch-design); generated nanos-hex IDs
// (ASK-<digits>-<hex>) derive their slug from title before falling back to the ID.
func DeriveSkillSlug(obj map[string]any) string {
	if raw := strings.TrimSpace(objects.GetString(obj, skillFieldSlug)); raw != "" {
		if slug := sanitizeKebabSlug(raw); slug != "" {
			return slug
		}
	}
	if raw := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyName)); raw != "" {
		if slug := sanitizeKebabSlug(raw); slug != "" {
			return slug
		}
	}
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	if id != "" && !generatedNanosHexSkillIDPattern.MatchString(id) {
		raw := id
		upper := strings.ToUpper(raw)
		for _, prefix := range []string{"ASK-COMMUNITY-", "ASK-DEFAULT-", "ASK-SYSTEM-", "ASK-"} {
			if strings.HasPrefix(upper, prefix) {
				raw = raw[len(prefix):]
				break
			}
		}
		if slug := sanitizeKebabSlug(raw); slug != "" {
			return slug
		}
	}
	if slug := sanitizeKebabSlug(objects.GetString(obj, objects.FieldKeyTitle)); slug != "" {
		return slug
	}
	if id != "" {
		raw := id
		upper := strings.ToUpper(raw)
		if strings.HasPrefix(upper, "ASK-") {
			raw = raw[len("ASK-"):]
		}
		return sanitizeKebabSlug(raw)
	}
	return ""
}

func deriveSkillSlug(obj map[string]any) string {
	return DeriveSkillSlug(obj)
}

func isActiveExportableSkill(obj map[string]any) bool {
	status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
	switch status {
	case objects.ObjectStatusApproved,
		objects.ObjectStatusInProgress,
		objects.ObjectStatusImplemented,
		objects.ObjectStatusActive:
		return true
	default:
		return false
	}
}

func loadKernelAgentSkills(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	sec *pkgctx.SecurityContext,
) ([]namedKernelSkill, error) {
	_, skillsByID, err := loadApprovedPersonasAndSkills(ctx, projectRoot, sp, sec)
	if err != nil {
		return nil, err
	}

	// Supplement with embedded default skills from the bootstrap archive so all default
	// kernel skills are materialized even before CAS seeding or when SkipSeat is set.
	if embeddedFiles, err := bootstrap.ReadEmbeddedDir(defaultEmbeddedSkillsDir); err == nil {
		names := make([]string, 0, len(embeddedFiles))
		for name := range embeddedFiles {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".yaml" && ext != ".yml" {
				continue
			}
			var obj map[string]any
			if yerr := yaml.Unmarshal(embeddedFiles[name], &obj); yerr != nil || obj == nil {
				continue
			}
			id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
			if id == "" {
				continue
			}
			if _, exists := skillsByID[id]; !exists {
				skillsByID[id] = obj
			}
		}
	}

	ids := make([]string, 0, len(skillsByID))
	for id := range skillsByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	bySlug := make(map[string]map[string]any, len(ids))
	for _, id := range ids {
		obj := skillsByID[id]
		if !isActiveExportableSkill(obj) {
			continue
		}
		slug := deriveSkillSlug(obj)
		if slug == "" {
			continue
		}
		if _, exists := bySlug[slug]; !exists {
			bySlug[slug] = obj
		}
	}

	slugs := make([]string, 0, len(bySlug))
	for slug := range bySlug {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	out := make([]namedKernelSkill, 0, len(slugs))
	for _, slug := range slugs {
		out = append(out, namedKernelSkill{slug: slug, obj: bySlug[slug]})
	}
	return out, nil
}

// DefaultSkillDestinations returns the relative workspace destination paths for skill projection.
// Destinations are active if their parent marker exists on disk, or if allVendors is true.
// In headless mode (unless allVendors is set), no IDE skill destinations are activated.
//
// Antigravity reads <workspace>/.agents/skills/<slug>/SKILL.md (with .agent/skills retained
// for backward compatibility). Cursor natively reads .claude/skills/ in addition to
// .cursor/skills/, so .cursor/skills is skipped whenever .claude/skills is projected in the
// same workspace to prevent duplicate skill entries in Cursor.
func DefaultSkillDestinations(projectRoot string, detected []DetectedVendor, allVendors, headless bool) []string {
	if headless && !allVendors {
		return nil
	}
	var dests []string

	claudeActive := allVendors ||
		pathExists(filepath.Join(projectRoot, ".claude")) ||
		hasVendor(detected, VendorClaudeCode)
	agentActive := allVendors ||
		pathExists(filepath.Join(projectRoot, ".agent")) ||
		hasVendor(detected, VendorAgent)
	agentsSkillsActive := agentActive ||
		pathExists(filepath.Join(projectRoot, ".agents", "skills")) ||
		(hasVendor(detected, VendorAgentsMD) && !claudeActive)
	cursorActive := !claudeActive && (pathExists(filepath.Join(projectRoot, ".cursor")) ||
		hasVendor(detected, VendorCursor) ||
		hasVendor(detected, VendorIDE))

	if agentsSkillsActive {
		dests = append(dests, ".agents/skills")
	}
	if agentActive {
		dests = append(dests, ".agent/skills")
	}
	if cursorActive {
		dests = append(dests, ".cursor/skills")
	}
	if claudeActive {
		dests = append(dests, ".claude/skills")
	}

	return dests
}

func hasVendor(detected []DetectedVendor, id VendorID) bool {
	for _, d := range detected {
		if d.ID == id {
			return true
		}
	}
	return false
}

// SyncSkills synchronizes kernel skills from .zqk/skills into workspace skill roots
// (e.g. .agents/skills, .agent/skills, .claude/skills, .cursor/skills) as relative symlinks,
// and actively prunes any unmanaged snowflake files or directories that have no backing in the kernel.
func SyncSkills(projectRoot string, detected []DetectedVendor, allVendors, headless, dryRun, force bool) (*SkillSyncResult, error) {
	res := &SkillSyncResult{}
	kernelSkillsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	if !pathExists(kernelSkillsDir) {
		return res, nil
	}

	// 1. Enumerate valid kernel skill packs
	entries, err := fileutil.ReadDir(kernelSkillsDir)
	if err != nil {
		return nil, errfmt.Newf("read kernel skills dir %s", kernelSkillsDir).Wrap(err)
	}

	validSkills := make(map[string]bool)
	var sealFailures []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		skillDir := filepath.Join(kernelSkillsDir, name)
		skillMD := filepath.Join(skillDir, "SKILL.md")
		if !pathExists(skillMD) {
			continue
		}
		verifyRes := skill.VerifySkillDir(skillDir)
		if !verifyRes.Valid {
			res.Rejected = append(res.Rejected, name)
			sealFailures = append(sealFailures, fmt.Sprintf("%s (%s)", name, verifyRes.Error))
			continue
		}
		validSkills[name] = true
	}
	sort.Strings(res.Rejected)
	sort.Strings(sealFailures)

	// 2. Identify destination directories
	dests := DefaultSkillDestinations(projectRoot, detected, allVendors, headless)
	res.Dests = dests
	if len(dests) == 0 {
		return res, nil
	}

	var sortedSkills []string
	for s := range validSkills {
		sortedSkills = append(sortedSkills, s)
	}
	sort.Strings(sortedSkills)

	for _, destRel := range dests {
		destAbs := filepath.Join(projectRoot, filepath.FromSlash(destRel))

		// Step A: Prune orphaned kernel skill symlinks (or unmanaged snowflakes if force is set)
		if pathExists(destAbs) {
			destEntries, err := fileutil.ReadDir(destAbs)
			if err == nil {
				for _, de := range destEntries {
					name := de.Name()
					if strings.HasPrefix(name, ".") {
						continue
					}
					if !validSkills[name] {
						entryPath := filepath.Join(destAbs, name)
						fi, lerr := fileutil.Lstat(entryPath)
						if lerr != nil {
							continue
						}
						isSymlink := fi.Mode()&fileutil.ModeSymlink != 0
						if !isSymlink && !force {
							// Safeguard: Never delete user-created directories or files without --force
							continue
						}
						if isSymlink && !force {
							// Only prune symlinks that actually point to .zqk/skills (orphaned projections)
							target, rerr := fileutil.Readlink(entryPath)
							if rerr != nil || !strings.Contains(filepath.ToSlash(target), paths.SkillsSubdir) {
								continue
							}
						}

						rel := filepath.ToSlash(filepath.Join(destRel, name))
						res.Pruned = append(res.Pruned, rel)
						if !dryRun {
							if err := paths.MustNotDestroyProjectRoot(projectRoot, entryPath); err != nil {
								return nil, err
							}
							if !isSymlink {
								// Preserve user-authored skill directory under .zqk/backups/agent-onboard/ before removing (#2806).
								backupAbs := filepath.Join(projectRoot, paths.ProjectDataDir, "backups", "agent-onboard", filepath.FromSlash(rel))
								if mkErr := fileutil.EnsureDir(filepath.Dir(backupAbs)); mkErr == nil {
									_ = fileutil.RemoveAll(backupAbs)
									if mvErr := fileutil.Rename(entryPath, backupAbs); mvErr == nil {
										continue
									}
								}
							}
							_ = fileutil.RemoveAll(entryPath)
						}
					}
				}
			}
		}

		// Step B: Project valid kernel skills
		if len(sortedSkills) == 0 {
			continue
		}

		if !dryRun {
			if err := fileutil.EnsureDir(destAbs); err != nil {
				return nil, errfmt.Newf("ensure dest dir %s", destRel).Wrap(err)
			}
		}

		for _, skillName := range sortedSkills {
			rel := filepath.ToSlash(filepath.Join(destRel, skillName))
			targetRel, relErr := filepath.Rel(destAbs, filepath.Join(kernelSkillsDir, skillName))
			if relErr != nil {
				targetRel = "../../" + filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, skillName))
			} else {
				targetRel = filepath.ToSlash(targetRel)
			}
			linkAbs := filepath.Join(destAbs, skillName)

			// Check existing link/file state
			fi, lerr := fileutil.Lstat(linkAbs)
			if lerr == nil {
				if fi.Mode()&fileutil.ModeSymlink != 0 {
					curTarget, err := fileutil.Readlink(linkAbs)
					if err == nil && filepath.Clean(curTarget) == filepath.Clean(targetRel) {
						res.Skipped = append(res.Skipped, rel)
						continue
					}
				} else if !force {
					// Non-symlink existing file/directory collides with kernel skill!
					// Refuse to clobber user content unless force is set.
					return nil, errfmt.Errorf("cannot project skill %s: destination %s is an existing non-symlink file or directory (use --force to overwrite)", skillName, rel)
				}
				// Broken link or wrong target or force overwrite: update to symlink
				res.Linked = append(res.Linked, rel)
				if !dryRun {
					if err := paths.MustNotDestroyProjectRoot(projectRoot, linkAbs); err != nil {
						return nil, err
					}
					_ = fileutil.RemoveAll(linkAbs)
					if err := fileutil.Symlink(targetRel, linkAbs); err != nil {
						return nil, errfmt.Newf("create skill symlink %s", rel).Wrap(err)
					}
				}
				continue
			}

			// New link
			res.Linked = append(res.Linked, rel)
			if !dryRun {
				if err := fileutil.Symlink(targetRel, linkAbs); err != nil {
					return nil, errfmt.Newf("create skill symlink %s", rel).Wrap(err)
				}
			}
		}
	}

	if len(sealFailures) > 0 {
		return res, errfmt.Errorf("skill seal verification failed for %d skill(s) (refused to link): %s (run 'zqk skill verify <name>' or re-seal with 'zqk skill seal <name>')",
			len(sealFailures), strings.Join(sealFailures, "; "))
	}

	return res, nil
}
