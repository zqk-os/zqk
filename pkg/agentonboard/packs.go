package agentonboard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// AgentPacksRelDir holds regenerable per-vendor boot packs (≤100 top-level vendor dirs).
var AgentPacksRelDir = paths.AgentPacksDir

// BootPayloadFor returns shared kernel boot text plus a thin vendor-specific addendum.
// Claude Code receives a dedicated human-in-the-loop profile that respects Claude Code's
// permission model rather than Antigravity's autonomous anti-idle loop (#1308).
func BootPayloadFor(v Vendor) string {
	if v.ID == VendorClaudeCode {
		return ClaudeCodeBootPayload()
	}
	return BootPayload() + "\n" + vendorAddendum(v)
}

// ClaudeCodeBootPayload returns a Claude Code-aligned boot protocol that preserves
// operator approval, permission prompts, and project-local CLI invocations (#1308, #1319, #1322, #1324).
func ClaudeCodeBootPayload() string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`# %s — Claude Code Guide

## Operator Control & Permissions
- Respect Claude Code's permission prompts and human-in-the-loop approval at every step.
- Present clear plans and ask for confirmation before destructive operations, git pushes, PR merges, or scope changes.
- Treat `+"`CLAUDE.md`"+` as regenerable via `+"`./bin/%s system agent-onboard --vendors claude_code`"+`; keep durable project intent, requirements, criteria, and backlog items in the Knowledge Kernel.
- Recommended Claude Code MCP permission hygiene: review `+"`.claude/settings.json`"+` permissions for shell/write MCP tools (`+"`mcp__%s__%s_execute_bash`"+`, `+"`mcp__%s__%s_write_file`"+`, `+"`mcp__%s__%s_write_code`"+`, `+"`mcp__%s__%s_server_shutdown`"+`) using `+"`permissions.ask`"+` or `+"`permissions.deny`"+` according to your trust preference.

## Session Discovery
- Run `+"`./bin/%s workflow whats-next`"+` (or `+"`%s workflow whats-next`"+`) to inspect the active priority plan, requirements, and system health.
- On a greenfield project (or `+"`PRI-STARTER-COMMUNITY-001`"+`), collaborate with the operator to capture Vision/Mission -> Goals -> Priority Plans -> Requirements/Criteria -> Backlog Items.

## Kernel Object Authoring
- Prefer `+"`%s new <kind> --title \"...\"`"+` (e.g. `+"`%s new goal`"+`, `+"`%s new req`"+`, `+"`%s new bli`"+`, `+"`%s new policy`"+`) to mint drafts onto the draft plane, or add `+"`--cas`"+` to materialize directly into CAS storage.
- Use `+"`%s object create|update|promote`"+` when persisting or mutating structured YAML specs directly. Never hand-edit files under `+"`.zqk/process/`"+`.
- Run `+"`%s system check`"+` to verify schema compliance and referential integrity.

## Code Search & Token Conservation (`+"`%s grep`"+`)
- Prefer `+"`./bin/%s grep <pattern> --max-tokens 2000 -f compact`"+` (and `+"`--ast --kind struct|func`"+`) for multi-file codebase search.
- Avoid invoking bare `+"`zgrep`"+` on macOS, where `+"`/usr/bin/zgrep`"+` is gzip-grep unless the project `+"`bin/`"+` directory precedes `+"`/usr/bin`"+` on `+"`PATH`"+`.
`, brand.ProductName(), exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe)
}

