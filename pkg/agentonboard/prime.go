package agentonboard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DefaultAgentHooksJSON returns the default .agents/hooks.json content.
func DefaultAgentHooksJSON() string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`{
  "subagent-context-enforcer": {
    "PreToolUse": [
      {
        "matcher": "invoke_subagent",
        "hooks": [
          {
            "type": "command",
            "command": "for p in ./bin/%s ../bin/%s \"$HOME/.gemini/antigravity-cli/bin/%s\"; do if [ -x \"$p\" ]; then exec \"$p\" agent hook pre-subagent --vendor antigravity; fi; done; exec %s agent hook pre-subagent --vendor antigravity",
            "timeout": 45
          }
        ]
      }
    ]
  },
  "cap-loop-anti-idle": {
    "Stop": [
      {
        "type": "command",
        "command": "for p in ./bin/%s ../bin/%s \"$HOME/.gemini/antigravity-cli/bin/%s\"; do if [ -x \"$p\" ]; then exec \"$p\" agent hook stop --vendor antigravity; fi; done; exec %s agent hook stop --vendor antigravity",
        "timeout": 15
      }
    ]
  }
}
`, exe, exe, exe, exe, exe, exe, exe, exe)
}

// DefaultClaudeCodeSettingsJSON returns Claude Code native .claude/settings.json hooks (#1309, #1340, #1377).
// Prefer DefaultClaudeCodeSettingsJSONForRoot when the project root is known so hooks pin an absolute fallback root.
func DefaultClaudeCodeSettingsJSON() string {
	return DefaultClaudeCodeSettingsJSONForRoot("")
}

