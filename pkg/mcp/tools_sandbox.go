package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/tde"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// highRiskBashPolicyID is the kernel POL whose body lists extra high-risk bash tokens.
const highRiskBashPolicyID = "POL-CODE-HIGH-RISK-BASH-001"

// fileSandboxRoot is where write/read/bash file I/O lands. Isolated ATK
// worktrees set AGENT_WORKTREE_ROOT so the kernel PROJECT_ROOT (sessions,
// objects) stays on studio.
func fileSandboxRoot(projectRoot string) string {
	if wt := strings.TrimSpace(zqkenv.AgentWorktreeRoot().Get()); wt != "" {
		return wt
	}
	return projectRoot
}

func (s *Server) fileSandboxRoot() string {
	return fileSandboxRoot(s.GetProjectRoot())
}

func resolvePathUnderAbsRoot(absRoot, path, rootLabel string) (string, error) {
	if filepath.IsAbs(path) {
		if !paths.UnderProjectRoot(absRoot, path) {
			return "", fmt.Errorf("access denied: path %q escapes %s", path, rootLabel)
		}
		return filepath.Clean(path), nil
	}
	resolvedPath, err := paths.ProjectPath(absRoot, path)
	if err != nil {
		return "", fmt.Errorf("access denied: path %q escapes %s: %w", path, rootLabel, err)
	}
	return resolvedPath, nil
}

func resolveAndVerifySymlinkedTarget(absRoot, resolvedPath string) (evalRoot, finalTarget string, err error) {
	evalRoot = absRoot
	if ev, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		evalRoot = ev
	}

	evalDir, err := resolveTargetPathWithSymlinks(filepath.Dir(resolvedPath))
	if err != nil {
		return "", "", err
	}
	if !paths.UnderProjectRoot(evalRoot, evalDir) {
		return "", "", fmt.Errorf("access denied: directory symlink traversal outside project root")
	}

	finalTarget, err = resolveTargetPathWithSymlinks(resolvedPath)
	if err != nil {
		return "", "", err
	}
	if !paths.UnderProjectRoot(evalRoot, finalTarget) {
		return "", "", fmt.Errorf("access denied: file symlink traversal outside project root")
	}

	return evalRoot, finalTarget, nil
}

func resolveSandboxPath(root, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if root == "" || root == "." {
		root = "."
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("failed to resolve sandbox root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	resolvedPath, err := resolvePathUnderAbsRoot(absRoot, path, "sandbox root")
	if err != nil {
		return "", err
	}

	if _, _, err := resolveAndVerifySymlinkedTarget(absRoot, resolvedPath); err != nil {
		return "", err
	}

	return resolvedPath, nil
}

func (s *Server) isHighRiskBashCommand(ctx context.Context, cmdStr string) bool {
	lowerCmd := strings.ToLower(cmdStr)

	// Default fallback in case storage fails
	highRiskTokens := []string{"rm", "mv", "chmod", "chown", "curl", "wget", "git push", "git commit", "sudo", "apt", "brew", "yum", "apk"}

	if s != nil && s.storageProvider != nil {
		obj, err := s.storageProvider.Read(ctx, pkgctx.NewSystemSecurityContext(), highRiskBashPolicyID)
		if err == nil {
			if bodyStr, ok := obj[objects.FieldKeyBody].(string); ok {
				var dynamicTokens []string
				if err := json.Unmarshal([]byte(bodyStr), &dynamicTokens); err == nil && len(dynamicTokens) > 0 {
					highRiskTokens = dynamicTokens
				}
			}
		}
	}

	segments := splitShellSegments(lowerCmd)
	for _, seg := range segments {
		tokens := parseCommandTokens(seg)
		for i, token := range tokens {
			cleanToken := strings.Trim(token, "\"'")
			for _, hr := range highRiskTokens {
				if strings.Contains(hr, " ") {
					hrParts := strings.Fields(hr)
					if len(hrParts) == 2 && i+1 < len(tokens) {
						if cleanToken == hrParts[0] && strings.Trim(tokens[i+1], "\"'") == hrParts[1] {
							return true
						}
					}
					if strings.Contains(seg, hr) {
						return true
					}
				} else if cleanToken == hr {
					return true
				}
			}
		}
	}
	return false
}

// RegisterAgentExecutionTools registers the zqk_execute_bash tool for swarm execution
func RegisterAgentExecutionTools(server *Server) {
	// Expose via explicit brand prefix so it matches the config allowlist
	server.RegisterTool(
		GetToolName("execute_bash"),
		"Executes an allowlisted bash command deterministically in the Quantum Sandbox with a 1-minute timeout. Use this for build, test, and version-control commands (e.g. 'go test ./pkg/...', 'go build ./...', 'git status'). Interpreters, shells, make, and network fetchers are refused.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				objects.FieldKeyCommand: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The command to run (e.g. 'go test ./pkg/mcp/...', 'git branch', 'go build ./cmd/zqk')",
				},
				"dir": map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "Optional working directory",
				},
			},
			"required": []string{"command"},
		},
		nil, // Handler registered via handleToolCall
	)
	server.RegisterTool(
		GetToolName("read_file"),
		"Reads the contents of a file from the workspace.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				objects.FieldKeyPath: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The relative path to the file to read",
				},
			},
			"required": []string{"path"},
		},
		nil,
	)

	server.RegisterTool(
		GetToolName("write_file"),
		"Writes or overwrites a file in the workspace.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				objects.FieldKeyPath: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The relative path to the file to write",
				},
				objects.FieldKeyContent: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The content to write into the file",
				},
			},
			"required": []string{"path", "content"},
		},
		nil,
	)
	server.RegisterTool(
		GetToolName("read_code"),
		"Reads a source code file and returns its content along with any structural AST violations.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				objects.FieldKeyPath: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The relative path to the file to read",
				},
			},
			"required": []string{"path"},
		},
		nil,
	)

	server.RegisterTool(
		GetToolName("write_code"),
		"Writes source code to a file and automatically performs structural AST validation, returning immediate feedback on any architecture violations.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				objects.FieldKeyPath: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The relative path to the file to write",
				},
				objects.FieldKeyContent: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The content to write into the file",
				},
			},
			"required": []string{"path", "content"},
		},
		nil,
	)
}