func vendorAddendum(v Vendor) string {
	exe := brand.ExecutableName()
	switch v.ID {
	case VendorIDE:
		return fmt.Sprintf(`## Vendor: IDE
- Prefer MCP via `+"`"+`%s mcp serve`+"`"+` over inventing parallel tool bridges.
- Keep orchestration coordinated via the kernel (feed/scheduler/orchestrate), ensuring proper initialization context is provided.
`, exe)
	case VendorClaudeCode:
		return `## Vendor: Claude Code
- Treat CLAUDE.md as regenerable from agent-onboard; durable state stays in kernel objects.
`
	case VendorCline:
		return `## Vendor: Cline
- Regenerable .clinerules must not become a second source of truth outside the kernel.
`
	case VendorRooCode:
		return fmt.Sprintf(`## Vendor: Roo Code
- Regenerable .roorules must not become a second source of truth outside the kernel.
- Route code discovery through %s grep (--ast --max-tokens 2000 -f compact) and connect MCP via %s mcp serve.
`, exe, exe)
	case VendorZed:
		return fmt.Sprintf(`## Vendor: Zed
- Regenerable .rules must not become a second source of truth outside the kernel.
- Route code discovery through %s grep (--ast --max-tokens 2000 -f compact) and connect MCP via %s mcp serve.
`, exe, exe)
	case VendorContinue:
		return fmt.Sprintf(`## Vendor: Continue
- Regenerable .continuerules must not become a second source of truth outside the kernel.
- Route code discovery through %s grep (--ast --max-tokens 2000 -f compact) and connect MCP via %s mcp serve.
`, exe, exe)
	case VendorAider:
		return fmt.Sprintf(`## Vendor: Aider
- Treat CONVENTIONS.md as regenerable from agent-onboard; durable intent and criteria stay in the kernel.
- Route code discovery through %s grep (--ast --max-tokens 2000 -f compact) before adding files to chat.
`, exe)
	case VendorWindsurf:
		return `## Vendor: Windsurf
- Regenerable .windsurfrules must not become a second source of truth outside the kernel.
`
	case VendorGemini:
		return `## Vendor: Gemini CLI
- Do not store loops or mission state under .gemini/; use kernel objects + whats-next.
`
	case VendorAgent:
		return `## Vendor: Agent
- Prefer kernel seating + feed notify for multi-agent wake over vendor-only chat paste.
`
	case VendorOpenClaw:
		return `## Vendor: OpenClaw
- Prefer kernel seating + feed notify for multi-agent wake over vendor-only chat paste.
`
	case VendorOllama:
		return fmt.Sprintf(`## Vendor: Ollama (Air-Gapped Local LLM)
- Operates 100%% offline and sovereign without external network access.
- Local model coordination via Ollama API at 127.0.0.1:11434 (Qwen 2.5 Coder, Llama 3, DeepSeek Coder).
- Execute workflows directly via %s workflow whats-next and %s agent orchestrate.
- All session directives, tests, and criteria remain strictly grounded in the Knowledge Kernel.
`, exe, exe)
	case VendorAgentsMD:
		return `## Universal AGENTS.md
- This file is the headless-safe directive surface (Vector B). IDE rule forests are optional packs.
`
	default:
		return fmt.Sprintf("## Vendor: %s\n- Keep directives regenerable via %s system agent-onboard.\n", v.DisplayName, exe)
	}
}

// WriteVendorPacks writes BootPayloadFor each vendor under .zqk/agent_packs/<id>/BOOT.md.
func WriteVendorPacks(projectRoot string, vendors []Vendor, dryRun, force bool) (written []string, err error) {
	for _, v := range vendors {
		rel := filepath.ToSlash(filepath.Join(AgentPacksRelDir, string(v.ID), "BOOT.md"))
		abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
		if pathExists(abs) && !force {
			continue
		}
		if dryRun {
			written = append(written, rel)
			continue
		}
		if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
			return written, errfmt.Newf("ensure agent pack dir for %s", v.ID).Wrap(err)
		}
		if err := fileutil.WriteSecureFile(abs, []byte(BootPayloadFor(v))); err != nil {
			return written, errfmt.Newf("write agent pack %s", rel).Wrap(err)
		}
		written = append(written, rel)
	}
	return written, nil
}

// WorkspaceFingerprint is a stable-ish lite identity for the sync report (not a CAS object id).
func WorkspaceFingerprint(projectRoot, vector string, detected []DetectedVendor) string {
	var b strings.Builder
	b.WriteString(filepath.Clean(projectRoot))
	b.WriteByte('|')
	b.WriteString(vector)
	b.WriteByte('|')
	for _, d := range detected {
		b.WriteString(string(d.ID))
		b.WriteByte(',')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}
