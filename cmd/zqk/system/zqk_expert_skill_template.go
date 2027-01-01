package system

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	zqkExpertSkillSlug       = "zqk-expert"
	skillMarkdownFilename    = "SKILL.md"
	skillSealIssuerCLI       = "system:cli"
	skillSealIssuerOnboard   = "system:agent-onboard"
	skillFrontmatterHash     = "seal_hash"
	skillFrontmatterIssuer   = "seal_issuer"
	skillFrontmatterKernelID = "kernel_source"
)

// SyncBuiltinSkillsResult summarizes built-in skill file refresh status on upgrade.
type SyncBuiltinSkillsResult struct {
	Updated  []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	Outdated []string `json:"outdated,omitempty" yaml:"outdated,omitempty"`
	UpToDate []string `json:"up_to_date,omitempty" yaml:"up_to_date,omitempty"`
	Skipped  []string `json:"skipped,omitempty" yaml:"skipped,omitempty"`
}

// knownBuiltinZQKExpertSealHashes lists historical seal_hash values shipped in official
// zqk-expert built-in releases so upgrades can safely refresh unmodified built-in copies.
var knownBuiltinZQKExpertSealHashes = map[string]bool{
	"53d963ff3c8a861178125d60a75a428378c0b59951d265cc8877b1c65b5674d9": true, // v1.0.0 / v0.11.3
	"3ea23e7c5756ab92876d5e70da62033c30ffecacf5f45f2289f2db7311a6b1a2": true, // v1.1.1
	"b44627ed56d316c26300df18c8ed65fffdbb3728ba0133acf8bca87c3ddfc5d0": true, // v1.2.0 pre-csnap
	"49aa074bda602816bd407c1e45b75a08536f2670c4440eb9944988c3cf9ca556": true, // v1.2.0 pre-secretstore/pki/binstore
}

// knownBuiltinZQKExpertBodyHashes lists historical body SHA-256 digests shipped in official
// zqk-expert built-in releases (including stale-sealed releases) so unmodified built-in
// copies are refreshed while any user-edited body is preserved untouched.
var knownBuiltinZQKExpertBodyHashes = map[string]bool{
	"53d963ff3c8a861178125d60a75a428378c0b59951d265cc8877b1c65b5674d9": true, // v1.0.0 original body
	"1929d9abd6d1df33754bc7e4db2a3848f7049d8625edbc4658ec1473e9c7575e": true, // v0.11.3 shipped body
	"3ea23e7c5756ab92876d5e70da62033c30ffecacf5f45f2289f2db7311a6b1a2": true, // v1.1.1 original body
	"a40eaec1da78ab421b15196ac192043ad88525da1f4ed91ebdeafa12373a89a6": true, // v1.1.1 repo body
	"b44627ed56d316c26300df18c8ed65fffdbb3728ba0133acf8bca87c3ddfc5d0": true, // v1.2.0 pre-csnap body
	"49aa074bda602816bd407c1e45b75a08536f2670c4440eb9944988c3cf9ca556": true, // v1.2.0 pre-secretstore/pki/binstore body
}

// isRefreshableBuiltinZQKExpert returns true when existingContent is either a legacy
// pre-seal zqk-expert (no seal_hash frontmatter at all) or matches a known unmodified
// built-in zqk-expert skill shipped by a previous release, ensuring user-edited sealed
// copies are never clobbered during upgrades.
func isRefreshableBuiltinZQKExpert(existingContent string) bool {
	if existingContent == ZQKExpertSkillContent {
		return false
	}
	declaredHash := skill.ExtractFrontmatterField(existingContent, skillFrontmatterHash)
	if declaredHash == emptyValue {
		// Legacy pre-seal zqk-expert (e.g., v0.9.3) had no seal_hash frontmatter at all
		// and fails `zqk skill verify --all`; refresh it to the current sealed built-in copy.
		return true
	}
	issuer := skill.ExtractFrontmatterField(existingContent, skillFrontmatterIssuer)
	if issuer != skillSealIssuerCLI {
		return false
	}
	body, ok := skill.ExtractBody(existingContent)
	if !ok {
		return false
	}
	bodyHash := skill.ComputeBodyHash(body)
	if knownBuiltinZQKExpertBodyHashes[bodyHash] {
		return true
	}
	if knownBuiltinZQKExpertSealHashes[declaredHash] && skill.VerifySeal(existingContent).Valid {
		return true
	}
	return false
}