// guardedKernelDirs are the kernel-owned trees that agents must mutate through the object API
// instead of direct file writes. Resolved from pkg/paths so a layout change moves both the guard
// and the storage that it protects.
var guardedKernelDirs = []string{
	paths.ProcessDir,
	paths.ProcessInternalDir,
	filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.ObjectDraftsDir)),
}

// readOnlyKernelInspectionExecutables is the fail-closed allowlist of executables permitted to
// inspect guarded kernel directories in bash (REQ-CEF-R2-SEC-SANDBOX-DENYLIST / CRIT-CEF-R2-SEC-SANDBOX-DENYLIST-A).
// Replacing the substring write denylist with an argv-structure allowlist prevents token bypasses.
var readOnlyKernelInspectionExecutables = []string{
	"cat", "head", "tail", "less", "wc", "grep", "rg",
	"ls", "find", "file", "stat", "diff", "sort", "uniq",
	"cut", "jq", "tree",
}

// readOnlyGitSubcommands are the git operations permitted when referencing guarded directories.
var readOnlyGitSubcommands = []string{
	"status", "log", "diff", "show", "rev-parse", "branch",
}

// targetsGuardedKernelDir reports whether input references a kernel-owned tree.
func targetsGuardedKernelDir(input string) bool {
	// A global 'git clean' or 'git stash' implicitly targets the entire repository (including the guarded CAS).
	// By returning true here, isGuardedKernelDirCommandPermitted will evaluate and block them since they are not read-only.
	lowerInput := strings.ToLower(input)
	if strings.Contains(lowerInput, "git clean") || strings.Contains(lowerInput, "git stash") {
		return true
	}

	normalized := strings.ReplaceAll(input, "\\", "/")
	cleaned := filepath.ToSlash(filepath.Clean(input))
	for strings.Contains(normalized, "//") {
		normalized = strings.ReplaceAll(normalized, "//", "/")
	}
	for _, dir := range guardedKernelDirs {
		if strings.Contains(normalized, dir) || strings.Contains(cleaned, dir) {
			return true
		}
	}
	for _, field := range strings.FieldsFunc(normalized, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '"' || r == '\'' || r == '>' || r == '<' || r == '|' || r == ';' || r == '&' || r == '='
	}) {
		cleaned := filepath.ToSlash(filepath.Clean(field))
		for _, dir := range guardedKernelDirs {
			if strings.Contains(cleaned, dir) || strings.HasPrefix(cleaned, dir) {
				return true
			}
		}
	}
	return false
}

