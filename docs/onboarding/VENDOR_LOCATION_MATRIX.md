# Per-Vendor Onboarding Asset Location Matrix

When you run `zqk system agent-onboard`, ZQK keeps durable process state and canonical skills inside `.zqk/` (the Knowledge Kernel) and projects thin, regenerable vendor adapters, symlinks, and hooks into each detected AI host's native directory.

---

## 1. Kernel-Canonical Sources (Single Source of Truth)

| Path | Role | Mutability / Regeneration |
|------|------|---------------------------|
| `.zqk/process/` | CAS-backed kernel objects (`persona`, `agent_skill`, `goal`, `priority_plan`, `requirement`, `criteria`, `backlog_item`, etc.) | CLI-only (`zqk new`, `zqk object update|promote`). Never hand-edit YAML. |
| `.zqk/skills/<slug>/SKILL.md` | Canonical sealed skill files materialized from kernel `agent_skill` objects (all 9 community defaults + any custom kernel skills). | Materialized with `seal_hash` (passes `zqk system seal-skill` / `VerifySeal`). Existing user-modified or custom skills are preserved untouched unless `--force` is passed. |
| `.zqk/agent_packs/<vendor_id>/BOOT.md` | Regenerable per-vendor boot directives stamped with a SHA-256 freshness marker. | Auto-refreshed on `agent-onboard` unless hand-edited. |
| `.zqk/agent-runtime/agent_workspace_sync.json` | Workspace-to-kernel onboarding sync report and workspace fingerprint. | Updated on each non-dry-run `agent-onboard`. |

---

## 2. Universal & Headless Surface (Vector B)

| Path | Role | Notes |
|------|------|-------|
| `.agents/AGENTS.md` | Universal headless-safe directive file (always primed). | Detected via `AGENTS.md` or `.agents/AGENTS.md`. Safe for CI, containers, and air-gapped hosts (`--headless`). |
| `.agents/hooks.json` | Default agent lifecycle hooks (`pre-subagent`, `stop`). | Merged non-destructively for `agent`, `gemini`, and default/all-vendor runs (skipped on `--vendors claude_code`). |
| `.agent/hooks.json` | Mirror of agent lifecycle hooks when `.agent/` exists. | Merged non-destructively alongside `.agents/hooks.json`. |

---

## 3. Per-Vendor Asset Matrix (Vector A)

| Vendor (`--vendors`) | Detection Markers | Directive File(s) | Skills Projection (Symlinks → `../../.zqk/skills/<slug>`) | Hooks / Host Settings | Subagents / MCP Config |
|----------------------|-------------------|-------------------|----------------------------------------------------------|-----------------------|------------------------|
| **Claude Code** (`claude_code`) | `.claude`, `CLAUDE.md`, `.mcp.json`, or `CLAUDECODE` / `CLAUDE_CODE_ENTRYPOINT` env | `CLAUDE.md` | `.claude/skills/<slug>` | `.claude/settings.json` (non-destructive merge of `SessionStart`, `PreToolUse`, `Stop` hooks) | Subagents: `.claude/agents/<slug>.md` (from approved `persona` objects)<br>MCP: `.mcp.json` (project-local) |
| **Agent / Antigravity** (`agent`) | `.agent`, `ANTIGRAVITY.md` | `ANTIGRAVITY.md`, `.agents/AGENTS.md` | `.agents/skills/<slug>` (primary), `.agent/skills/<slug>` (backward compatibility) | `.agents/hooks.json`, `.agent/hooks.json` | MCP: stdio (`zqk mcp serve`) |
| **AGENTS.md / .agents** (`agents_md`) | `AGENTS.md`, `.agents/AGENTS.md` | `.agents/AGENTS.md` | — | — | — |
| **Cursor** (`cursor`) | `.cursor`, `.cursorrules`, `.cursor/hooks.json` | `.cursorrules` | `.cursor/skills/<slug>` | — | MCP: `.cursor/mcp.json` |
| **IDE** (`ide`) | `.ide`, `.iderules`, `.ide/mcp.json` (plus `.cursor` for skill projection) | `.iderules`, `.agents/AGENTS.md` | `.cursor/skills/<slug>` (standalone Cursor only; skipped when `.claude/skills/` is projected because Cursor natively reads `.claude/skills/`) | — | MCP: `.cursor/mcp.json`, `.ide/mcp.json` (project-local) |
| **Cline** (`cline`) | `.clinerules`, `.cline` | `.clinerules` | — | — | MCP: `cline_mcp_settings.json` |
| **Roo Code** (`roo_code`) | `.roorules`, `.roo` | `.roorules` | — | — | MCP: stdio (`zqk mcp serve`) |
| **Zed** (`zed`) | `.zed`, `.rules` | `.rules` | — | — | MCP: stdio (`zqk mcp serve`) |
| **Continue** (`continue`) | `.continue`, `.continuerules` | `.continuerules` | — | — | MCP: stdio (`zqk mcp serve`) |
| **Aider** (`aider`) | `.aider.conf.yml`, `CONVENTIONS.md` | `CONVENTIONS.md` | — | — | CLI-direct (`zqk grep`, `zqk workflow whats-next`) |
| **Windsurf** (`windsurf`) | `.windsurfrules`, `.windsurf` | `.windsurfrules` | — | — | MCP: `~/.codeium/windsurf/mcp_config.json` |
| **Gemini CLI** (`gemini`) | `.gemini`, `GEMINI.md` | `GEMINI.md` | — | `.agents/hooks.json` | MCP: stdio (`zqk mcp serve`) |
| **OpenClaw** (`openclaw`) | `.openclaw`, `OPENCLAW.md` | `OPENCLAW.md` | — | — | Kernel seating + feed notify |
| **Ollama** (`ollama`) | `.ollama`, `OLLAMA.md`, `OLLAMA_HOST`, `LLM_PROVIDER=ollama`, or `127.0.0.1:11434` | `OLLAMA.md` | — | — | Offline local API (`127.0.0.1:11434`) |
| **Grok Build** (`grok_build`) | `.grok`, `.grok/hooks`, or a live Grok Build host session | — | — | `.grok/hooks/cap-stop.json` (native Stop hook with timeout, `--require-gate`, and `--agent-id`) | MCP: stdio (`zqk mcp serve`) |