// SyncBuiltinSkills ensures canonical built-in skills under .zqk/skills/ exist and refreshes
// unmodified built-in copies (including legacy unsealed zqk-expert and stale seeded
// agent_skill objects/exports) from older releases without clobbering user-modified skills.
func SyncBuiltinSkills(projectRoot string, dryRun bool) (*SyncBuiltinSkillsResult, error) {
	res := &SyncBuiltinSkillsResult{}
	if projectRoot == emptyValue {
		return res, nil
	}

	if err := syncZQKExpertSkillFile(projectRoot, dryRun, res); err != nil {
		return res, err
	}
	if err := syncSeededAgentSkills(projectRoot, dryRun, res); err != nil {
		return res, err
	}

	for _, list := range []*[]string{&res.Updated, &res.Outdated, &res.UpToDate, &res.Skipped} {
		sort.Strings(*list)
	}
	return res, nil
}

func syncZQKExpertSkillFile(projectRoot string, dryRun bool, res *SyncBuiltinSkillsResult) error {
	zqkSkillsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir, zqkExpertSkillSlug)
	zqkSkillPath := filepath.Join(zqkSkillsDir, skillMarkdownFilename)

	if !fileutil.Exists(zqkSkillPath) {
		if dryRun {
			res.Outdated = append(res.Outdated, zqkExpertSkillSlug)
			return nil
		}
		if err := fileutil.EnsureDir(zqkSkillsDir); err != nil {
			return err
		}
		if err := fileutil.WriteFile(zqkSkillPath, []byte(ZQKExpertSkillContent), paths.FilePerm644); err != nil {
			return err
		}
		res.Updated = append(res.Updated, zqkExpertSkillSlug)
		return nil
	}

	existingBytes, err := fileutil.ReadFile(zqkSkillPath)
	if err != nil {
		return err
	}
	existing := string(existingBytes)
	if existing == ZQKExpertSkillContent {
		res.UpToDate = append(res.UpToDate, zqkExpertSkillSlug)
		return nil
	}

	if !isRefreshableBuiltinZQKExpert(existing) {
		res.Skipped = append(res.Skipped, zqkExpertSkillSlug)
		return nil
	}

	if dryRun {
		res.Outdated = append(res.Outdated, zqkExpertSkillSlug)
		return nil
	}
	if err := fileutil.WriteFile(zqkSkillPath, []byte(ZQKExpertSkillContent), paths.FilePerm644); err != nil {
		return err
	}
	res.Updated = append(res.Updated, zqkExpertSkillSlug)
	return nil
}

func loadSeededAgentSkillTemplatesBestEffort(projectRoot string) []map[string]any {
	templates, err := loadEmbeddedFirstYAMLTemplates(projectRoot, defaultSkillsRelDir, func(root string) ([]map[string]any, error) {
		return loadYAMLTemplates(root, defaultSkillsRelDir, embeddedDefaultAgentSkillTemplates)
	})
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	return templates
}

func openSeededSkillStorageBestEffort(ctx context.Context, projectRoot string) (storage.ObjectStorageProvider, *pkgctx.SecurityContext) {
	sp, secCtx, serr := initSeedingStorage(ctx, projectRoot, "sync seeded agent skills")
	if serr != nil {
		logging.LogSwallowedError(serr)
		return nil, nil
	}
	return sp, secCtx
}

func syncSeededAgentSkills(projectRoot string, dryRun bool, res *SyncBuiltinSkillsResult) error {
	templates := loadSeededAgentSkillTemplatesBestEffort(projectRoot)
	if len(templates) == 0 {
		return nil
	}

	// 1. Refresh unmodified seeded agent_skill objects in CAS storage if initialized.
	if err := syncSeededAgentSkillObjects(projectRoot, templates, dryRun, res); err != nil {
		return err
	}

	// 2. Refresh unmodified exported .zqk/skills/<slug>/SKILL.md files for seeded skills.
	return syncSeededAgentSkillExports(projectRoot, templates, dryRun, res)
}