// isPermittedKernelDirInspectionSegment checks whether a single shell segment is a safe read-only inspection.
func isPermittedKernelDirInspectionSegment(segment string) bool {
	if strings.Contains(segment, ">") {
		return false
	}

	envVars, tokens := parseCommandSegment(segment)
	return isPermittedKernelDirInspectionTokens(envVars, tokens)
}

func isPermittedKernelDirInspectionTokens(envVars, tokens []string) bool {
	if err := checkSandboxEnvAssignments(envVars); err != nil {
		return false
	}
	if len(tokens) == 0 {
		return true
	}

	executable := tokens[0]
	if strings.ContainsAny(executable, "/\\") {
		return false
	}
	if slices.Contains(readOnlyKernelInspectionExecutables, executable) {
		if executable == sandboxExeFind {
			if err := checkFindSandboxArgs(tokens); err != nil {
				return false
			}
		}
		if executable == sandboxExeRg {
			if err := checkRgSandboxArgs(tokens); err != nil {
				return false
			}
		}
		if executable == sandboxExeSort {
			if err := checkSortSandboxArgs(tokens); err != nil {
				return false
			}
		}
		return true
	}

	if executable == sandboxExeGit {
		hasReadOnlyCmd := false
		for _, arg := range tokens[1:] {
			lowerArg := strings.ToLower(arg)
			if strings.HasPrefix(lowerArg, "--output") || lowerArg == "-o" ||
				lowerArg == "-c" || strings.HasPrefix(lowerArg, "-c=") ||
				lowerArg == "--config-env" || strings.HasPrefix(lowerArg, "--config-env=") ||
				lowerArg == "--exec-path" || strings.HasPrefix(lowerArg, "--exec-path=") ||
				lowerArg == "--upload-pack" || strings.HasPrefix(lowerArg, "--upload-pack=") ||
				lowerArg == "--receive-pack" || strings.HasPrefix(lowerArg, "--receive-pack=") ||
				lowerArg == "--ext-diff" {
				return false
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if !hasReadOnlyCmd {
				subcmd := lowerArg
				if slices.Contains(readOnlyGitSubcommands, subcmd) {
					hasReadOnlyCmd = true
				} else {
					return false // not a read-only subcommand
				}
			}
		}
		return hasReadOnlyCmd || len(tokens) == 1 // git by itself is harmless
	}

	return false
}

// isGuardedKernelDirCommandPermitted verifies that every segment of a compound command is a
// permitted read-only inspection and contains no redirection, command substitution, or mutating operations.
func isGuardedKernelDirCommandPermitted(command string) bool {
	if strings.Contains(command, ">") || strings.Contains(command, "$(") || strings.Contains(command, "`") {
		return false
	}

	segments, err := parseSandboxCommand(command, true)
	if err != nil {
		return false
	}
	for _, seg := range segments {
		if !isPermittedKernelDirInspectionTokens(seg.envVars, seg.tokens) {
			return false
		}
	}
	return true
}

func checkAgentShellGuard(input string, isBash bool) error {
	if !targetsGuardedKernelDir(input) {
		return nil
	}
	if isBash && isGuardedKernelDirCommandPermitted(input) {
		return nil
	}
	return fmt.Errorf("access denied: direct writes to %s are forbidden; use the object API",
		strings.Join(guardedKernelDirs, " and "))
}

// readGuardedWorkspaceFile is the shared read path for the sandbox read_file / read_code
// tools: resolve the path within the sandbox root, evaluate symlinks, and read securely.
func (s *Server) readGuardedWorkspaceFile(path string) ([]byte, error) {
	return readGuardedWorkspaceFileWithRoot(s.fileSandboxRoot(), path)
}

func readGuardedWorkspaceFile(path string) ([]byte, error) {
	return readGuardedWorkspaceFileWithRoot(".", path)
}

func readGuardedWorkspaceFileWithRoot(root, path string) ([]byte, error) {
	if err := checkMCPSensitiveCredentialReadDenylist(path); err != nil {
		return nil, err
	}

	resolvedPath, err := resolveSandboxPath(root, path)
	if err != nil {
		return nil, err
	}

	absRoot, evalRoot, err := resolveSandboxRoots(root)
	if err != nil {
		return nil, err
	}

	if resolvedPath == absRoot {
		return nil, fmt.Errorf("access denied: cannot read project root %q as a file", path)
	}

	if rel, err := filepath.Rel(absRoot, resolvedPath); err == nil {
		if err := checkMCPSensitiveCredentialReadDenylist(rel); err != nil {
			return nil, err
		}
	}

	finalTarget, err := resolveTargetPathWithSymlinks(resolvedPath)
	if err != nil {
		return nil, err
	}
	if finalTarget == evalRoot {
		return nil, fmt.Errorf("access denied: cannot read project root %q as a file", path)
	}
	if !paths.UnderProjectRoot(evalRoot, finalTarget) {
		return nil, fmt.Errorf("access denied: file symlink traversal outside project root")
	}
	if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, finalTarget); err != nil {
		return nil, err
	}

	evalPath, evalErr := filepath.EvalSymlinks(resolvedPath)
	if evalErr == nil {
		if !paths.UnderProjectRoot(evalRoot, evalPath) {
			return nil, fmt.Errorf("access denied: file symlink traversal outside project root")
		}
		if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, evalPath); err != nil {
			return nil, err
		}
	} else if !fileutil.IsNotExist(evalErr) {
		return nil, fmt.Errorf("failed to evaluate symlinks for file %q: %w", resolvedPath, evalErr)
	}

	return fileutil.ReadFile(resolvedPath)
}