// DefaultClaudeCodeSettingsJSONForRoot returns Claude Code native .claude/settings.json hooks
// pinned to "${CLAUDE_PROJECT_DIR:-<absRoot>}/bin/<exe>" with fail-closed pre-edit protection (#1377)
// and a gated Stop hook that stays inert until `zqk agent cap start` is enabled (#1404).
func DefaultClaudeCodeSettingsJSONForRoot(projectRoot string) string {
	root := map[string]any{
		"hooks": map[string]any{
			"SessionStart": []any{
				defaultClaudeCodeSessionStartEntry(projectRoot),
			},
			"PreToolUse": []any{
				defaultClaudeCodePreToolUseEntry(projectRoot),
				defaultClaudeCodePreEditEntry(projectRoot),
				defaultClaudeCodePreCommandEntry(projectRoot),
			},
			"SubagentStart": []any{
				defaultClaudeCodeSubagentStartEntry(projectRoot),
			},
			"Stop": []any{
				defaultClaudeCodeStopEntry(projectRoot),
			},
		},
	}
	return marshalIndentedJSONLineOrEmpty(root)
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func hasShellDoubleQuoteMeta(s string) bool {
	return strings.ContainsAny(s, "'\"$`\\}\n\r")
}

func claudeHookCommand(projectRoot, subcommand string, failClosed bool) string {
	return claudeHookCommandWithArgs(projectRoot, subcommand, "", failClosed)
}

func claudeHookCommandWithArgs(projectRoot, subcommand, extraArgs string, failClosed bool) string {
	exe := brand.ExecutableName()
	var prefix, binExpr string
	if strings.TrimSpace(projectRoot) != "" {
		absRoot := projectRoot
		if resolved, err := filepath.Abs(projectRoot); err == nil {
			absRoot = resolved
		}
		absRoot = filepath.Clean(absRoot)
		if hasShellDoubleQuoteMeta(absRoot) {
			prefix = fmt.Sprintf("ROOT=%s; ", posixSingleQuote(absRoot))
			binExpr = fmt.Sprintf(`"${CLAUDE_PROJECT_DIR:-$ROOT}/bin/%s"`, exe)
		} else {
			binExpr = fmt.Sprintf(`"${CLAUDE_PROJECT_DIR:-%s}/bin/%s"`, absRoot, exe)
		}
	} else {
		binExpr = fmt.Sprintf(`"${CLAUDE_PROJECT_DIR:+$CLAUDE_PROJECT_DIR/bin/%s}"`, exe)
	}

	hookArgs := "--vendor claude_code"
	if trimmed := strings.TrimSpace(extraArgs); trimmed != "" {
		hookArgs += " " + trimmed
	}

	// In git worktrees, bin/<exe> is gitignored and only lives in the main checkout.
	// Fall back to resolving the binary via `git rev-parse --git-common-dir` while
	// keeping CLAUDE_PROJECT_DIR scoped to the active worktree (#1509).
	wtFallback := fmt.Sprintf(
		`if [ ! -x "$BIN" ]; then _GDIR=$(git -C "${CLAUDE_PROJECT_DIR:-.}" rev-parse --git-common-dir 2>/dev/null); if [ -n "$_GDIR" ]; then _MAIN=$(cd "${CLAUDE_PROJECT_DIR:-.}" && cd "$_GDIR/.." 2>/dev/null && pwd); if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ]; then BIN="$_MAIN/bin/%s"; fi; fi; fi; `,
		exe, exe,
	)

	if failClosed {
		return fmt.Sprintf(
			`%sBIN=%s; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook %s %s; else echo "%s %s guard blocked: project binary not executable at $BIN" >&2; exit 2; fi`,
			prefix, binExpr, wtFallback, subcommand, hookArgs, exe, subcommand,
		)
	}
	return fmt.Sprintf(
		`%sBIN=%s; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook %s %s; else echo "%s %s advisory hook skipped: project binary not executable at $BIN" >&2; exit 0; fi`,
		prefix, binExpr, wtFallback, subcommand, hookArgs, exe, subcommand,
	)
}

func hasVendorID(vendors []Vendor, id VendorID) bool {
	for _, v := range vendors {
		if v.ID == id {
			return true
		}
	}
	return false
}

func hasAgentHooksVendor(vendors []Vendor) bool {
	for _, v := range vendors {
		if v.ID == VendorAgent || v.ID == VendorGemini {
			return true
		}
	}
	// Preserve universal .agents/hooks.json when running default/all-vendor priming
	// without an explicit Claude-Code-only selection.
	if hasVendorID(vendors, VendorAgentsMD) && !hasVendorID(vendors, VendorClaudeCode) {
		return true
	}
	return false
}

// WriteResult summarizes a prime-workspace write pass.
type WriteResult struct {
	Written     []string
	Overwritten []string // existing files replaced under --force (backups saved as *.bak)
	Backups     []string // backup paths created before --force overwrite
	Skipped     []string // existing files left untouched (use Force to overwrite)
	Warnings    []string // non-fatal operator advisories (e.g. out-of-date or locally edited directives)
	// Failed lists every blocked write/ensure target from this pass (GH-2989).
	Failed []string
}

func directiveBodyHash(body string) string {
	normalized := strings.TrimRight(body, "\r\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:8])
}

func generatedMarkerLine(body string) string {
	return fmt.Sprintf("<!-- %s-generated: sha256=%s -->", brand.ExecutableName(), directiveBodyHash(body))
}

// StampGeneratedDirective appends a lightweight freshness marker containing the
// sha256 digest of body (excluding the marker line itself).
func StampGeneratedDirective(body string) string {
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return body + generatedMarkerLine(body) + "\n"
}

func extractMarkerHash(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	prefix := fmt.Sprintf("<!-- %s-generated: sha256=", brand.ExecutableName())
	if !strings.HasPrefix(trimmed, prefix) || !strings.HasSuffix(trimmed, "-->") {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, prefix), "-->")
	hash := strings.TrimSpace(inner)
	if hash == "" {
		return "", false
	}
	return hash, true
}

func parseGeneratedDirective(content string) (recordedHash, body string, hasMarker bool) {
	lines := strings.Split(strings.TrimRight(content, "\r\n"), "\n")
	if len(lines) == 0 {
		return "", content, false
	}
	// Check bottom marker first (canonical placement).
	if h, ok := extractMarkerHash(lines[len(lines)-1]); ok {
		return h, strings.Join(lines[:len(lines)-1], "\n"), true
	}
	// Also tolerate top marker placement.
	if h, ok := extractMarkerHash(lines[0]); ok {
		return h, strings.Join(lines[1:], "\n"), true
	}
	return "", content, false
}

func looksLikeLegacyGeneratedDirective(content string) bool {
	markers := []string{
		"Agent Boot Protocol",
		"Continuous Autonomous Loop Discipline",
		"NEVER yield control",
		"## Orchestration & State Management",
	}
	for _, m := range markers {
		if strings.Contains(content, m) {
			return true
		}
	}
	return false
}

func jsonDeepEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

func defaultClaudeCodeSessionStartEntry(projectRoot string) map[string]any {
	return map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommand(projectRoot, "session-start", false),
				"timeout": float64(10),
			},
		},
	}
}

func defaultClaudeCodePreToolUseEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Agent",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommand(projectRoot, "pre-subagent", false),
				"timeout": float64(30),
			},
		},
	}
}

// defaultClaudeCodeSubagentStartEntry runs pre-subagent on SubagentStart, the only Claude Code
// event whose additionalContext reaches the subagent rather than the parent (#3502). It has no
// matcher so every agent type gets standing context; the hook itself skips utility agents.
func defaultClaudeCodeSubagentStartEntry(projectRoot string) map[string]any {
	return map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommand(projectRoot, "pre-subagent", false),
				"timeout": float64(30),
			},
		},
	}
}

func defaultClaudeCodePreEditEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Edit|Write|MultiEdit|NotebookEdit",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommand(projectRoot, "pre-edit", true),
				"timeout": float64(10),
			},
		},
	}
}

func defaultClaudeCodePreCommandEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Bash",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommand(projectRoot, "pre-command", false),
				"timeout": float64(10),
			},
		},
	}
}

func defaultClaudeCodeStopEntry(projectRoot string) map[string]any {
	return map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": claudeHookCommandWithArgs(projectRoot, "continuation", "--require-gate", false),
				"timeout": float64(15),
			},
		},
	}
}

func isManagedClaudeHookEntry(entry any, commandNeedle string) bool {
	entryMap, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	hooksList, ok := entryMap["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range hooksList {
		hMap, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if cmd := objects.GetString(hMap, "command"); cmd != "" && strings.Contains(cmd, commandNeedle) {
			return true
		}
	}
	return false
}

func upsertManagedClaudeHookEntry(entries []any, canonical map[string]any, commandNeedle string) ([]any, bool) {
	foundIdx := -1
	for i, entry := range entries {
		if isManagedClaudeHookEntry(entry, commandNeedle) {
			foundIdx = i
			break
		}
	}
	return replaceOrAppendManagedHook(entries, foundIdx, canonical)
}

