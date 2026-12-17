package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const maxSymlinkResolveHops = 40

type deniedWritePathRule struct {
	prefix string
	reason string
}

// mcpDeniedCredentialPaths enumerates workspace-relative sensitive credential and key paths
// that workspace agent tools (read_file, read_code, write_file, write_code, and execute_bash)
// must never read or overwrite, matched case-insensitively before and after symlink resolution.
var mcpDeniedCredentialPaths = []deniedWritePathRule{
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.CredentialsFile)), reason: "project credentials are protected"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "keystore")), reason: "project keystore is protected"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "seating")), reason: "seat credentials are protected"},
}

// mcpDeniedWritePaths enumerates workspace-relative paths that MCP write tools
// (zqk_write_file, zqk_write_code) must never overwrite, matched case-insensitively
// both before and after symlink resolution (issues #1842, #1843).
var mcpDeniedWritePaths = []deniedWritePathRule{
	{prefix: paths.ProcessDir, reason: "kernel process state must be mutated via CLI"},
	{prefix: paths.ProcessInternalDir, reason: "internal kernel process state is read-only"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.ObjectDraftsDir)), reason: "kernel draft plane must be mutated via CLI"},
	{prefix: ".git", reason: "VCS configuration and hooks are code-execution paths"},
	{prefix: ".claude", reason: "host agent settings are code-execution paths"},
	{prefix: ".cursor", reason: "host IDE settings are code-execution paths"},
	{prefix: ".mcp.json", reason: "MCP server configuration is a code-execution path"},
	{prefix: "bin/zqk", reason: "compiled product binary cannot be overwritten via MCP"},
	{prefix: "bin/zqk-vet", reason: "compiled product binary cannot be overwritten via MCP"},
	{prefix: "bin/zqk-sched", reason: "compiled product binary cannot be overwritten via MCP"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "cli", "specs")), reason: "kernel CLI command specs are protected"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "ides")), reason: "IDE integration configs are protected"},
	{prefix: filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "config")), reason: "kernel configuration is protected"},
}

func matchDeniedPathRule(relPath string, rules []deniedWritePathRule) (deniedWritePathRule, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	clean := filepath.ToSlash(filepath.Clean(normalized))
	clean = strings.TrimPrefix(clean, "./")
	clean = strings.TrimPrefix(clean, "/")
	lower := strings.ToLower(clean)
	if lower == "" || lower == "." {
		return deniedWritePathRule{}, false
	}

	for _, rule := range rules {
		denied := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rule.prefix)), "./"))
		if lower == denied || strings.HasPrefix(lower, denied+"/") {
			return rule, true
		}
	}
	return deniedWritePathRule{}, false
}

// checkMCPWritePathDenylist rejects workspace-relative paths that target guarded
// kernel directories or high-risk code-execution/tamper paths, using case-insensitive
// segment matching to prevent bypasses on case-insensitive filesystems (APFS/NTFS).
func checkMCPWritePathDenylist(relPath string) error {
	if rule, ok := matchDeniedPathRule(relPath, mcpDeniedCredentialPaths); ok {
		return fmt.Errorf("access denied: MCP write tools cannot modify protected path %q (%s)", relPath, rule.reason)
	}
	if rule, ok := matchDeniedPathRule(relPath, mcpDeniedWritePaths); ok {
		return fmt.Errorf("access denied: MCP write tools cannot modify protected path %q (%s)", relPath, rule.reason)
	}
	return nil
}

// checkMCPReadPathDenylist rejects workspace-relative paths targeting sensitive
// credential or private key material (.zqk/credentials, .zqk/keystore, .zqk/seating).
func checkMCPReadPathDenylist(relPath string) error {
	if rule, ok := matchDeniedPathRule(relPath, mcpDeniedCredentialPaths); ok {
		return fmt.Errorf("access denied: workspace tools cannot read sensitive credential path %q (%s)", relPath, rule.reason)
	}
	return nil
}

// checkMCPSensitiveCredentialReadDenylist delegates to checkMCPReadPathDenylist.
func checkMCPSensitiveCredentialReadDenylist(relPath string) error {
	return checkMCPReadPathDenylist(relPath)
}

// resolveTargetPathWithSymlinks resolves absPath to its real filesystem target even when
// the final file, intermediate parent directories, or symlink targets do not yet exist
// (closing dangling symlink escapes such as `ln -s ../outside/d.txt dl2`).
func resolveTargetPathWithSymlinks(absPath string) (string, error) {
	cur := filepath.Clean(absPath)

	for hop := 0; hop < maxSymlinkResolveHops; hop++ {
		if ev, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(ev), nil
		}

		// Walk upward using Lstat (which succeeds on dangling symlinks) to locate
		// the deepest existing path component and capture non-existent tail segments.
		prefix := cur
		var tail []string
		var foundInfo os.FileInfo

		for {
			info, err := fileutil.Lstat(prefix)
			if err == nil {
				foundInfo = info
				break
			}
			if !fileutil.IsNotExist(err) {
				return "", fmt.Errorf("failed to inspect path %q: %w", prefix, err)
			}
			parent := filepath.Dir(prefix)
			if parent == prefix {
				// Reached filesystem root without finding an existing entry.
				return cur, nil
			}
			tail = append([]string{filepath.Base(prefix)}, tail...)
			prefix = parent
		}

		if foundInfo != nil && foundInfo.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := fileutil.Readlink(prefix)
			if err != nil {
				return "", fmt.Errorf("failed to read symlink %q: %w", prefix, err)
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(prefix), linkTarget)
			}
			cur = linkTarget
			for _, seg := range tail {
				cur = filepath.Join(cur, seg)
			}
			cur = filepath.Clean(cur)
			continue
		}

		// prefix exists and is not a symlink itself; evaluate any ancestor symlinks
		// (for example /var -> /private/var on macOS) and re-attach non-existent tail.
		evalPrefix := prefix
		if ev, err := filepath.EvalSymlinks(prefix); err == nil {
			evalPrefix = ev
		}
		resolved := evalPrefix
		for _, seg := range tail {
			resolved = filepath.Join(resolved, seg)
		}
		return filepath.Clean(resolved), nil
	}

	return "", fmt.Errorf("access denied: too many symlink hops resolving %q", absPath)
}