// writeGuardedWorkspaceFile is the shared write path for the sandbox write_file / write_code
// tools: kernel-guard the destination, create the parent dir, then write with secure permissions.
func (s *Server) writeGuardedWorkspaceFile(path, content string) error {
	return writeGuardedWorkspaceFileWithRoot(s.fileSandboxRoot(), path, content)
}

func writeGuardedWorkspaceFile(path, content string) error {
	return writeGuardedWorkspaceFileWithRoot(".", path, content)
}

func writeGuardedWorkspaceFileWithRoot(projectRoot, path, content string) error {
	if path == "" {
		return fmt.Errorf("path is required")
	}

	if projectRoot == "" {
		projectRoot = "."
	}

	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return fmt.Errorf("failed to resolve project root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)
	// Resolve and ensure path stays within project root (no path traversal outside root)
	resolvedPath, err := resolvePathUnderAbsRoot(absRoot, path, "project root")
	if err != nil {
		return err
	}

	if resolvedPath == absRoot {
		return fmt.Errorf("access denied: cannot overwrite project root %q as a file", path)
	}

	// Verify against kernel guard and MCP write denylist using relative path from projectRoot
	if rel, err := filepath.Rel(absRoot, resolvedPath); err == nil {
		if err := checkAgentShellGuard(rel, false); err != nil {
			return err
		}
		if err := checkMCPWritePathDenylist(rel); err != nil {
			return err
		}
	}

	// Also check raw input path
	if err := checkAgentShellGuard(path, false); err != nil {
		return err
	}
	if err := checkMCPWritePathDenylist(path); err != nil {
		return err
	}

	// CRIT-CEF-R2-SEC-PATH-TRAVERSAL (issues #1842, #1843): Resolve parent directory
	// and final target BEFORE EnsureDir so dangling directory/file symlinks cannot create
	// directories or files outside evalRoot, and re-verify guarded/denied paths on the real target.
	evalRoot, finalTarget, err := resolveAndVerifySymlinkedTarget(absRoot, resolvedPath)
	if err != nil {
		return err
	}
	if finalTarget == evalRoot {
		return fmt.Errorf("access denied: cannot overwrite project root %q as a file", path)
	}

	if evalRel, relErr := filepath.Rel(evalRoot, finalTarget); relErr == nil {
		if err := checkAgentShellGuard(evalRel, false); err != nil {
			return err
		}
		if err := checkMCPWritePathDenylist(evalRel); err != nil {
			return err
		}
	}

	if err := fileutil.EnsureDir(filepath.Dir(finalTarget)); err != nil {
		return err
	}

	return fileutil.WriteSecureFile(finalTarget, []byte(content))

}

// requireSandboxPathAndContent reads the required path and content arguments from a tool call.
func requireSandboxPathAndContent(args map[string]any) (path string, content string, err error) {
	path, ok := args[objects.FieldKeyPath].(string)
	if !ok || path == "" {
		return "", "", fmt.Errorf("path is required")
	}
	content, ok = args[objects.FieldKeyContent].(string)
	if !ok {
		return "", "", fmt.Errorf("content is required")
	}
	return path, content, nil
}

func (s *Server) readSandboxFileFromArgs(args map[string]any) (string, string, error) {
	path, ok := args[objects.FieldKeyPath].(string)
	if !ok || path == "" {
		return "", "", fmt.Errorf("path is required")
	}
	content, err := s.readGuardedWorkspaceFile(path)
	if err != nil {
		return "", "", err
	}
	return path, string(content), nil
}

func (s *Server) writeSandboxFileFromArgs(args map[string]any) (string, error) {
	path, content, err := requireSandboxPathAndContent(args)
	if err != nil {
		return "", err
	}
	if err := s.writeGuardedWorkspaceFile(path, content); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Server) handleAgentReadFileTool(_ context.Context, args map[string]any) (any, error) {
	_, content, err := s.readSandboxFileFromArgs(args)
	if err != nil {
		return nil, err
	}
	return content, nil
}

func (s *Server) handleAgentWriteFileTool(_ context.Context, args map[string]any) (any, error) {
	path, err := s.writeSandboxFileFromArgs(args)
	if err != nil {
		return nil, err
	}
	return fmt.Sprintf("Successfully wrote to %s", path), nil
}

func (s *Server) handleAgentReadCodeTool(_ context.Context, args map[string]any) (any, error) {
	path, result, err := s.readSandboxFileFromArgs(args)
	if err != nil {
		return nil, err
	}

	if strings.HasSuffix(path, ".go") {
		targetPath, resolveErr := resolveSandboxPath(s.fileSandboxRoot(), path)
		if resolveErr == nil {
			auditor := qa.NewASTAuditor()
			violations, auditErr := auditor.AuditFile(targetPath)
			if auditErr != nil {
				logging.LogSwallowedError(auditErr)
			}
			if len(violations) > 0 {
				result += "\n\n--- AST AUDIT VIOLATIONS ---\n"
				for _, v := range violations {
					result += fmt.Sprintf("- [%s] %s (Line %d)\n", v.Severity, v.Message, v.Pos.Line)
				}
				result += "Please fix these violations to comply with ZQK architecture standards.\n"
			}
		}
	}

	return result, nil
}

func formatWriteCodeASTAudit(targetFile string) string {
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile(targetFile)
	if err != nil {
		return fmt.Sprintf("Warning: Failed to parse Go code for AST audit: %v\n", err)
	}
	if len(violations) == 0 {
		return "AST Audit Passed: Code is structurally compliant with ZQK standards.\n"
	}
	var b strings.Builder
	b.WriteString("\n--- CRITICAL AST AUDIT VIOLATIONS DETECTED ---\n")
	for _, v := range violations {
		fmt.Fprintf(&b, "- [%s] %s (Line %d)\n", v.Severity, v.Message, v.Pos.Line)
	}
	b.WriteString("You MUST fix these architectural violations immediately.\n")
	return b.String()
}

func (s *Server) handleAgentWriteCodeTool(_ context.Context, args map[string]any) (any, error) {
	path, err := s.writeSandboxFileFromArgs(args)
	if err != nil {
		return nil, err
	}

	result := fmt.Sprintf("Successfully wrote to %s\n", path)
	if strings.HasSuffix(path, ".go") {
		if targetFile, resolveErr := resolveSandboxPath(s.fileSandboxRoot(), path); resolveErr == nil {
			result += formatWriteCodeASTAudit(targetFile)
		}
	}
	return result, nil
}

func resolveSandboxBashWorkDir(sandboxRoot string, args map[string]any) (dir, fallbackMsg string, err error) {
	rawDir := objects.GetString(args, "dir")
	if rawDir == "" {
		return "", "", nil
	}
	if err := checkMCPSensitiveCredentialReadDenylist(rawDir); err != nil {
		return "", "", err
	}
	resolvedDir, err := resolveSandboxPath(sandboxRoot, rawDir)
	if err != nil {
		return "", "", fmt.Errorf("access denied: path %q escapes project root", rawDir)
	}
	absRoot, evalRoot, rootErr := resolveSandboxRoots(sandboxRoot)
	if rootErr != nil {
		return "", "", rootErr
	}
	if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, resolvedDir); err != nil {
		return "", "", err
	}
	if _, statErr := fileutil.Stat(resolvedDir); statErr == nil {
		return resolvedDir, "", nil
	}
	return "", fmt.Sprintf("Warning: specified working directory %q does not exist; falling back to current directory.\n", rawDir), nil
}