---

## 4. Skill Materialization & Projection Semantics

1. **Canonical Materialization:** During `zqk system agent-onboard`, ZQK loads all active kernel `agent_skill` objects (from CAS storage, `.zqk/process/agent_skill/`, and the 9 embedded community default skills) and materializes each as `.zqk/skills/<slug>/SKILL.md` with valid frontmatter and cryptographic seal (`seal_hash`, `seal_version`, `seal_issuer`, `seal_date`).
2. **User-Edit Preservation:** Existing files under `.zqk/skills/<slug>/SKILL.md` are never overwritten unless `--force` is passed. Additional user-created skill directories under `.zqk/skills/` are preserved untouched and automatically included in vendor symlinks.
3. **Vendor Symlinks:** For each active skill destination (`.agents/skills/`, `.agent/skills/`, `.claude/skills/`, and standalone `.cursor/skills/`), ZQK creates relative symlinks pointing to `../../.zqk/skills/<slug>`.
   - **Antigravity dual-path compatibility:** Current Antigravity hosts read `<workspace>/.agents/skills/<slug>/SKILL.md`; `.agent/skills/` is also projected for backward compatibility with older layouts.
   - **Cursor deduplication:** Cursor natively reads `.claude/skills/` in addition to `.cursor/skills/`. Whenever `.claude/skills/` is projected (for example, under `--all-vendors` or when `.claude/` is present in the workspace), ZQK skips `.cursor/skills/` so Cursor does not list every skill twice. Standalone Cursor workspaces without `.claude/` still receive `.cursor/skills/`.
   - **No dead `.ide/skills/` projection:** Generic `.ide/skills/` has no vendor consumer and is not projected.
4. **Orphan Pruning:** Symlinks pointing to removed `.zqk/skills/` targets are pruned automatically; non-symlink user directories in vendor skill folders are never deleted without `--force`.

---

## 5. Claude Code Permission & Regeneration Notes

- `CLAUDE.md` is regenerable via:
  ```bash
  zqk system agent-onboard --vendors claude_code
  ```
- Review `.claude/settings.json` `permissions.ask` or `permissions.deny` for shell/write MCP tools (`mcp__zqk__zqk_execute_bash`, `mcp__zqk__zqk_write_file`, `mcp__zqk__zqk_write_code`, `mcp__zqk__zqk_server_shutdown`) according to your trust preference.
- `agent-onboard` merges ZQK-managed hooks into `.claude/settings.json` non-destructively without clobbering user-defined `permissions.*` entries.

---

## See Also

- [AI Agent Onboarding & Operating Protocol](./AI_AGENT_ONBOARDING.md)
- [Community First-Run Guide](./COMMUNITY_FIRST_RUN.md)
- [Edge / Headless First-Run](./EDGE_HEADLESS_FIRST_RUN.md)
