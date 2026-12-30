package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

type claudeCodePreEditDenyOutput struct {
	SystemMessage      string                        `json:"systemMessage,omitempty"`
	SuppressOutput     bool                          `json:"suppressOutput,omitempty"`
	HookSpecificOutput claudeCodePreEditDenySpecific `json:"hookSpecificOutput"`
}

type claudeCodePreEditDenySpecific struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

func newPreEditHookCmd() *cobra.Command {
	var vendor string
	var projectRoot string
	var rawOutput bool

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookPreEditCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, _ []string) error {
			defer flushHookStreamTee()
			in, out, v, pr := prepareHookVendorCommand(cmd, vendor, projectRoot)
			return runPreEditHookWithOptions(pr, v, rawOutput, in, out)
		},
	})

	ensureHookVendorAndProjectRootFlags(cmd, &vendor, &projectRoot, "claude_code")
	ensureClaudeCodeRawOutputFlag(cmd, &rawOutput)
	return cmd
}

func runPreEditHookWithDeps(projectRoot, vendor string, in io.Reader, out io.Writer) error {
	return runPreEditHookWithOptions(projectRoot, vendor, false, in, out)
}

func runPreEditHookWithOptions(projectRoot, vendor string, rawOutput bool, in io.Reader, out io.Writer) error {
	start := time.Now()
	var (
		resolvedRoot string
		baseDir      string
		sessionID    string
		toolName     string
		targetPaths  []string
		decision     string
		reason       string
	)
	defer func() {
		targetRoot := resolvedRoot
		if targetRoot == "" {
			targetRoot = strings.TrimSpace(projectRoot)
		}
		teeHookStreamEvent(targetRoot, observer.StreamEvent{
			StreamEventCommon: observer.StreamEventCommon{
				Hook:       observer.StreamHookPreEdit,
				Vendor:     vendor,
				ToolName:   toolName,
				Decision:   decision,
				Reason:     reason,
				TargetPath: strings.Join(targetPaths, ","),
			},
			SessionID:   sessionID,
			Cwd:         baseDir,
			ProjectRoot: targetRoot,
		}, start)
	}()

	cursorMode := isCursorHookVendor(vendor)
	emitDeny := func(r string) error {
		decision = "deny"
		reason = r
		if cursorMode {
			return emitCursorHookDecision(out, cursorPreToolUseOutput{
				Decision: "deny",
				Reason:   r,
			})
		}
		return emitClaudeCodePreEditDenyWithOptions(out, r, rawOutput)
	}
	emitAllow := func() error {
		decision = "allow"
		if cursorMode {
			return emitCursorHookDecision(out, cursorPreToolUseOutput{Decision: "allow"})
		}
		return nil
	}

	inputBytes, readErr := safeDrainInput(in)
	if readErr != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return emitDeny("Pre-edit guard denied request: empty or unreadable hook payload (fail-closed).")
	}

	var hookIn claudeCodeHookInput
	if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
		return emitDeny("Pre-edit guard denied request: malformed hook JSON payload (fail-closed).")
	}
	toolName = hookIn.ToolName

	isEdit := isPreEditTool(hookIn.ToolName)
	isShell := !isEdit && isCommandTool(hookIn.ToolName)
	if !isEdit && !isShell {
		return emitAllow()
	}
	if hookIn.ToolInput == nil {
		return emitDeny("Pre-edit guard denied request: missing tool_input (fail-closed).")
	}

	var denyReason string
	var allowEarly bool
	targetPaths, denyReason, allowEarly = resolvePreEditTargetPaths(hookIn.ToolInput, isEdit)
	if denyReason != "" {
		return emitDeny(denyReason)
	}
	if allowEarly {
		return emitAllow()
	}

	baseDir, resolvedRoot = resolvePreEditBaseAndRoot(projectRoot, hookIn)
	if resolvedRoot == "" {
		return emitDeny("Pre-edit guard denied request: unable to resolve project root (fail-closed).")
	}

	sessionID = strings.TrimSpace(hookIn.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(hookIn.ConversationID)
	}
	if authErr := authcred.VerifyPresentedCredential(resolvedRoot); authErr != nil {
		return emitDeny(fmt.Sprintf("Pre-edit guard denied request: %v (fail-closed).", authErr))
	}
	if denied, reason := evaluateProtectedWriteTargets(resolvedRoot, baseDir, sessionID, hookIn.ToolInput, targetPaths); denied {
		return emitDeny(reason)
	}

	return emitAllow()
}

func resolvePreEditTargetPaths(toolInput map[string]any, isEdit bool) (targetPaths []string, denyReason string, allowEarly bool) {
	if isEdit {
		pathsFound, validTargets := extractPreEditTargetPathsStrict(toolInput)
		if !validTargets || len(pathsFound) == 0 {
			return nil, "Pre-edit guard denied request: missing or invalid target file_path in tool_input (fail-closed).", false
		}
		return pathsFound, "", false
	}
	cmdLine := extractShellCommandFromInput(toolInput)
	if strings.TrimSpace(cmdLine) == "" {
		return nil, "", true
	}
	pathsFound := extractShellWriteTargets(cmdLine)
	if len(pathsFound) == 0 {
		return nil, "", true
	}
	return pathsFound, "", false
}