func unmarshalJSONObject(data []byte) (map[string]any, error) {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func marshalIndentedJSONLine(v any) ([]byte, error) {
	return encodeJSONUnescaped(v, "  ")
}

// encodeJSONUnescaped encodes v without HTML escaping, newline-terminated;
// an empty indent yields compact output.
func encodeJSONUnescaped(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mergeJSONObjectWith(existing []byte, defaultJSON string, mergeFn func(root map[string]any) (bool, error)) ([]byte, bool, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return []byte(defaultJSON), true, nil
	}
	root, err := unmarshalJSONObject(existing)
	if err != nil {
		return nil, false, err
	}
	changed, err := mergeFn(root)
	if err != nil {
		return nil, false, err
	}
	merged, err := marshalIndentedJSONLine(root)
	if err != nil {
		return nil, false, err
	}
	return merged, changed, nil
}

func mergeClaudeCodeSettingsJSON(existing []byte, projectRoot string) ([]byte, bool, error) {
	return mergeJSONObjectWith(existing, DefaultClaudeCodeSettingsJSONForRoot(projectRoot), func(root map[string]any) (bool, error) {
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok || hooksMap == nil {
			hooksMap = map[string]any{}
		}

		changed := false

		sessionStart, _ := hooksMap["SessionStart"].([]any)
		sessionStart, sessionChanged := upsertManagedClaudeHookEntry(sessionStart, defaultClaudeCodeSessionStartEntry(projectRoot), "agent hook session-start")
		if sessionChanged {
			changed = true
		}
		hooksMap["SessionStart"] = sessionStart

		preToolUse, _ := hooksMap["PreToolUse"].([]any)
		preToolUse, preSubagentChanged := upsertManagedClaudeHookEntry(preToolUse, defaultClaudeCodePreToolUseEntry(projectRoot), "agent hook pre-subagent")
		if preSubagentChanged {
			changed = true
		}
		preToolUse, preEditChanged := upsertManagedClaudeHookEntry(preToolUse, defaultClaudeCodePreEditEntry(projectRoot), "agent hook pre-edit")
		if preEditChanged {
			changed = true
		}
		preToolUse, preCommandChanged := upsertManagedClaudeHookEntry(preToolUse, defaultClaudeCodePreCommandEntry(projectRoot), "agent hook pre-command")
		if preCommandChanged {
			changed = true
		}
		hooksMap["PreToolUse"] = preToolUse

		subagentStart, _ := hooksMap["SubagentStart"].([]any)
		subagentStart, subagentStartChanged := upsertManagedClaudeHookEntry(subagentStart, defaultClaudeCodeSubagentStartEntry(projectRoot), "agent hook pre-subagent")
		if subagentStartChanged {
			changed = true
		}
		hooksMap["SubagentStart"] = subagentStart

		stopHooks, _ := hooksMap["Stop"].([]any)
		stopHooks, stopChanged := upsertManagedClaudeHookEntry(stopHooks, defaultClaudeCodeStopEntry(projectRoot), "agent hook continuation")
		if stopChanged {
			changed = true
		}
		hooksMap["Stop"] = stopHooks

		root["hooks"] = hooksMap
		return changed, nil
	})
}

// DefaultCursorHooksJSON returns Cursor native .cursor/hooks.json PreToolUse hooks.
// Prefer DefaultCursorHooksJSONForRoot when the project root is known so hooks pin an absolute fallback root.
func DefaultCursorHooksJSON() string {
	return DefaultCursorHooksJSONForRoot("")
}

// DefaultCursorHooksJSONForRoot returns Cursor native .cursor/hooks.json PreToolUse hooks
// pinned to "${CURSOR_PROJECT_DIR:-<absRoot>}/bin/<exe>" with git worktree fallback.
func DefaultCursorHooksJSONForRoot(projectRoot string) string {
	root := map[string]any{
		"version": float64(1),
		"hooks": map[string]any{
			"preToolUse": []any{
				defaultCursorPreSubagentEntry(projectRoot),
				defaultCursorPreEditEntry(projectRoot),
				defaultCursorPreCommandEntry(projectRoot),
			},
		},
	}
	return marshalIndentedJSONLineOrEmpty(root)
}

func cursorHookCommand(projectRoot, subcommand string, failClosed bool) string {
	exe := brand.ExecutableName()
	var prefix, binExpr string
	if strings.TrimSpace(projectRoot) != "" {
		absRoot := projectRoot
		if resolved, err := filepath.Abs(projectRoot); err == nil {
			absRoot = resolved
		}
		absRoot = filepath.Clean(absRoot)
		if hasShellDoubleQuoteMeta(absRoot) {
			prefix = fmt.Sprintf("ROOT=%s; ", posixSingleQuote(absRoot))
			binExpr = fmt.Sprintf(`"${CURSOR_PROJECT_DIR:-$ROOT}/bin/%s"`, exe)
		} else {
			binExpr = fmt.Sprintf(`"${CURSOR_PROJECT_DIR:-%s}/bin/%s"`, absRoot, exe)
		}
	} else {
		binExpr = fmt.Sprintf(`"${CURSOR_PROJECT_DIR:-.}/bin/%s"`, exe)
	}

	wtFallback := fmt.Sprintf(
		`if [ ! -x "$BIN" ]; then _GDIR=$(git -C "${CURSOR_PROJECT_DIR:-.}" rev-parse --git-common-dir 2>/dev/null); if [ -n "$_GDIR" ]; then _MAIN=$(cd "${CURSOR_PROJECT_DIR:-.}" && cd "$_GDIR/.." 2>/dev/null && pwd); if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ]; then BIN="$_MAIN/bin/%s"; fi; fi; fi; `,
		exe, exe,
	)

	if failClosed {
		return fmt.Sprintf(
			`%sBIN=%s; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook %s --vendor cursor; else echo "%s %s guard blocked: project binary not executable at $BIN" >&2; exit 2; fi`,
			prefix, binExpr, wtFallback, subcommand, exe, subcommand,
		)
	}
	return fmt.Sprintf(
		`%sBIN=%s; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook %s --vendor cursor; else echo "%s %s advisory hook skipped: project binary not executable at $BIN" >&2; exit 0; fi`,
		prefix, binExpr, wtFallback, subcommand, exe, subcommand,
	)
}

func defaultCursorPreSubagentEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Task|Subagent|Agent",
		"command": cursorHookCommand(projectRoot, "pre-subagent", false),
		"timeout": float64(30),
	}
}

func defaultCursorPreEditEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Write|Edit|MultiEdit|StrReplace|NotebookEdit",
		"command": cursorHookCommand(projectRoot, "pre-edit", true),
		"timeout": float64(10),
	}
}

func defaultCursorPreCommandEntry(projectRoot string) map[string]any {
	return map[string]any{
		"matcher": "Shell|Bash",
		"command": cursorHookCommand(projectRoot, "pre-command", false),
		"timeout": float64(10),
	}
}

func isManagedCursorHookEntry(entry any, commandNeedle string) bool {
	entryMap, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	if cmd := objects.GetString(entryMap, "command"); cmd != "" && strings.Contains(cmd, commandNeedle) {
		return true
	}
	return false
}

func upsertManagedCursorHookEntry(entries []any, canonical map[string]any, commandNeedle string) ([]any, bool) {
	foundIdx := -1
	for i, entry := range entries {
		if isManagedCursorHookEntry(entry, commandNeedle) {
			foundIdx = i
			break
		}
	}
	return replaceOrAppendManagedHook(entries, foundIdx, canonical)
}

func mergeCursorHooksJSON(existing []byte, projectRoot string) ([]byte, bool, error) {
	return mergeJSONObjectWith(existing, DefaultCursorHooksJSONForRoot(projectRoot), func(root map[string]any) (bool, error) {
		changed := false
		if _, hasVersion := root["version"]; !hasVersion {
			root["version"] = float64(1)
			changed = true
		}
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok || hooksMap == nil {
			hooksMap = map[string]any{}
		}

		preToolUse, _ := hooksMap["preToolUse"].([]any)
		preToolUse, preSubagentChanged := upsertManagedCursorHookEntry(preToolUse, defaultCursorPreSubagentEntry(projectRoot), "agent hook pre-subagent")
		if preSubagentChanged {
			changed = true
		}
		preToolUse, preEditChanged := upsertManagedCursorHookEntry(preToolUse, defaultCursorPreEditEntry(projectRoot), "agent hook pre-edit")
		if preEditChanged {
			changed = true
		}
		preToolUse, preCommandChanged := upsertManagedCursorHookEntry(preToolUse, defaultCursorPreCommandEntry(projectRoot), "agent hook pre-command")
		if preCommandChanged {
			changed = true
		}
		hooksMap["preToolUse"] = preToolUse
		root["hooks"] = hooksMap
		return changed, nil
	})
}

func mergeAgentHooksJSON(existing []byte) ([]byte, bool, error) {
	return mergeJSONObjectWith(existing, DefaultAgentHooksJSON(), func(root map[string]any) (bool, error) {
		defaults, err := unmarshalJSONObject([]byte(DefaultAgentHooksJSON()))
		if err != nil {
			return false, err
		}
		changed := false
		for k, defVal := range defaults {
			curVal, exists := root[k]
			if !exists || !jsonDeepEqual(curVal, defVal) {
				root[k] = defVal
				changed = true
			}
		}
		return changed, nil
	})
}

// WriteVendorConfigs writes BootPayloadFor each vendor's config paths.
// Existing hand-edited or legacy files are preserved unless force is true; unmodified
// generated files with freshness markers are auto-refreshed when the template changes.
// JSON hook files (.claude/settings.json, .agents/hooks.json, .grok/hooks/cap-stop.json) are always merged non-destructively.
func WriteVendorConfigs(projectRoot string, vendors []Vendor, dryRun, force bool) (WriteResult, error) {
	var out WriteResult
	writeVendorBaseConfigs(projectRoot, vendors, dryRun, force, &out)

	if hasAgentHooksVendor(vendors) {
		if err := writeAgentHooksConfigs(projectRoot, dryRun, force, &out); err != nil {
			return out, err
		}
	}

	if hasVendorID(vendors, VendorClaudeCode) {
		err := writeMergedHookConfig(
			projectRoot,
			".claude/settings.json",
			"Claude Code hooks config",
			dryRun,
			force,
			func(existing []byte) ([]byte, bool, error) {
				return mergeClaudeCodeSettingsJSON(existing, projectRoot)
			},
			&out,
		)
		if err != nil {
			return out, err
		}
	}

	if hasVendorID(vendors, VendorGrokBuild) {
		if grokErr := writeGrokBuildStopHook(projectRoot, dryRun, force, &out); grokErr != nil {
			return out, grokErr
		}
	}

	if hasVendorID(vendors, VendorCursor) {
		err := writeMergedHookConfig(
			projectRoot,
			".cursor/hooks.json",
			"Cursor hooks config",
			dryRun,
			force,
			func(existing []byte) ([]byte, bool, error) {
				return mergeCursorHooksJSON(existing, projectRoot)
			},
			&out,
		)
		if err != nil {
			return out, err
		}
	}

	if len(out.Failed) > 0 {
		return out, errfmt.Errorf("%s", strings.Join(out.Failed, "; "))
	}
	return out, nil
}

