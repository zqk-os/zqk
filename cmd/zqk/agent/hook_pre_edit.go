package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type claudeCodePreEditDenyOutput struct {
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

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookPreEditCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, out := commandIO(cmd)
			v, pr := resolveHookVendorAndProjectRoot(cmd, vendor, projectRoot)
			return runPreEditHookWithDeps(pr, v, in, out)
		},
	})

	ensureHookVendorAndProjectRootFlags(cmd, &vendor, &projectRoot, "claude_code")
	return cmd
}

func runPreEditHookWithDeps(projectRoot, vendor string, in io.Reader, out io.Writer) error {
	_ = vendor // Reserved for future non-Claude vendor adapters; currently emits Claude Code PreToolUse schema.

	inputBytes, readErr := safeDrainInput(in)
	if readErr != nil || len(strings.TrimSpace(string(inputBytes))) == 0 {
		return emitClaudeCodePreEditDenyWithReason(out, "Pre-edit guard denied request: empty or unreadable hook payload (fail-closed).")
	}

	var hookIn claudeCodeHookInput
	if err := json.Unmarshal(inputBytes, &hookIn); err != nil {
		return emitClaudeCodePreEditDenyWithReason(out, "Pre-edit guard denied request: malformed hook JSON payload (fail-closed).")
	}

	if !isPreEditTool(hookIn.ToolName) {
		return nil
	}
	if hookIn.ToolInput == nil {
		return emitClaudeCodePreEditDenyWithReason(out, "Pre-edit guard denied request: missing tool_input for edit tool (fail-closed).")
	}

	targetPaths, validTargets := extractPreEditTargetPathsStrict(hookIn.ToolInput)
	if !validTargets || len(targetPaths) == 0 {
		return emitClaudeCodePreEditDenyWithReason(out, "Pre-edit guard denied request: missing or invalid target file_path in tool_input (fail-closed).")
	}

	baseDir := strings.TrimSpace(hookIn.Cwd)
	if baseDir == "" {
		baseDir = strings.TrimSpace(projectRoot)
	}
	if baseDir == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			baseDir = wd
		}
	}

	resolvedRoot := strings.TrimSpace(projectRoot)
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
	if resolvedRoot == "" {
		return emitClaudeCodePreEditDenyWithReason(out, "Pre-edit guard denied request: unable to resolve project root (fail-closed).")
	}

	canonicalProcessDir := canonicalizeHookPath(filepath.Join(resolvedRoot, paths.ProjectDataDir, paths.ProcessSubdir))

	for _, rawTarget := range targetPaths {
		resolvedTarget := rawTarget
		if !filepath.IsAbs(resolvedTarget) && baseDir != "" {
			resolvedTarget = filepath.Join(baseDir, resolvedTarget)
		}
		canonicalTarget := canonicalizeHookPath(resolvedTarget)
		if isWithinProtectedProcessDir(canonicalTarget, canonicalProcessDir) {
			return emitClaudeCodePreEditDeny(out)
		}
	}

	return nil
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
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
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

func emitClaudeCodePreEditDeny(out io.Writer) error {
	exe := brand.ExecutableName()
	return emitClaudeCodePreEditDenyWithReason(out, fmt.Sprintf(
		"Direct edits under %s/ are prohibited; use '%s object update' or '%s new <kind>' instead.",
		paths.ProcessDir,
		exe,
		exe,
	))
}

func emitClaudeCodePreEditDenyWithReason(out io.Writer, reason string) error {
	payload := claudeCodePreEditDenyOutput{
		HookSpecificOutput: claudeCodePreEditDenySpecific{
			HookEventName:            "PreToolUse",
			PermissionDecision:       "deny",
			PermissionDecisionReason: reason,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = out.Write(raw)
	return err
}
