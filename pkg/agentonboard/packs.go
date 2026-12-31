package agentonboard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// AgentPacksRelDir holds regenerable per-vendor boot packs (≤100 top-level vendor dirs).
var AgentPacksRelDir = paths.AgentPacksDir

// BootPayloadFor returns the unified human-in-the-loop kernel boot text plus a thin
// vendor-specific addendum covering host mechanics (config paths, MCP/hook setup) (#1308, #1363).
func BootPayloadFor(v Vendor) string {
	return BootPayload() + "\n" + vendorAddendum(v)
}

// ClaudeCodeBootPayload returns the Claude Code-aligned directive payload, composed from
// the unified human-in-the-loop BootPayload plus Claude Code permission and hook mechanics
// (#1308, #1319, #1322, #1324, #1363).
func ClaudeCodeBootPayload() string {
	return BootPayloadFor(Vendor{ID: VendorClaudeCode, DisplayName: "Claude Code"})
}

func vendorAddendum(v Vendor) string {
	exe := brand.ExecutableName()
	switch v.ID {
	case VendorIDE:
		return fmt.Sprintf(`## Vendor: IDE
- Prefer MCP via `+"`"+`%s mcp serve`+"`"+` over inventing parallel tool bridges.
- Keep orchestration coordinated via the kernel (feed/scheduler/orchestrate), ensuring proper initialization context is provided.
`, exe)
	case VendorCursor:
		regenCmd := paths.CLIUsage("system", "agent-onboard", "--vendors", "cursor")
		return fmt.Sprintf(`## Vendor: Cursor
- Treat `+"`.cursorrules`"+` as regenerable via `+"`%s`"+`; keep durable project intent, requirements, criteria, and backlog items in the Knowledge Kernel.
- PreToolUse hooks in `+"`.cursor/hooks.json`"+` route subagent launches through `+"`%s agent hook pre-subagent --vendor cursor`"+`, protect kernel paths via `+"`pre-edit`"+`, and enforce search/outbound discipline via `+"`pre-command`"+`.
`, regenCmd, exe)
	case VendorClaudeCode:
		regenCmd := paths.CLIUsage("system", "agent-onboard", "--vendors", "claude_code")
		return fmt.Sprintf(`## Vendor: Claude Code
- Treat `+"`CLAUDE.md`"+` as regenerable via `+"`%s`"+`; keep durable project intent, requirements, criteria, and backlog items in the Knowledge Kernel.
- Recommended Claude Code MCP permission hygiene: review `+"`.claude/settings.json`"+` permissions for shell/write MCP tools (`+"`mcp__%s__%s_execute_bash`"+`, `+"`mcp__%s__%s_write_file`"+`, `+"`mcp__%s__%s_write_code`"+`, `+"`mcp__%s__%s_server_shutdown`"+`) using `+"`permissions.ask`"+` or `+"`permissions.deny`"+` according to your trust preference.
`, regenCmd, exe, exe, exe, exe, exe, exe, exe, exe)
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
	case VendorGrokBuild:
		regenCmd := paths.CLIUsage("system", "agent-onboard", "--vendors", "grok_build")
		return fmt.Sprintf(`## Vendor: Grok Build
- Treat project Grok directives as regenerable via `+"`%s`"+`; keep durable project intent, requirements, criteria, and backlog items in the Knowledge Kernel.
- Native Stop hooks live in `+"`.grok/hooks/`"+` and call `+"`%s agent hook continuation --vendor grok_build --require-gate --agent-id <seat> --max-continuations 500`"+`. Cursor compatibility entries are not required. A new turn is required after the host follow-up cap.
`, regenCmd, exe)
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
	packsRoot := filepath.Clean(filepath.Join(projectRoot, filepath.FromSlash(AgentPacksRelDir)))
	for _, v := range vendors {
		id := strings.TrimSpace(string(v.ID))
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
			return written, errfmt.Errorf("invalid vendor id %q: path traversal not allowed", v.ID)
		}
		rel := filepath.ToSlash(filepath.Join(AgentPacksRelDir, id, "BOOT.md"))
		abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
		relCheck, relErr := filepath.Rel(packsRoot, abs)
		if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(fileutil.PathSeparator)) {
			return written, errfmt.Errorf("vendor pack path %q escapes agent packs directory", rel)
		}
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
		if err := fileutil.WriteFileAtomic(abs, []byte(StampGeneratedDirective(BootPayloadFor(v))), paths.FilePerm600); err != nil {
			return written, errfmt.Newf("write agent pack %s", rel).Wrap(err)
		}
		written = append(written, rel)
	}
	return written, nil
}

// WorkspaceFingerprint is a stable-ish lite identity for the sync report (not a CAS object id).
func WorkspaceFingerprint(projectRoot, vector string, detected []DetectedVendor) string {
	ids := make([]string, 0, len(detected))
	for _, d := range detected {
		ids = append(ids, string(d.ID))
	}
	sort.Strings(ids)

	var b strings.Builder
	b.WriteString(filepath.Clean(projectRoot))
	b.WriteByte('|')
	b.WriteString(vector)
	b.WriteByte('|')
	for _, id := range ids {
		b.WriteString(id)
		b.WriteByte(',')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}