func syncSeededAgentSkillObjects(projectRoot string, templates []map[string]any, dryRun bool, res *SyncBuiltinSkillsResult) error {
	if !hasInitializedProcessDir(projectRoot) {
		return nil
	}
	if abs, absErr := filepath.Abs(projectRoot); absErr == nil {
		projectRoot = abs
	}
	ctx := pkgctx.NewSystemContext()
	sp, secCtx := openSeededSkillStorageBestEffort(ctx, projectRoot)
	if sp == nil {
		return nil
	}
	defer shutdownSeedingStorage(sp, !dryRun)

	for _, tmpl := range templates {
		id := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyID))
		if id == emptyValue {
			continue
		}
		existing, rerr := sp.Read(ctx, secCtx, id)
		if rerr != nil || existing == nil {
			continue
		}
		updatedBy := strings.TrimSpace(objects.GetString(existing, objects.FieldKeyUpdatedBy))
		if updatedBy != emptyValue && updatedBy != pkgctx.SystemAccountID {
			continue
		}
		wantInstr := paths.RewriteCanonicalCLIInvocations(strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyInstructions)))
		gotInstr := strings.TrimSpace(objects.GetString(existing, objects.FieldKeyInstructions))
		wantSummary := paths.RewriteCanonicalCLIInvocations(strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyInstructionsSummary)))
		gotSummary := strings.TrimSpace(objects.GetString(existing, objects.FieldKeyInstructionsSummary))
		if wantInstr == gotInstr && wantSummary == gotSummary {
			continue
		}
		if dryRun {
			res.Outdated = append(res.Outdated, id)
			continue
		}
		patch := map[string]any{
			objects.FieldKeyInstructions:        wantInstr,
			objects.FieldKeyInstructionsSummary: wantSummary,
		}
		if title := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyTitle)); title != emptyValue {
			patch[objects.FieldKeyTitle] = title
		}
		if sv := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeySchemaVersion)); sv != emptyValue {
			patch[objects.FieldKeySchemaVersion] = sv
		}
		updateCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		uerr := sp.Update(updateCtx, secCtx, id, patch)
		cancel()
		if uerr != nil {
			return uerr
		}
		res.Updated = append(res.Updated, id)
	}
	return nil
}

func syncSeededAgentSkillExports(projectRoot string, templates []map[string]any, dryRun bool, res *SyncBuiltinSkillsResult) error {
	skillsBase := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	if !fileutil.Exists(skillsBase) {
		return nil
	}
	byKernelSource := indexSkillDirsByKernelSource(skillsBase)

	for _, tmpl := range templates {
		id := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyID))
		slug := agentonboard.DeriveSkillSlug(tmpl)
		if slug == emptyValue || slug == zqkExpertSkillSlug {
			continue
		}
		targetSlug := slug
		skillPath := filepath.Join(skillsBase, targetSlug, skillMarkdownFilename)
		if !fileutil.Exists(skillPath) && id != emptyValue {
			if adoptedSlug, ok := byKernelSource[id]; ok {
				targetSlug = adoptedSlug
				skillPath = filepath.Join(skillsBase, targetSlug, skillMarkdownFilename)
			}
		}
		if !fileutil.Exists(skillPath) {
			continue
		}

		existingBytes, rerr := fileutil.ReadFile(skillPath)
		if rerr != nil {
			continue
		}
		existing := string(existingBytes)
		rendered := agentonboard.RenderKernelSkillMarkdown(targetSlug, tmpl)
		existingBody, existingOK := skill.ExtractBody(existing)
		renderedBody, renderedOK := skill.ExtractBody(rendered)

		if existingOK && renderedOK && skill.ComputeBodyHash(existingBody) == skill.ComputeBodyHash(renderedBody) && skill.VerifySeal(existing).Valid {
			res.UpToDate = append(res.UpToDate, targetSlug)
			continue
		}

		if !isRefreshableSeededSkillExport(existing, id) {
			res.Skipped = append(res.Skipped, targetSlug)
			continue
		}

		if dryRun {
			res.Outdated = append(res.Outdated, targetSlug)
			continue
		}
		if err := fileutil.WriteSecureFile(skillPath, []byte(rendered)); err != nil {
			return err
		}
		res.Updated = append(res.Updated, targetSlug)
	}
	return nil
}