func stageHighRiskBashCommand(projectRoot, command string) (string, error) {
	wal, err := tde.NewStagingWAL(projectRoot)
	if err != nil {
		return "", fmt.Errorf("failed to open TDE WAL: %w", err)
	}
	defer wal.Close()

	env := tde.Envelope{
		ID:         fmt.Sprintf("TDE-BASH-%d", time.Now().UnixNano()),
		Kind:       "os_command",
		TargetID:   "local_os",
		Operation:  "bash_command",
		PayloadB64: base64.StdEncoding.EncodeToString([]byte(command)),
		ExecuteAt:  time.Now().UTC(),
	}
	if err := wal.Stage(env); err != nil {
		return "", fmt.Errorf("failed to stage TDE envelope: %w", err)
	}
	return fmt.Sprintf("HIGH-RISK COMMAND BLOCKED. Staged to Autonomy Inbox for Time-Delayed Execution.\nEnvelope ID: %s\nCommand: %s", env.ID, command), nil
}

func formatBashExecutionResult(execCtx context.Context, stdout, stderr string, runErr error) string {
	out := []string{"Bash Execution Result:"}
	if runErr != nil {
		if execCtx.Err() == context.DeadlineExceeded {
			out = append(out, "Error: Command timed out after 1 minute (kernel safety policy limit reached)")
		} else {
			out = append(out, fmt.Sprintf("Error: %v", runErr))
		}
	}
	if stdout != "" {
		out = append(out, "Stdout:", stdout)
	}
	if stderr != "" {
		out = append(out, "Stderr:", stderr)
	}
	return strings.Join(out, "\n")
}

