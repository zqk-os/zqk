package agentonboard

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	grokBuildHooksRelPath       = ".grok/hooks/cap-stop.json"
	grokBuildStopTimeoutSec     = 45
	grokBuildMaxContinuations   = 500
	grokBuildDefaultSeatID      = "grok-build"
	grokBuildContinuationNeedle = "agent hook continuation"
)

// DefaultGrokBuildStopHooksJSON returns the native Grok Build Stop hook file.
func DefaultGrokBuildStopHooksJSON() string {
	return DefaultGrokBuildStopHooksJSONForRoot("")
}

// DefaultGrokBuildStopHooksJSONForRoot returns a native Grok Build Stop hook
// that invokes the project binary with seat isolation, CAP gating, and timeout.
func DefaultGrokBuildStopHooksJSONForRoot(projectRoot string) string {
	root := map[string]any{
		"hooks": map[string]any{
			"Stop": []any{
				defaultGrokBuildStopEntry(projectRoot),
			},
		},
	}
	return marshalIndentedJSONLineOrEmpty(root)
}

func defaultGrokBuildStopEntry(projectRoot string) map[string]any {
	return map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": grokBuildStopHookCommand(projectRoot),
				"timeout": float64(grokBuildStopTimeoutSec),
			},
		},
	}
}

func grokBuildStopHookCommand(projectRoot string) string {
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
			binExpr = fmt.Sprintf(`"${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-$ROOT}}/bin/%s"`, exe)
		} else {
			binExpr = fmt.Sprintf(`"${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-%s}}/bin/%s"`, absRoot, exe)
		}
	} else {
		binExpr = fmt.Sprintf(`"${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-.}}/bin/%s"`, exe)
	}

	wtFallback := fmt.Sprintf(
		`if [ ! -x "$BIN" ]; then _GDIR=$(git -C "${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-.}}" rev-parse --git-common-dir 2>/dev/null); if [ -n "$_GDIR" ]; then _MAIN=$(cd "${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-.}}" && cd "$_GDIR/.." 2>/dev/null && pwd); if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ]; then BIN="$_MAIN/bin/%s"; fi; fi; fi; `,
		exe, exe,
	)

	return fmt.Sprintf(
		`%sBIN=%s; SEAT="${ZQK_AGENT_ID:-${ZQK_SEAT_ID:-%s}}"; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook continuation --vendor grok_build --require-gate --agent-id "$SEAT" --max-continuations %d; else echo "%s continuation advisory hook skipped: project binary not executable at $BIN" >&2; exit 0; fi`,
		prefix, binExpr, grokBuildDefaultSeatID, wtFallback, grokBuildMaxContinuations, exe,
	)
}

func mergeGrokBuildStopHooksJSON(existing []byte, projectRoot string) ([]byte, bool, error) {
	return mergeJSONObjectWith(existing, DefaultGrokBuildStopHooksJSONForRoot(projectRoot), func(root map[string]any) (bool, error) {
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok || hooksMap == nil {
			hooksMap = map[string]any{}
		}
		stopHooks, _ := hooksMap["Stop"].([]any)
		stopHooks, changed := upsertManagedClaudeHookEntry(stopHooks, defaultGrokBuildStopEntry(projectRoot), grokBuildContinuationNeedle)
		hooksMap["Stop"] = stopHooks
		root["hooks"] = hooksMap
		return changed, nil
	})
}

func writeGrokBuildStopHook(projectRoot string, dryRun, force bool, out *WriteResult) error {
	hooksAbs := filepath.Join(projectRoot, filepath.FromSlash(grokBuildHooksRelPath))
	var existing []byte
	if pathExists(hooksAbs) {
		var readErr error
		existing, readErr = fileutil.ReadFile(hooksAbs)
		if readErr != nil {
			return errfmt.Newf("read Grok Build hooks config %s", grokBuildHooksRelPath).Wrap(readErr)
		}
	}
	merged, changed, mergeErr := mergeGrokBuildStopHooksJSON(existing, projectRoot)
	if mergeErr != nil {
		return errfmt.Newf("merge Grok Build hooks config %s", grokBuildHooksRelPath).Wrap(mergeErr)
	}
	if !changed && !force {
		out.Skipped = append(out.Skipped, grokBuildHooksRelPath)
		return nil
	}
	if dryRun {
		out.Written = append(out.Written, grokBuildHooksRelPath)
		return nil
	}
	if err := fileutil.EnsureDir(filepath.Dir(hooksAbs)); err != nil {
		out.Failed = append(out.Failed, errfmt.Newf("ensure dir for %s", grokBuildHooksRelPath).Wrap(err).Error())
		return nil
	}
	if err := fileutil.WriteSecureFile(hooksAbs, merged); err != nil {
		out.Failed = append(out.Failed, errfmt.Newf("write Grok Build hooks config %s", grokBuildHooksRelPath).Wrap(err).Error())
		return nil
	}
	out.Written = append(out.Written, grokBuildHooksRelPath)
	return nil
}