func indexSkillDirsByKernelSource(skillsBase string) map[string]string {
	out := map[string]string{}
	entries, err := fileutil.ReadDir(skillsBase)
	if err != nil {
		return out
	}
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		rawBytes, rerr := fileutil.ReadFile(filepath.Join(skillsBase, ent.Name(), skillMarkdownFilename))
		if rerr != nil {
			continue
		}
		if ks := strings.TrimSpace(skill.ExtractFrontmatterField(string(rawBytes), skillFrontmatterKernelID)); ks != emptyValue {
			if _, exists := out[ks]; !exists {
				out[ks] = ent.Name()
			}
		}
	}
	return out
}

func isRefreshableSeededSkillExport(existingContent, skillID string) bool {
	issuer := skill.ExtractFrontmatterField(existingContent, skillFrontmatterIssuer)
	if issuer == skillSealIssuerOnboard && skill.VerifySeal(existingContent).Valid {
		return true
	}
	declaredHash := skill.ExtractFrontmatterField(existingContent, skillFrontmatterHash)
	kernelSource := strings.TrimSpace(skill.ExtractFrontmatterField(existingContent, skillFrontmatterKernelID))
	if declaredHash == emptyValue && skillID != emptyValue && kernelSource == skillID {
		return true
	}
	return false
}