func (s *Server) handleAgentExecuteBashTool(ctx context.Context, args map[string]any) (any, error) {
	command, ok := args[objects.FieldKeyCommand].(string)
	if !ok || command == "" {
		return nil, fmt.Errorf("command is required")
	}

	if err := checkAgentShellGuard(command, true); err != nil {
		return nil, err
	}

	segments, err := parseAndValidateSandboxAllowlist(command)
	if err != nil {
		return nil, err
	}

	sandboxRoot := s.fileSandboxRoot()
	dir, fallbackMsg, err := resolveSandboxBashWorkDir(sandboxRoot, args)
	if err != nil {
		return nil, err
	}

	if err := checkSandboxCommandPaths(command, sandboxRoot, dir); err != nil {
		return nil, err
	}

	if s.isHighRiskBashCommand(ctx, command) {
		return stageHighRiskBashCommand(s.GetProjectRoot(), command)
	}

	// Enforce kernel policy: wrap execution in a 1-minute timeout to prevent hangs
	execCtx, cancel := context.WithTimeout(ctx, 1*time.Minute)
	defer cancel()

	workDir := dir
	if workDir == "" && sandboxRoot != "" && sandboxRoot != "." {
		workDir = sandboxRoot
	}

	var stdout, stderr bytes.Buffer
	if fallbackMsg != "" {
		stderr.WriteString(fallbackMsg)
	}

	runErr := executeSandboxSegments(execCtx, segments, sandboxedBashEnv(os.Environ()), workDir, &stdout, &stderr)
	return formatBashExecutionResult(execCtx, stdout.String(), stderr.String(), runErr), nil
}

// executeSandboxSegments runs validated command segments directly via execwrap.CommandContext
// without invoking a shell, eliminating bash -c parser differentials, globbing, and expansions.
func executeSandboxSegments(
	ctx context.Context,
	segments []sandboxCommandSegment,
	baseEnv []string,
	workDir string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	shouldRun := true
	var lastErr error

	for i := 0; i < len(segments); {
		j := i
		for j < len(segments)-1 && segments[j].nextOp == opPipe {
			j++
		}
		pipeline := segments[i : j+1]
		afterOp := segments[j].nextOp
		i = j + 1

		if shouldRun {
			lastErr = runSandboxPipeline(ctx, pipeline, baseEnv, workDir, stdout, stderr)
		}

		switch afterOp {
		case opAnd:
			shouldRun = lastErr == nil
		case opOr:
			shouldRun = lastErr != nil
		default:
			shouldRun = true
		}
	}

	return lastErr
}

