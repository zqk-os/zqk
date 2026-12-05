package agentonboard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultEmbeddedSkillsDir = "scripts/default_agent_skills"
	defaultSkillSealVersion  = "1.0.0"
	defaultSkillSealIssuer   = "system:agent-onboard"
)

// SkillSyncResult summarizes the projection of kernel skills into workspace roots
// and the pruning of unmanaged snowflakes.
type SkillSyncResult struct {
	Dests        []string `json:"dests,omitempty"`
	Materialized []string `json:"materialized,omitempty"`
	Linked       []string `json:"linked,omitempty"`
	Skipped      []string `json:"skipped,omitempty"`
	Pruned       []string `json:"pruned,omitempty"`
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
	Written []string `json:"written,omitempty"`
	Skipped []string `json:"skipped,omitempty"`
}

type namedKernelSkill struct {
	slug string
	obj  map[string]any
}

// MaterializeKernelSkills materializes all kernel agent_skill objects (from CAS storage,
// .zqk/process/agent_skill YAML files, and embedded default skills) into canonical
// .zqk/skills/<slug>/SKILL.md files with valid cryptographic seals (passing skill.VerifySeal).
// Existing SKILL.md files are preserved untouched unless Force is true.
func MaterializeKernelSkills(ctx context.Context, opts MaterializeSkillsOptions) (*MaterializeSkillsResult, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	ctx, sec := ensureExportContext(ctx, opts.SecurityContext)

	skills, err := loadKernelAgentSkills(ctx, opts.ProjectRoot, opts.Storage, sec)
	if err != nil {
		return nil, err
	}

	res := &MaterializeSkillsResult{}
	for _, item := range skills {
		relSlash := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, item.slug, "SKILL.md"))
		absPath := filepath.Join(opts.ProjectRoot, filepath.FromSlash(relSlash))

		if pathExists(absPath) && !opts.Force {
			res.Skipped = append(res.Skipped, relSlash)
			continue
		}

		if opts.DryRun {
			res.Written = append(res.Written, relSlash)
			continue
		}

		content := RenderKernelSkillMarkdown(item.slug, item.obj)
		if err := fileutil.EnsureDir(filepath.Dir(absPath)); err != nil {
			return res, errfmt.Newf("ensure skill dir for %s", item.slug).Wrap(err)
		}
		if err := fileutil.WriteSecureFile(absPath, []byte(content)); err != nil {
			return res, errfmt.Newf("write skill file %s", relSlash).Wrap(err)
		}
		res.Written = append(res.Written, relSlash)
	}

	return res, nil
}

// RenderKernelSkillMarkdown renders a canonical, sealed SKILL.md document from a kernel
// agent_skill object. The rendered document always passes skill.VerifySeal.
func RenderKernelSkillMarkdown(slug string, skillObj map[string]any) string {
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

	instructions := strings.TrimSpace(objects.GetString(skillObj, objects.FieldKeyInstructions))
	if instructions == "" {
		instructions = fmt.Sprintf("# %s\n\n%s", title, desc)
	}
	instructions = paths.RewriteCanonicalCLIInvocations(instructions)
	body := "\n\n" + instructions + "\n"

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

	sealData := skill.GenerateSealData(body, version, defaultSkillSealIssuer, sealDate)
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n%s\n---%s",
		slug,
		strconv.Quote(desc),
		sealData,
		body,
	)
}

func deriveSkillSlug(obj map[string]any) string {
	if raw := strings.TrimSpace(objects.GetString(obj, "slug")); raw != "" {
		if slug := sanitizeKebabSlug(raw); slug != "" {
			return slug
		}
	}
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	if id != "" {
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
	return sanitizeKebabSlug(objects.GetString(obj, objects.FieldKeyTitle))
}

func isInactiveSkill(obj map[string]any) bool {
	status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
	return status == objects.ObjectStatusArchived || status == "deprecated"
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
		if isInactiveSkill(obj) {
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
func DefaultSkillDestinations(projectRoot string, detected []DetectedVendor, allVendors, headless bool) []string {
	if headless && !allVendors {
		return nil
	}
	var dests []string
	check := func(parentDir, dest string, vID VendorID) {
		if allVendors || pathExists(filepath.Join(projectRoot, filepath.FromSlash(parentDir))) || hasVendor(detected, vID) {
			dests = append(dests, filepath.ToSlash(dest))
		}
	}

	check(".cursor", ".cursor/skills", VendorIDE)
	check(".agent", ".agent/skills", VendorAgent)
	check(".ide", ".ide/skills", VendorIDE)
	check(".claude", ".claude/skills", VendorClaudeCode)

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
// (e.g. .agent/skills, .cursor/skills) as relative symlinks, and actively prunes
// any unmanaged snowflake files or directories that have no backing in the kernel.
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
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		skillMD := filepath.Join(kernelSkillsDir, name, "SKILL.md")
		if pathExists(skillMD) {
			validSkills[name] = true
		}
	}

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
						fi, lerr := os.Lstat(entryPath)
						if lerr != nil {
							continue
						}
						isSymlink := fi.Mode()&os.ModeSymlink != 0
						if !isSymlink && !force {
							// Safeguard: Never delete user-created directories or files without --force
							continue
						}
						if isSymlink && !force {
							// Only prune symlinks that actually point to .zqk/skills (orphaned projections)
							target, rerr := os.Readlink(entryPath)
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
			fi, lerr := os.Lstat(linkAbs)
			if lerr == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					curTarget, err := os.Readlink(linkAbs)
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
					if err := os.Symlink(targetRel, linkAbs); err != nil {
						return nil, errfmt.Newf("create skill symlink %s", rel).Wrap(err)
					}
				}
				continue
			}

			// New link
			res.Linked = append(res.Linked, rel)
			if !dryRun {
				if err := os.Symlink(targetRel, linkAbs); err != nil {
					return nil, errfmt.Newf("create skill symlink %s", rel).Wrap(err)
				}
			}
		}
	}

	return res, nil
}
