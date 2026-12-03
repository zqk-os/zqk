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

	hookIn, ok := parseClaudeCodeHookInput(in, "pre-edit")
	if !ok {
		return nil
	}

	if !isPreEditTool(hookIn.ToolName) || hookIn.ToolInput == nil {
		return nil
	}

	targetPaths := extractPreEditTargetPaths(hookIn.ToolInput)
	if len(targetPaths) == 0 {
		return nil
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
		return nil
	}

	canonicalProcessDir := canonicalizeHookPath(filepath.Join(resolvedRoot, paths.ProjectDataDir, paths.ProcessSubdir))

	for _, rawTarget := range targetPaths {
		resolvedTarget := rawTarget
		if !filepath.IsAbs(resolvedTarget) && baseDir != "" {
			resolvedTarget = filepath.Join(baseDir, resolvedTarget)
		}
		canonicalTarget := canonicalizeHookPath(resolvedTarget)
		if isPathWithinDir(canonicalTarget, canonicalProcessDir) {
			return emitClaudeCodePreEditDeny(out)
		}
	}

	return nil
}

func isPreEditTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return true
	default:
		return false
	}
}

func extractPreEditTargetPaths(toolInput map[string]any) []string {
	var targets []string
	for _, key := range []string{"file_path", "path", "notebook_path"} {
		if val, ok := toolInput[key].(string); ok {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				targets = append(targets, trimmed)
			}
		}
	}
	if edits, ok := toolInput["edits"].([]any); ok {
		for _, item := range edits {
			editMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			for _, key := range []string{"file_path", "path"} {
				if val, ok := editMap[key].(string); ok {
					if trimmed := strings.TrimSpace(val); trimmed != "" {
						targets = append(targets, trimmed)
					}
				}
			}
		}
	}
	return targets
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
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolvedParent)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func isPathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func emitClaudeCodePreEditDeny(out io.Writer) error {
	exe := brand.ExecutableName()
	payload := claudeCodePreEditDenyOutput{
		HookSpecificOutput: claudeCodePreEditDenySpecific{
			HookEventName:      "PreToolUse",
			PermissionDecision: "deny",
			PermissionDecisionReason: fmt.Sprintf(
				"Direct edits under %s/ are prohibited; use '%s object update' or '%s new <kind>' instead.",
				paths.ProcessDir,
				exe,
				exe,
			),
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