// EnsureDefaultSkillsFiles verifies that the canonical zqk-expert skill pack exists in the project root
// under .zqk/skills/zqk-expert/SKILL.md (refreshing unmodified built-in copies on upgrade) and is
// linked/exposed to .agent/skills/zqk-expert for IDE agents.
func EnsureDefaultSkillsFiles(projectRoot string, logger logging.Logger) error {
	if projectRoot == emptyValue {
		return nil
	}

	syncRes, err := SyncBuiltinSkills(projectRoot, false)
	if err != nil {
		return err
	}
	if logger != nil && len(syncRes.Updated) > 0 {
		zqkSkillPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert", "SKILL.md")
		logging.Fluent(logger).Info("Installed/refreshed canonical zqk-expert skill pack").String("path", zqkSkillPath).Log()
	}

	agentSkillsDir := filepath.Join(projectRoot, ".agent", "skills")
	if err := fileutil.EnsureDir(agentSkillsDir); err != nil {
		return err
	}
	agentSkillLink := filepath.Join(agentSkillsDir, "zqk-expert")
	if !fileutil.Exists(agentSkillLink) {
		relTarget := filepath.Join("..", "..", paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert")
		if err := fileutil.Symlink(relTarget, agentSkillLink); err != nil {
			agentExpertDir := filepath.Join(agentSkillsDir, "zqk-expert")
			logging.LogSwallowedError(fileutil.EnsureDir(agentExpertDir))
			logging.LogSwallowedError(fileutil.WriteFile(filepath.Join(agentExpertDir, "SKILL.md"), []byte(ZQKExpertSkillContent), paths.FilePerm644))
		}
	}

	return nil
}

// ZQKExpertSkillContent contains the canonical, sealed SKILL.md for the zqk-expert skill.
const ZQKExpertSkillContent = `---
name: zqk-expert
description: >-
  Expert guidance for ZQK Knowledge Kernel operations: CLI-only process data, VDS done-gates,
  zqk test run health, agent feed/MCP mesh, TPM Gantt matrix (roadmap/workstream/plan),
  plan-scoped branch collaboration, CLI command DNA, and convergence discipline.
  Use when operating zqk CLI, claiming work done, orchestrating swarm seats, touching .zqk/process,
  or aligning agent workflows with current system standards.
seal_hash: d85ecc27ad36a2f0ecd660b686849884562eb1b97bca7ab14d4fdf7e632950de
seal_version: 1.2.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:00:00-08:00
---

# ZQK Expert

Mandatory operating skill for swarm and IDE agents. Prefer **re-runnable evidence** over narrative.
When this file disagrees with live CLI help or an active ` + "`POL-*`" + ` object, **trust the kernel + CLI**.

**Canonical path:** ` + "`.zqk/skills/zqk-expert/` (keep `skills/zqk-expert/` in sync)." + `

## 1. High-Value Object Posture & Anti-Inflation Discipline

Kernel objects represent durable, version-controlled architecture assets—not ephemeral scratch notes. You must thoughtfully, scrupulously, and appropriately maximize the value and benefit of every kernel object:

- **Strict Prohibition of 1:1 Object Inflation**: Never create a 1:1 constellation of every object kind (1 goal → 1 milestone → 1 workstream → 1 plan → 1 BLI → 1 REQ → 1 CRIT → 1 TC) for minor tasks. That produces epistemic bloat, high ceremony, and negative adoption.
- **Appropriate Altitude & Grouping**:
  - ` + "`goal` & `milestone`" + `: Anchors major strategic initiatives and deliverables.
  - ` + "`priority_plan` (`PRI-*`)" + `: Groups a cohesive, deliverable capability or architectural phase.
  - ` + "`backlog_item` (`BLI-*`)" + `: Encapsulates an end-to-end unit of real engineering value. Cluster findings and related refactors (target ratio: ≥ 5:1 findings-to-BLI).
  - ` + "`criteria` (`CRIT-*`)" + `: Defines the objective, verifiable Definition of Done boundary for the backlog item, not trivial line-by-line micro-tasks.
  - ` + "`test_case` (`TC-*`)" + `: Re-runnable, automated specification tests.

## 2. Low-Friction Execution: The Single-Command Loop (` + "`zqk do`" + `)

Prefer the modern, low-friction single-command execution pipeline over archaic multi-step manual ceremony:

` + "```bash\n" +
	`# Execute intent atomically with automated preflight, locking, execution, and verification
zqk do "implement BLI-101: add criteria validation check-valves"
` + "```\n" + `
` + "`zqk do`" + ` automatically enforces the complete 5-phase execution engine:
1. **Intent Resolution**: Resolves target objects and dependencies.
2. **Preflight**: Validates git hygiene, locks, and active policies.
3. **Lock Lease**: Acquires atomic leases in ` + "`.zqk/lock/`" + ` with automatic heartbeat protection.
4. **Action Execution**: Stages mutations and intercepts execution telemetry.
5. **Verification**: Executes ` + "`zqk-vet`" + `, runs tests, validates CAS hashes, and rolls back atomically on failure.

For manual/scripted operations where ` + "`zqk do`" + ` is not used, wrap work in strict critical sections:
- Acquire lock: ` + "`zqk agent claim <task_id>`" + `
- Execute with ` + "`--atomic --skip-parallel`" + `
- On error: force lock release and propagate failure.
- Finally: ` + "`zqk agent release <task_id>`" + `

## 3. Fail-Closed Compliance & Deterministic Checks

- **Deterministic Evaluation**: Before claiming success on any kernel object mutation, you MUST run deterministic checks (e.g. ` + "`zqk test run --all`" + ` or ` + "`make verify`" + ` with exit code 0). Narrative assertions or chat claims of completion are strictly forbidden.
- **Fail-Closed Operations**: If any command returns a non-zero exit code, timeout, or validation error, emit an explicit JSON failure payload and halt: ` + "`{\"status\": \"FAIL_CLOSED\", \"cause\": \"<specific_cause>\", \"context\": \"<command_executed>\"}`" + `.
- **Modern Ergonomic Primitives**: Always prefer the most capable, low-friction tooling:
  - ` + "`zqk do`" + `: Autonomous execution loop.
  - ` + "`zqk workflow whats-next`" + `: Next priority plan & convergence resolution.
  - ` + "`zqk grep`" + `: Fast trigram-indexed and Go AST code search.
  - ` + "`zqk intake`" + `: Direct semantic requirement intake.

## 4. Native-First / Anti-Reinvention Rule (Check ` + "`zqk --help`" + ` First)

Before writing any custom Python or shell harness, ALWAYS check ` + "`zqk --help`" + ` (` + "`eval`" + `, ` + "`gate`" + `, ` + "`test`" + `, ` + "`new object-spec`" + `, ` + "`pack`" + `) and use the native kernel primitive:

| Need | Native ZQK Command | Do NOT Reinvent |
|------|--------------------|-----------------|
| Evaluation & scoring rubrics | ` + "`zqk eval validate|run|matrix`" + ` (declarative YAML templates) | Custom Python scoring/rubric scripts |
| Human-in-the-loop SHA-256 approval & tamper gates | ` + "`zqk gate stage|review|approve|reject`" + ` | Custom JSON receipt / approval scripts |
| Test registration, lineage binding & execution | ` + "`zqk test discover`" + `, ` + "`zqk test bind`" + `, ` + "`zqk test run --all`" + `, ` + "`zqk test dashboard`" + ` | Unbound ` + "`python3 -m unittest`" + ` / ad-hoc runners |
| Custom domain schemas & packs | ` + "`zqk new object-spec`" + `, ` + "`zqk pack`" + ` | Ad-hoc schema/validator scripts |
| Project-scoped secrets | ` + "`zqk secret set|get|list|delete`" + ` | Plaintext keys in ` + "`.zqk/`" + `, config, or git |
| Project CA & agent mTLS | ` + "`zqk ca init|status`" + `, ` + "`zqk agent cert issue|inspect|revoke`" + ` | Self-signed ad-hoc certs or plaintext CA keys |
| Discord bridge & diagnostics | ` + "`zqk feed bridge setup discord`" + `, ` + "`zqk feed doctor --check-discord`" + ` | Plaintext bot tokens or manual webhook plumbing |


## Session boot (do this first)

` + "```bash\n" +
	`zqk workflow whats-next --format json          # mission / PRI / cues; add --agent-id <seat>
zqk system policy-interrupts list              # before high-stakes work
` + "```\n" + `

Infer next work from **whats-next JSON**, not from chat memory.

## Hard rules (non-negotiable)

| Rule | Do | Do not |
|------|----|--------|
| Process data | ` + "`zqk object create|update|promote|bulk …`" + ` | Edit instance YAML under ` + "`.zqk/process/`" + ` by hand |
| Done claims | ` + "`zqk workflow vds evaluate`" + ` (+ evidence) or ` + "`zqk do <id> --verify`" + ` | Mark BLI/CVS/CAP done from chat alone |
| Tests | ` + "`zqk test run --all`" + ` | Foreground ` + "`go test ./…`" + ` / multi-minute waits |
| Single-Command Loop | ` + "`zqk do <id>`" + ` | Raw hand-crafted state mutation sequences |
| Code search | ` + "`zqk grep`" + ` (in-process AST & trigram queries) | External slow shell binaries / brittle regex scans |

## Verifiable Decomposition Spine (VDS)

Policy: **POL-WORKFLOW-VDS**. Culture + DSL gate for "done."

` + "```bash\n" +
	`zqk workflow vds checklist --format json
zqk workflow vds evaluate --format json          # exit non-zero on FAIL
zqk workflow vds evaluate --format agent-prompt
zqk workflow vds evaluate --apply-verify         # persist independent_verify=yes (surgical)
` + "```\n" + `

Before claiming stage progress: name ` + "`stage` + `chunk_id`" + `, show ` + "`rubric_ref` / `dsl_checks` / `evidence_refs` / `independent_verify`" + `.

## TPM plane: Gantt matrix + plan branch collaboration

| Axis | Object | Meaning |
|------|--------|---------|
| Frame | ` + "`roadmap`" + ` | Product/system viewport around the Gantt |
| Rows (lanes) | ` + "`workstream`" + ` | Like/complementary activities; long-lived reporting lanes |
| Columns | ` + "`priority_plan`" + ` | Feature/functional bundles; may span multiple workstreams |
| Time anchors | ` + "`milestone`" + ` | Make the timeline honest |
| Cells | BLI → ATK | Work under a **locked** plan |

**Branch collaboration:**
1. After any merge to ` + "`main`" + `, fetch ` + "`origin/main`" + `. TPM provisions **one collaboration branch per plan** from **that tip** (e.g. ` + "`integration/pri-…`" + `). Never mint from a feature HEAD or stale local ` + "`main`" + `.
2. Agents work in isolated **git worktrees** off that branch — never ` + "`git checkout`" + ` between seats.
3. Merge up into the plan branch after pedantic/build gates.
4. TPM opens the **single PR** to ` + "`main`" + `.

## State Snapshots (` + "`.csnap`" + `)

Use native compressed state snapshots instead of ad-hoc directory copies or hand-built YAML transfers:

` + "```bash\n" +
	`zqk system state-commit                                        # capture full kernel state before risky mutations
zqk system state-diff                                          # diff live kernel state against the last committed snapshot
zqk system state-restore <snapshot.csnap>                      # merge-restore objects into this or another kernel
zqk system snapshot-scenario --output <file.csnap>             # capture a targeted/partial snapshot of chosen objects
zqk system snapshot-expand <file.csnap> --output-dir <dir>     # inspect or expand a .csnap archive
zqk system snapshot-verify <file.csnap> --max-objects 0        # verify snapshot integrity against live objects
` + "```\n" + `

- **When to commit:** Before bulk migrations, lifecycle repairs, or cross-kernel transfers.
- **What is excluded:** Ephemeral runtime state (locks, daemon PIDs, caches, and logs) is excluded; snapshots capture durable kernel objects only.

## Field notes (verified operating traps)

- **Backlog item into CAS needs a parent.** ` + "`zqk new bli --cas ...`" + ` fails with "backlog_item crossing CAS requires a hierarchical parent". Fix: pass ` + "`--req <REQ-id>`" + ` or ` + "`--goal <GOAL-id>`" + `.
- **Upgrade refresh sequence.** After replacing ` + "`bin/zqk`" + ` with a newer release, the upgrade does not automatically refresh project content. Run, in order: ` + "`zqk sync all --dry-run`" + ` (shows missing built-in policies, prompt templates, specs, stale jobs, and outdated built-in skills), ` + "`zqk sync all`" + `, ` + "`zqk system agent-onboard --vendors claude_code`" + ` (rewrites vendor hooks, agents, and skills config), then ` + "`zqk daemon recycle`" + `. Then reconnect the MCP server with ` + "`/mcp`" + ` (a running ` + "`zqk mcp serve`" + ` keeps the old binary).
- **Adopt standalone daemons with ` + "`zqk daemon recycle`" + `.** It stops standalone scheduler/ambient daemons and restarts them supervised. ` + "`zqk daemon run`" + ` alone does not adopt already-running standalone daemons. Verify with ` + "`zqk daemon status`" + ` (` + "`supervised: true`" + `). Baseline other projects' ` + "`zqk`" + ` PIDs before and after.
- **Discard draft-plane objects with ` + "`zqk object draft sweep`" + `.** Always ` + "`--dry-run`" + ` first with ` + "`--kind K --id-prefix ID`" + `; apply with ` + "`--max 1 --all --dry-run=false`" + `, plus ` + "`--force`" + ` in a local workspace without an ACC account. Never ` + "`rm`" + ` files under ` + "`.zqk/`" + `.
- **Do not trust a promote's output alone.** After ` + "`zqk object promote`" + `, re-read with ` + "`zqk object get <id> -f yaml | grep ^status`" + `. A failed hop can leave a draft-plane copy beside the CAS object; ` + "`zqk system check`" + ` reports "dual-plane split-brain". Report it upstream; never hand-edit ` + "`.zqk/process`" + `.
- **Done means evidence.** Claim completion only with passing tests, ` + "`zqk system check`" + ` clean of blocking issues, and the object's status re-read.
- **Do not update one object from several processes at once.** Concurrent ` + "`zqk object update`" + ` on one CAS object can fail with "failed to commit live CAS identity" or lose updates. Serialize writers.
- **Skills live in the kernel.** The canonical copy is ` + "`.zqk/skills/<name>/SKILL.md`" + `; ` + "`zqk system agent-onboard`" + ` symlinks every skill there into ` + "`.claude/skills/`" + `, ` + "`.agent/skills/`" + `, ` + "`.cursor/skills/`" + `, and ` + "`.ide/skills/`" + `. Edit only the kernel copy, re-seal it with ` + "`zqk skill seal <name>`" + ` (and verify with ` + "`zqk skill verify <name>`" + `), then re-run ` + "`zqk system agent-onboard`" + `. Vendor copies are derived.
- **OS/arch-scoped binary store & container coexistence.** ` + "`install.sh`" + ` and ` + "`zqk system upgrade`" + ` install binaries into ` + "`~/.zqk/<os>-<arch>/bin`" + ` and maintain ` + "`~/.zqk/bin -> <os>-<arch>/bin`" + `. ` + "`zqk system init`" + ` and ` + "`zqk system agent-onboard`" + ` provision project ` + "`./bin/zqk*`" + ` symlinks (never clobbering real binaries); startup repair and ` + "`IsHostCompatibleBinary`" + ` keep macOS host and Linux container binaries from colliding.
`