func resolvePreEditBaseAndRoot(projectRoot string, hookIn claudeCodeHookInput) (baseDir, resolvedRoot string) {
	baseDir = strings.TrimSpace(hookIn.Cwd)
	if baseDir == "" && len(hookIn.WorkspaceRoots) > 0 {
		baseDir = strings.TrimSpace(hookIn.WorkspaceRoots[0])
	}
	if baseDir == "" {
		baseDir = strings.TrimSpace(projectRoot)
	}
	if baseDir == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			baseDir = wd
		}
	}

	resolvedRoot = strings.TrimSpace(projectRoot)
	if resolvedRoot == "" && baseDir != "" {
		if detected := paths.ResolveProjectRoot(baseDir); detected != "" {
			resolvedRoot = detected
		} else {
			resolvedRoot = baseDir
		}
	}
	if resolvedRoot == "" {
		resolvedRoot = paths.ResolveProjectRoot(".")
	}
	return baseDir, resolvedRoot
}

// evaluateProtectedWriteTargets checks candidate targetPaths against .zqk/process/ and
// project-level protected paths, requiring a live signed grant for protected writes.
func evaluateProtectedWriteTargets(resolvedRoot, baseDir, hookSessionID string, toolInput map[string]any, targetPaths []string) (bool, string) {
	if len(targetPaths) == 0 {
		return false, ""
	}
	canonicalRoot := canonicalizeHookPath(resolvedRoot)
	canonicalProcessDir := canonicalizeHookPath(filepath.Join(resolvedRoot, paths.ProjectDataDir, paths.ProcessSubdir))

	// Fail-closed: load protected-path set; if unreadable or malformed, deny writes.
	protectedPatterns, protErr := guard.LoadProtectedPaths(resolvedRoot)
	if protErr != nil {
		return true, fmt.Sprintf("Pre-edit guard denied request: protected-path config unreadable (fail-closed): %v", protErr)
	}

	accountID := resolveHookAccountID(resolvedRoot, toolInput)
	sessionID := resolveHookSessionID(hookSessionID, resolvedRoot)

	for _, rawTarget := range targetPaths {
		resolvedTarget := rawTarget
		if !filepath.IsAbs(resolvedTarget) && baseDir != "" {
			resolvedTarget = filepath.Join(baseDir, resolvedTarget)
		}
		canonicalTarget := canonicalizeHookPath(resolvedTarget)
		if isWithinProtectedProcessDir(canonicalTarget, canonicalProcessDir) {
			exe := brand.ExecutableName()
			return true, fmt.Sprintf(
				"Direct edits under %s/ are prohibited; use '%s object update' or '%s new <kind>' instead.",
				paths.ProcessDir, exe, exe,
			)
		}

		// Check project-level protected paths/globs.
		relPath := computeProjectRelPath(canonicalRoot, canonicalTarget)
		if relPath == "" {
			continue
		}
		if matched, matchedPattern := guard.MatchProtectedPath(relPath, protectedPatterns); matched && matchedPattern != "" {
			if _, authErr := guard.AuthorizeProtectedWrite(resolvedRoot, relPath, accountID, sessionID, time.Now().UTC()); authErr != nil {
				return true, authErr.Error()
			}
		}
	}

	return false, ""
}

func resolveHookAccountID(projectRoot string, toolInput map[string]any) string {
	if acct, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); ok {
		return acct
	}
	if toolInput != nil {
		if acct := strings.TrimSpace(objects.GetString(toolInput, "account_id")); acct != "" {
			return acct
		}
	}
	return pkgctx.GuestAccountID
}

func resolveHookSessionID(hookSessionID, projectRoot string) string {
	if s := strings.TrimSpace(hookSessionID); s != "" {
		return s
	}
	if s := strings.TrimSpace(zqkenv.SessionID().Get()); s != "" {
		return s
	}
	if projectRoot != "" {
		if s := strings.TrimSpace(zqksession.GetCurrentID(projectRoot)); s != "" {
			return s
		}
	}
	return ""
}

func computeProjectRelPath(canonicalRoot, canonicalTarget string) string {
	if !fileutil.IsPathWithinDir(canonicalTarget, canonicalRoot) &&
		!fileutil.IsPathWithinDir(strings.ToLower(canonicalTarget), strings.ToLower(canonicalRoot)) {
		return ""
	}
	rel, err := filepath.Rel(canonicalRoot, canonicalTarget)
	if err != nil {
		return ""
	}
	norm := guard.NormalizeRelPath(rel)
	if norm == "" || strings.HasPrefix(norm, "..") {
		return ""
	}
	return norm
}