func writeVendorBaseConfigs(projectRoot string, vendors []Vendor, dryRun, force bool, out *WriteResult) {
	for _, v := range vendors {
		canonicalBody := BootPayloadFor(v)
		payload := []byte(StampGeneratedDirective(canonicalBody))
		desiredHash := directiveBodyHash(canonicalBody)

		for _, rel := range v.ConfigRelPaths {
			writeSingleVendorConfig(projectRoot, rel, payload, desiredHash, dryRun, force, out)
		}
	}
}

func writeSingleVendorConfig(projectRoot, rel string, payload []byte, desiredHash string, dryRun, force bool, out *WriteResult) {
	relSlash := filepath.ToSlash(rel)
	abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
	exists := pathExists(abs)
	if exists && !force && !shouldAutoRefreshVendorConfig(abs, relSlash, desiredHash, out) {
		return
	}
	if dryRun {
		out.Written = append(out.Written, relSlash)
		return
	}
	if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
		out.Failed = append(out.Failed, errfmt.Newf("ensure dir for %s", relSlash).Wrap(err).Error())
		return
	}
	if force && exists {
		backupChangedVendorConfig(abs, relSlash, payload, out)
	}
	if err := fileutil.WriteSecureFile(abs, payload); err != nil {
		// Continue so every blocked host-config path is reported together (GH-2989).
		out.Failed = append(out.Failed, errfmt.Newf("write agent config %s", relSlash).Wrap(err).Error())
		return
	}
	out.Written = append(out.Written, relSlash)
}

func shouldAutoRefreshVendorConfig(abs, relSlash, desiredHash string, out *WriteResult) bool {
	existingBytes, readErr := fileutil.ReadFile(abs)
	if readErr != nil {
		out.Skipped = append(out.Skipped, relSlash)
		return false
	}
	existingStr := string(existingBytes)
	recordedHash, existingBody, hasMarker := parseGeneratedDirective(existingStr)
	if !hasMarker {
		out.Skipped = append(out.Skipped, relSlash)
		if looksLikeLegacyGeneratedDirective(existingStr) {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s was generated by an older version and is out of date; re-run with --force to refresh", relSlash))
		}
		return false
	}
	actualHash := directiveBodyHash(existingBody)
	if actualHash != recordedHash {
		out.Skipped = append(out.Skipped, relSlash)
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s has local edits and differs from the latest generated template; re-run with --force to refresh", relSlash))
		return false
	}
	if actualHash == desiredHash {
		out.Skipped = append(out.Skipped, relSlash)
		return false
	}
	return true
}

func backupChangedVendorConfig(abs, relSlash string, payload []byte, out *WriteResult) {
	prevBytes, rerr := fileutil.ReadFile(abs)
	if rerr != nil || bytes.Equal(prevBytes, payload) {
		return
	}
	bakAbs := abs + ".bak"
	if berr := fileutil.WriteSecureFile(bakAbs, prevBytes); berr == nil {
		out.Overwritten = append(out.Overwritten, relSlash)
		out.Backups = append(out.Backups, relSlash+".bak")
	}
}

func writeAgentHooksConfigs(projectRoot string, dryRun, force bool, out *WriteResult) error {
	targetHooks := []string{".agents/hooks.json"}
	if pathExists(filepath.Join(projectRoot, ".agent")) {
		targetHooks = append(targetHooks, ".agent/hooks.json")
	}
	for _, hooksRel := range targetHooks {
		if err := writeMergedHookConfig(projectRoot, hooksRel, "hooks config", dryRun, force, mergeAgentHooksJSON, out); err != nil {
			return err
		}
	}
	return nil
}