func closeSandboxPipeFile(f **os.File) {
	if *f == nil {
		return
	}
	if err := (*f).Close(); err != nil {
		logging.LogSwallowedError(err)
	}
	*f = nil
}

func closeAllSandboxPipes(readEnds, writeEnds []*os.File) {
	for idx := range readEnds {
		closeSandboxPipeFile(&readEnds[idx])
		closeSandboxPipeFile(&writeEnds[idx])
	}
}

func buildSandboxSegmentCmd(
	ctx context.Context,
	seg sandboxCommandSegment,
	baseEnv []string,
	workDir string,
) *exec.Cmd {
	cmd := execwrap.CommandContext(ctx, seg.tokens[0], seg.tokens[1:]...)
	cmd.Env = append(slices.Clone(baseEnv), seg.envVars...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	return cmd
}

func terminateStartedSandboxCmds(started []*exec.Cmd) {
	for _, startedCmd := range started {
		if startedCmd.Process != nil {
			if err := startedCmd.Process.Kill(); err != nil {
				logging.LogSwallowedError(err)
			}
		}
		if err := startedCmd.Wait(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func prepareSandboxPipelineCmds(
	ctx context.Context,
	pipeline []sandboxCommandSegment,
	baseEnv []string,
	workDir string,
	stdout io.Writer,
) (cmds []*exec.Cmd, stageErrs []bytes.Buffer, readEnds, writeEnds []*os.File, err error) {
	cmds = make([]*exec.Cmd, 0, len(pipeline))
	stageErrs = make([]bytes.Buffer, len(pipeline))
	readEnds = make([]*os.File, len(pipeline))
	writeEnds = make([]*os.File, len(pipeline))

	for idx, seg := range pipeline {
		if len(seg.tokens) == 0 {
			closeAllSandboxPipes(readEnds, writeEnds)
			return nil, nil, nil, nil, fmt.Errorf("%s: empty command in pipeline", sandboxDenyPrefix)
		}
		cmd := buildSandboxSegmentCmd(ctx, seg, baseEnv, workDir)
		cmd.Stderr = &stageErrs[idx]

		if idx > 0 {
			cmd.Stdin = readEnds[idx]
		}
		if idx < len(pipeline)-1 {
			r, w, pipeErr := os.Pipe()
			if pipeErr != nil {
				closeAllSandboxPipes(readEnds, writeEnds)
				return nil, nil, nil, nil, fmt.Errorf("failed to create pipeline pipe: %w", pipeErr)
			}
			writeEnds[idx] = w
			readEnds[idx+1] = r
			cmd.Stdout = w
		} else {
			cmd.Stdout = stdout
		}
		cmds = append(cmds, cmd)
	}
	return cmds, stageErrs, readEnds, writeEnds, nil
}

func runSandboxPipeline(
	ctx context.Context,
	pipeline []sandboxCommandSegment,
	baseEnv []string,
	workDir string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	if len(pipeline) == 0 {
		return nil
	}
	if len(pipeline) == 1 {
		seg := pipeline[0]
		if len(seg.tokens) == 0 {
			return nil
		}
		cmd := buildSandboxSegmentCmd(ctx, seg, baseEnv, workDir)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		return cmd.Run()
	}

	cmds, stageErrs, readEnds, writeEnds, err := prepareSandboxPipelineCmds(ctx, pipeline, baseEnv, workDir, stdout)
	if err != nil {
		return err
	}

	started := make([]*exec.Cmd, 0, len(cmds))
	for idx, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			closeAllSandboxPipes(readEnds, writeEnds)
			terminateStartedSandboxCmds(started)
			return err
		}
		started = append(started, cmd)
		closeSandboxPipeFile(&writeEnds[idx])
		closeSandboxPipeFile(&readEnds[idx])
	}

	var lastErr error
	for _, cmd := range started {
		if err := cmd.Wait(); err != nil {
			lastErr = err
		}
	}
	for idx := range started {
		if stageErrs[idx].Len() > 0 && stderr != nil {
			if _, writeErr := stderr.Write(stageErrs[idx].Bytes()); writeErr != nil {
				logging.LogSwallowedError(writeErr)
			}
		}
	}
	return lastErr
}