func extractShellCommandFromInput(toolInput map[string]any) string {
	for _, key := range []string{"command", "command_line", "CommandLine", "cmd"} {
		if s := objects.GetString(toolInput, key); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

var (
	shellRedirectRe = regexp.MustCompile(`(?:>>?|1>>?|2>>?|&>>?)\s*["']?([^\s"'|;&]+)`)
	shellMutatorRe  = regexp.MustCompile(`(?i)\b(?:tee|cp|mv|rm|touch|chmod|chown|truncate|install|ln|patch|dd)\b|\bsed\s+[^\n]*-i|\bperl\s+[^\n]*-i|\b(?:python|python3|node|ruby)\b`)
)

// extractShellWriteTargets identifies candidate file paths targeted for mutation by a shell command.
// Read-only commands (e.g., cat, ls, rg, git status) return nil.
func extractShellWriteTargets(cmdLine string) []string {
	var targets []string
	seen := make(map[string]struct{})
	addTarget := func(p string) {
		trimmed := strings.Trim(strings.TrimSpace(p), `"'`+"`")
		trimmed = strings.TrimRight(trimmed, ";,)")
		if trimmed == "" || strings.HasPrefix(trimmed, "-") || trimmed == "/dev/null" {
			return
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			targets = append(targets, trimmed)
		}
	}

	// 1. Capture shell output redirections (> file, >> file, etc.)
	for _, m := range shellRedirectRe.FindAllStringSubmatch(cmdLine, -1) {
		if len(m) > 1 {
			addTarget(m[1])
		}
	}

	// 2. If command invokes a file-mutating utility or scripting runtime, inspect path-like tokens.
	if shellMutatorRe.MatchString(cmdLine) {
		tokens := tokenizeShellArgs(cmdLine)
		for _, tok := range tokens {
			if strings.HasPrefix(tok, "of=") {
				addTarget(strings.TrimPrefix(tok, "of="))
				continue
			}
			if looksLikeFilePathToken(tok) {
				addTarget(tok)
			}
		}
	}

	return targets
}

func tokenizeShellArgs(cmdLine string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	for _, r := range cmdLine {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '|' || r == '&' || r == '(' || r == ')':
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func looksLikeFilePathToken(tok string) bool {
	if tok == "" || strings.HasPrefix(tok, "-") {
		return false
	}
	return strings.Contains(tok, "/") ||
		strings.HasPrefix(tok, ".") ||
		strings.HasSuffix(strings.ToLower(tok), ".md") ||
		strings.HasSuffix(strings.ToLower(tok), ".json") ||
		strings.HasSuffix(strings.ToLower(tok), ".yaml") ||
		strings.HasSuffix(strings.ToLower(tok), ".yml") ||
		strings.HasSuffix(strings.ToLower(tok), ".sh")
}

// isWithinProtectedProcessDir checks containment both case-sensitively and case-insensitively
// so case-variant paths like .ZQK/Process cannot bypass the guard on case-insensitive filesystems (e.g. macOS APFS).
func isWithinProtectedProcessDir(canonicalTarget, canonicalProcessDir string) bool {
	if fileutil.IsPathWithinDir(canonicalTarget, canonicalProcessDir) {
		return true
	}
	return fileutil.IsPathWithinDir(strings.ToLower(canonicalTarget), strings.ToLower(canonicalProcessDir))
}

func isPreEditTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "Edit", "Write", "MultiEdit", "NotebookEdit", "StrReplace":
		return true
	default:
		return false
	}
}

func extractPreEditTargetPathsStrict(toolInput map[string]any) ([]string, bool) {
	var targets []string
	for _, key := range []string{"file_path", "path", "notebook_path"} {
		raw, exists := toolInput[key]
		if !exists {
			continue
		}
		val, ok := raw.(string)
		if !ok {
			return nil, false
		}
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			targets = append(targets, trimmed)
		}
	}
	if rawEdits, exists := toolInput["edits"]; exists {
		edits, ok := rawEdits.([]any)
		if !ok {
			return nil, false
		}
		for _, item := range edits {
			editMap, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			for _, key := range []string{"file_path", "path"} {
				raw, exists := editMap[key]
				if !exists {
					continue
				}
				val, ok := raw.(string)
				if !ok {
					return nil, false
				}
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					targets = append(targets, trimmed)
				}
			}
		}
	}
	return targets, true
}

// canonicalizeHookPath cleans and resolves symlinks for both existing and not-yet-created paths.
func canonicalizeHookPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}

	// Walk up until we find an existing ancestor so symlinks (e.g. /var -> /private/var on macOS)
	// resolve consistently even when Write targets a file that does not exist yet.
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolvedParent, err := filepath.EvalSymlinks(cur); err == nil {
			parts := []string{resolvedParent}
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func emitClaudeCodePreEditDenyWithReason(out io.Writer, reason string) error {
	return emitClaudeCodePreEditDenyWithOptions(out, reason, false)
}

func emitClaudeCodePreEditDenyWithOptions(out io.Writer, reason string, rawOutput bool) error {
	payload := claudeCodePreEditDenyOutput{
		HookSpecificOutput: claudeCodePreEditDenySpecific{
			HookEventName:            "PreToolUse",
			PermissionDecision:       "deny",
			PermissionDecisionReason: reason,
		},
	}
	if !rawOutput {
		payload.SystemMessage = claudeCodeSystemMessage(reason, "zqk: tool call blocked by hook")
		payload.SuppressOutput = true
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = out.Write(raw)
	return err
}