func writeMergedHookConfig(
	projectRoot, relPath, label string,
	dryRun, force bool,
	mergeFn func([]byte) ([]byte, bool, error),
	out *WriteResult,
) error {
	abs := filepath.Join(projectRoot, filepath.FromSlash(relPath))
	var existing []byte
	if pathExists(abs) {
		var readErr error
		existing, readErr = fileutil.ReadFile(abs)
		if readErr != nil {
			return errfmt.Newf("read %s %s", label, relPath).Wrap(readErr)
		}
	}
	merged, changed, mergeErr := mergeFn(existing)
	if mergeErr != nil {
		return errfmt.Newf("merge %s %s", label, relPath).Wrap(mergeErr)
	}
	if !changed && !force {
		out.Skipped = append(out.Skipped, relPath)
		return nil
	}
	if dryRun {
		out.Written = append(out.Written, relPath)
		return nil
	}
	if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
		out.Failed = append(out.Failed, errfmt.Newf("ensure dir for %s", relPath).Wrap(err).Error())
		return nil
	}
	if err := fileutil.WriteSecureFile(abs, merged); err != nil {
		out.Failed = append(out.Failed, errfmt.Newf("write %s %s", label, relPath).Wrap(err).Error())
		return nil
	}
	out.Written = append(out.Written, relPath)
	return nil
}

// SyncReport is the workspace→kernel registration artifact.
type SyncReport struct {
	Schema         string           `json:"schema"`
	UpdatedAt      string           `json:"updated_at"`
	Vector         string           `json:"vector"`
	Fingerprint    string           `json:"fingerprint,omitempty"`
	Detected       []DetectedVendor `json:"detected"`
	PrimedFiles    []string         `json:"primed_files"`
	SkippedFiles   []string         `json:"skipped_files,omitempty"`
	PackPaths      []string         `json:"pack_paths,omitempty"`
	SkillsLinked   []string         `json:"skills_linked,omitempty"`
	SkillsPruned   []string         `json:"skills_pruned,omitempty"`
	EdgeSignals    []EdgeSignal     `json:"edge_signals,omitempty"`
	SeatingCreated int              `json:"seating_created"`
	SmokeOK        bool             `json:"smoke_ok"`
	Notes          []string         `json:"notes,omitempty"`
}

// WriteSyncReport persists the sync report under SyncReportRelPath.
func WriteSyncReport(projectRoot string, report SyncReport, dryRun bool) (relPath string, err error) {
	relPath = SyncReportRelPath
	if report.Schema == "" {
		report.Schema = SyncReportSchema
	}
	if report.UpdatedAt == "" {
		report.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if dryRun {
		return relPath, nil
	}
	abs := filepath.Join(projectRoot, filepath.FromSlash(relPath))
	if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
		return "", errfmt.Newf("ensure sync report dir").Wrap(err)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", errfmt.Newf("marshal sync report").Wrap(err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteSecureFile(abs, data); err != nil {
		return "", errfmt.Newf("write sync report").Wrap(err)
	}
	return relPath, nil
}

// ReadSyncReport loads an existing sync report if present.
func ReadSyncReport(projectRoot string) (*SyncReport, error) {
	abs := filepath.Join(projectRoot, filepath.FromSlash(SyncReportRelPath))
	data, err := fileutil.ReadFile(abs)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("read sync report").Wrap(err)
	}
	var report SyncReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, errfmt.Newf("parse sync report").Wrap(err)
	}
	return &report, nil
}

func marshalIndentedJSONLineOrEmpty(root map[string]any) string {
	data, err := marshalIndentedJSONLine(root)
	if err != nil {
		return "{}\n"
	}
	return string(data)
}

func replaceOrAppendManagedHook(entries []any, foundIdx int, canonical map[string]any) ([]any, bool) {
	if foundIdx >= 0 {
		if !jsonDeepEqual(entries[foundIdx], canonical) {
			entries[foundIdx] = canonical
			return entries, true
		}
		return entries, false
	}
	return append(entries, canonical), true
}
