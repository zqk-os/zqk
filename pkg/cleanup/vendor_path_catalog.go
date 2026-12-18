// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

// DefaultVendorPathCatalog returns the built-in disposable / scrub / never-unlink
// path catalog for Antigravity, Cursor, and Claude Code (spec: docs/specs/vendor-data-purge.md).
// Sibling path-catalog work may extend this list; dry-run planning consumes it as-is.
func DefaultVendorPathCatalog() []CatalogEntry {
	return []CatalogEntry{
		// --- Antigravity (disposable) ---
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity/brain", Note: "conversation transcripts"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-ide/brain", Note: "IDE conversation transcripts"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-cli/brain", Note: "CLI conversation transcripts"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity/conversations", Note: "thread stores"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-ide/conversations", Note: "IDE thread stores"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-cli/conversations", Note: "CLI thread stores"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity/implicit", Note: "implicit context"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity/context_state", Note: "context state"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity/knowledge", Note: "generated knowledge items"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-backup", Note: "migration snapshots"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-cli/cli.log", Note: "CLI log bloat"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".gemini/antigravity-cli/log", Note: "CLI log directory"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: "Library/Logs/Antigravity/language_server.log", OS: "darwin", Note: "language_server log"},
		{Vendor: VendorAntigravity, Class: PathDisposable, RelPath: ".config/Antigravity/logs/language_server.log", OS: "linux", Note: "language_server log"},

		// --- Antigravity (never-unlink) ---
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/antigravity/mcp_config.json", Note: "MCP wiring"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/antigravity-ide/mcp_config.json", Note: "IDE MCP wiring"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/antigravity-cli/mcp_config.json", Note: "CLI MCP wiring"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/antigravity/onboarding.json", Note: "onboarding state"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/antigravity/installation_id", Note: "installation id"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".gemini/config/projects", Note: "workspace bindings"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: "Library/Application Support/Antigravity/User/globalStorage/state.vscdb", OS: "darwin", Note: "OAuth state.vscdb"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: "Library/Application Support/Antigravity IDE/User/globalStorage/state.vscdb", OS: "darwin", Note: "IDE OAuth state.vscdb"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".config/Antigravity/User/globalStorage/state.vscdb", OS: "linux", Note: "OAuth state.vscdb"},
		{Vendor: VendorAntigravity, Class: PathNeverUnlink, RelPath: ".config/Antigravity IDE/User/globalStorage/state.vscdb", OS: "linux", Note: "IDE OAuth state.vscdb"},

		// --- Cursor (disposable) ---
		{Vendor: VendorCursor, Class: PathDisposable, RelPath: ".cursor/chats", Note: "CLI session databases"},
		{Vendor: VendorCursor, Class: PathDisposable, RelPath: ".cursor/acp-sessions", Note: "ACP session stores"},
		{Vendor: VendorCursor, Class: PathDisposable, RelPath: ".cursor/projects", Note: "agent-transcripts under projects"},

		// --- Cursor (scrub-in-place; do not rm the vscdb file) ---
		{Vendor: VendorCursor, Class: PathScrubInPlace, RelPath: "Library/Application Support/Cursor/User/workspaceStorage", OS: "darwin", Note: "workspace state.vscdb scrub target"},
		{Vendor: VendorCursor, Class: PathScrubInPlace, RelPath: "Library/Application Support/Cursor/User/globalStorage/state.vscdb", OS: "darwin", Note: "composer bubbles scrub target"},
		{Vendor: VendorCursor, Class: PathScrubInPlace, RelPath: ".config/Cursor/User/workspaceStorage", OS: "linux", Note: "workspace state.vscdb scrub target"},
		{Vendor: VendorCursor, Class: PathScrubInPlace, RelPath: ".config/Cursor/User/globalStorage/state.vscdb", OS: "linux", Note: "composer bubbles scrub target"},
		{Vendor: VendorCursor, Class: PathScrubInPlace, RelPath: ".cursor/ai-tracking/ai-code-tracking.db", Note: "optional attribution scrub"},

		// --- Cursor (never-unlink) ---
		{Vendor: VendorCursor, Class: PathNeverUnlink, RelPath: ".cursor/mcp.json", Note: "MCP config"},
		{Vendor: VendorCursor, Class: PathNeverUnlink, RelPath: ".cursor/cli-config.json", Note: "CLI config"},
		{Vendor: VendorCursor, Class: PathNeverUnlink, RelPath: ".cursor/auth.json", Note: "auth tokens"},
		{Vendor: VendorCursor, Class: PathNeverUnlink, RelPath: "Library/Application Support/Cursor/User/globalStorage/state.vscdb", OS: "darwin", Note: "never unlink wholesale (scrub keys only)"},
		{Vendor: VendorCursor, Class: PathNeverUnlink, RelPath: ".config/Cursor/User/globalStorage/state.vscdb", OS: "linux", Note: "never unlink wholesale (scrub keys only)"},

		// --- Claude Code (disposable) ---
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/projects", Note: "session transcripts and memory"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/file-history", Note: "checkpoint backups"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/todos", Note: "todos"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/tasks", Note: "tasks"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/plans", Note: "plans"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/session-env", Note: "session env"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/shell-snapshots", Note: "shell snapshots"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/paste-cache", Note: "paste cache"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/debug", Note: "debug"},
		{Vendor: VendorClaude, Class: PathDisposable, RelPath: ".claude/history.jsonl", Note: "history jsonl"},

		// --- Claude (scrub-in-place) ---
		{Vendor: VendorClaude, Class: PathScrubInPlace, RelPath: ".claude.json", Note: "reset projects[path].history only"},

		// --- Claude (never-unlink) ---
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/.credentials.json", Note: "Linux OAuth credentials"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude.json", Note: "account/MCP state (scrub history only)"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/settings.json", Note: "settings"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/CLAUDE.md", Note: "user instructions"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/skills", Note: "skills"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/agents", Note: "agents"},
		{Vendor: VendorClaude, Class: PathNeverUnlink, RelPath: ".claude/plugins", Note: "plugins"},
	}
}
