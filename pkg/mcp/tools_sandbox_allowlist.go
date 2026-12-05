package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
)

// sandboxDenyPrefix marks allowlist rejections. It deliberately avoids the "access denied"
// wording used by the kernel-path guard so callers can tell the two refusals apart.
const (
	sandboxDenyPrefix = "ALLOWLIST DENY"

	sandboxExeFind = "find"
	sandboxExeGo   = "go"
	sandboxExeGit  = "git"

	gitSubcmdConfig   = "config"
	gitFlagConfig     = "-c"
	gitFlagConfigEnv  = "--config-env"
	gitFlagExecPath   = "--exec-path"
	gitFlagChangeDir  = "-C"
	gitFlagGitDir     = "--git-dir"
	gitFlagWorkTree   = "--work-tree"
	gitFlagNamespace  = "--namespace"
	gitFlagSuperPfx   = "--super-prefix"
	gitEnvPrefix      = "GIT_"
	ldPreloadEnv      = "LD_PRELOAD"
	dyldInsertEnv     = "DYLD_INSERT_LIBRARIES"
	sandboxEnvNoSys   = "GIT_CONFIG_NOSYSTEM=1"
	sandboxEnvGlobal  = "GIT_CONFIG_GLOBAL="
	sandboxEnvSystem  = "GIT_CONFIG_SYSTEM="
	pathParentSegment = ".."
	homeTildePrefix   = "~"
	homeTildeSlash    = "~/"
)

// sandboxAllowedExecutableList is the fail-closed execution allowlist for the agent sandbox
// (REQ-CEF-SEC-003 / CRIT-CEF-SEC-003A). Stored as a slice (not a map literal) so FieldKey
// AST gates do not treat executable names like "date" as ontology field keys.
// CEF evidence showed that high-risk token matching alone is bypassable through interpreters,
// encoders, and shell re-entry, so anything absent from this set is refused. Shells,
// interpreters, and network fetchers are intentionally missing.
var sandboxAllowedExecutableList = []string{
	// Read-only inspection of the workspace.
	"cat", "head", "tail", "less", "wc", "grep", "rg",
	"ls", "find", "file", "stat", "diff", "sort", "uniq",
	"cut", "jq", "tree",
	// Trivial output and path helpers used by task scaffolding.
	"echo", "printf", "true", "false", "pwd", "date",
	"basename", "dirname", "realpath",
	// Build, test, and version-control tooling. Destructive git verbs stay gated by the
	// high-risk staging path in isHighRiskBashCommand.
	"go", "gofmt", "make", "git", "golangci-lint",
}

// shellSubstitutionPatterns hide a second command inside an otherwise allowed one, which would
// let the allowlist inspect only the wrapper. They are refused wherever they appear.
var shellSubstitutionPatterns = []string{"$(", "`", "<(", ">("}

// shellSegmentOperators separate the individual commands a shell would run from one string.
const shellSegmentOperators = "|&;\n"

var envAssignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// checkSandboxAllowlist reports whether every command in a bash string is permitted. Compound
// commands are decomposed so that a permitted head (echo, cat) cannot smuggle a denied tail.
func checkSandboxAllowlist(command string) error {
	for _, pattern := range shellSubstitutionPatterns {
		if strings.Contains(command, pattern) {
			return fmt.Errorf("%s: command substitution %q is not permitted in the agent sandbox", sandboxDenyPrefix, pattern)
		}
	}

	if redirOp, found := findUnquotedRedirection(command); found {
		return fmt.Errorf("%s: shell redirection %q is not permitted in the agent sandbox", sandboxDenyPrefix, redirOp)
	}

	for _, segment := range splitShellSegments(command) {
		envVars, tokens := parseCommandSegment(segment)
		if err := checkSandboxEnvAssignments(envVars); err != nil {
			return err
		}
		if len(tokens) == 0 {
			continue
		}
		executable := tokens[0]
		baseExe := filepath.Base(executable)
		if !slices.Contains(sandboxAllowedExecutableList, baseExe) {
			return fmt.Errorf("%s: %q is not in the agent sandbox allowlist; use a dedicated %s MCP tool instead",
				sandboxDenyPrefix, executable, brand.ExecutableName())
		}

		// Prevent sandbox escapes via allowlisted tools that can spawn arbitrary processes
		switch baseExe {
		case sandboxExeFind:
			for _, tok := range tokens[1:] {
				if tok == "-exec" || tok == "-execdir" || tok == "-ok" || tok == "-okdir" {
					return fmt.Errorf("%s: find with %q execution flag is not permitted in the agent sandbox", sandboxDenyPrefix, tok)
				}
			}
		case sandboxExeGo:
			if len(tokens) > 1 && tokens[1] == "run" {
				return fmt.Errorf("%s: 'go run' is not permitted in the agent sandbox; use 'go test' or 'go build' instead", sandboxDenyPrefix)
			}
		case sandboxExeGit:
			if err := checkGitSandboxArgs(tokens); err != nil {
				return err
			}
		}
	}

	return nil
}

// sandboxedBashEnv returns a copy of baseEnv with git global/system configuration disabled
// as defense-in-depth against user-global aliases, hooks, or sshCommand execution.
func sandboxedBashEnv(baseEnv []string) []string {
	out := make([]string, 0, len(baseEnv)+3)
	for _, entry := range baseEnv {
		if strings.HasPrefix(entry, sandboxEnvGlobal) ||
			strings.HasPrefix(entry, sandboxEnvSystem) ||
			strings.HasPrefix(entry, "GIT_CONFIG_NOSYSTEM=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out,
		sandboxEnvGlobal+os.DevNull,
		sandboxEnvSystem+os.DevNull,
		sandboxEnvNoSys,
	)
	return out
}

// findUnquotedRedirection scans a bash command for unquoted shell redirection operators
// (>, >>, >|, <, <<, <<<, <>, >&, <&, &>, &>>, 1>, 2>, 2>&1, etc.) while ignoring operators
// inside single or double quotes or escaped with a backslash.
func findUnquotedRedirection(command string) (string, bool) {
	runes := []rune(command)
	var quote rune
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			}
		case quote == '"':
			if r == '\\' && i+1 < len(runes) {
				i++
				continue
			}
			if r == '"' {
				quote = 0
			}
		case r == '\\':
			if i+1 < len(runes) {
				i++
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '>' || r == '<':
			return extractRedirectionOp(runes, i), true
		}
	}
	return "", false
}

func extractRedirectionOp(runes []rune, idx int) string {
	start := idx
	if start > 0 && (runes[start-1] == '&' || (runes[start-1] >= '0' && runes[start-1] <= '9')) {
		if start-1 == 0 || isShellDelimiterRune(runes[start-2]) {
			start--
		}
	}
	end := idx + 1
	for end < len(runes) && (runes[end] == '>' || runes[end] == '<' || runes[end] == '|' || runes[end] == '&') {
		end++
	}
	if end > idx+1 && runes[end-1] == '&' {
		for end < len(runes) && runes[end] >= '0' && runes[end] <= '9' {
			end++
		}
	}
	return string(runes[start:end])
}

func isShellDelimiterRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ';' || r == '|' || r == '&'
}

// checkSandboxEnvAssignments rejects leading environment variable overrides that could
// re-enable git config/aliases/hooks or inject dynamic libraries.
func checkSandboxEnvAssignments(envVars []string) error {
	for _, assignment := range envVars {
		name, _, _ := strings.Cut(assignment, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, gitEnvPrefix) || upper == ldPreloadEnv || upper == dyldInsertEnv {
			return fmt.Errorf("%s: environment override %q is not permitted in the agent sandbox", sandboxDenyPrefix, name)
		}
	}
	return nil
}

// checkGitSandboxArgs rejects git invocations that inject config overrides, spawn external
// helpers via --exec-path, or mutate/read git configuration via 'git config'.
func checkGitSandboxArgs(tokens []string) error {
	for i := 1; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" {
			break
		}
		if !strings.HasPrefix(tok, "-") {
			if strings.EqualFold(tok, gitSubcmdConfig) {
				return fmt.Errorf("%s: 'git config' is not permitted in the agent sandbox", sandboxDenyPrefix)
			}
			return nil
		}
		switch {
		case tok == gitFlagConfig || (strings.HasPrefix(tok, gitFlagConfig) && !strings.HasPrefix(tok, "--")):
			return fmt.Errorf("%s: 'git -c' config override is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagConfigEnv || strings.HasPrefix(tok, gitFlagConfigEnv+"="):
			return fmt.Errorf("%s: 'git --config-env' is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagExecPath || strings.HasPrefix(tok, gitFlagExecPath+"="):
			return fmt.Errorf("%s: 'git --exec-path' is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagChangeDir || tok == gitFlagGitDir || tok == gitFlagWorkTree || tok == gitFlagNamespace || tok == gitFlagSuperPfx:
			i++
		}
	}
	return nil
}

// checkSandboxCommandPaths verifies that every path-like argument across all segments of a
// bash command resolves inside projectRoot (matching zqk_grep's project boundary).
func checkSandboxCommandPaths(command, projectRoot, workDir string) error {
	absRoot, evalRoot, err := resolveSandboxRoots(projectRoot)
	if err != nil {
		return err
	}
	effectiveWorkDir := absRoot
	if workDir != "" {
		resolvedDir, err := validateSandboxPathArg(workDir, absRoot, evalRoot, absRoot)
		if err != nil {
			return err
		}
		effectiveWorkDir = resolvedDir
	}

	for _, segment := range splitShellSegments(command) {
		tokens := parseCommandTokens(segment)
		if len(tokens) <= 1 {
			continue
		}
		baseExe := filepath.Base(tokens[0])
		for _, tok := range tokens[1:] {
			if err := checkSandboxTokenPath(baseExe, tok, absRoot, evalRoot, effectiveWorkDir); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveSandboxRoots(projectRoot string) (absRoot string, evalRoot string, err error) {
	if projectRoot == "" || projectRoot == "." {
		projectRoot = "."
	}
	absRoot, err = filepath.Abs(projectRoot)
	if err != nil {
		return "", "", fmt.Errorf("failed to resolve project root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)
	evalRoot = absRoot
	if ev, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		evalRoot = ev
	}
	return absRoot, evalRoot, nil
}

func checkSandboxTokenPath(baseExe, tok, absRoot, evalRoot, workDir string) error {
	if tok == "" || tok == "-" {
		return nil
	}
	if strings.HasPrefix(tok, "-") {
		// Handle flag=value forms (e.g. --file=/etc/passwd, --git-dir=../../repo).
		if idx := strings.IndexByte(tok, '='); idx > 0 && idx+1 < len(tok) {
			val := tok[idx+1:]
			return checkCandidatePathArg(val, tok, absRoot, evalRoot, workDir, false)
		}
		// Handle attached git -C<path>.
		if baseExe == sandboxExeGit && strings.HasPrefix(tok, gitFlagChangeDir) && len(tok) > len(gitFlagChangeDir) {
			val := tok[len(gitFlagChangeDir):]
			_, err := validateSandboxPathArg(val, absRoot, evalRoot, workDir)
			return err
		}
		// Handle attached short-flag path forms like -f/etc/passwd or -o../out.
		if len(tok) > 2 && !strings.HasPrefix(tok, "--") {
			rest := tok[2:]
			if isExplicitPathLike(rest) {
				_, err := validateSandboxPathArg(rest, absRoot, evalRoot, workDir)
				return err
			}
		}
		return nil
	}
	return checkCandidatePathArg(tok, tok, absRoot, evalRoot, workDir, true)
}

func checkCandidatePathArg(candidate, rawDisplay, absRoot, evalRoot, workDir string, checkExistingSymlink bool) error {
	if isExplicitPathLike(candidate) {
		if _, err := validateSandboxPathArg(candidate, absRoot, evalRoot, workDir); err != nil {
			return err
		}
		return nil
	}
	if !checkExistingSymlink {
		return nil
	}
	// Even without leading '/' or '..' segments, reject existing symlinks that escape projectRoot.
	joined := filepath.Clean(filepath.Join(workDir, candidate))
	if ev, err := filepath.EvalSymlinks(joined); err == nil {
		if !paths.UnderProjectRoot(evalRoot, ev) {
			return fmt.Errorf("access denied: path %q escapes project root", rawDisplay)
		}
	} else if strings.Contains(candidate, "/") {
		if evDir, dirErr := filepath.EvalSymlinks(filepath.Dir(joined)); dirErr == nil {
			if !paths.UnderProjectRoot(evalRoot, evDir) {
				return fmt.Errorf("access denied: path %q escapes project root", rawDisplay)
			}
		}
	}
	return nil
}

func isExplicitPathLike(arg string) bool {
	if arg == "" {
		return false
	}
	if strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, homeTildePrefix) {
		return true
	}
	return hasParentDirComponent(arg)
}

func hasParentDirComponent(arg string) bool {
	normalized := strings.ReplaceAll(arg, "\\", "/")
	for _, part := range strings.Split(normalized, "/") {
		if part == pathParentSegment {
			return true
		}
	}
	return false
}

func validateSandboxPathArg(rawArg, absRoot, evalRoot, workDir string) (string, error) {
	candidate := rawArg
	if strings.HasPrefix(candidate, homeTildePrefix) {
		if candidate == homeTildePrefix || strings.HasPrefix(candidate, homeTildeSlash) {
			homeDir, err := os.UserHomeDir()
			if err != nil || homeDir == "" {
				return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
			}
			if candidate == homeTildePrefix {
				candidate = homeDir
			} else {
				candidate = filepath.Join(homeDir, candidate[len(homeTildeSlash):])
			}
		} else {
			return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
		}
	}

	var resolved string
	if filepath.IsAbs(candidate) {
		resolved = filepath.Clean(candidate)
	} else {
		resolved = filepath.Clean(filepath.Join(workDir, candidate))
	}

	if !paths.UnderProjectRoot(absRoot, resolved) && !paths.UnderProjectRoot(evalRoot, resolved) {
		return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
	}

	if ev, err := filepath.EvalSymlinks(resolved); err == nil {
		if !paths.UnderProjectRoot(evalRoot, ev) {
			return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
		}
		return ev, nil
	}
	if evDir, err := filepath.EvalSymlinks(filepath.Dir(resolved)); err == nil {
		if !paths.UnderProjectRoot(evalRoot, evDir) {
			return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
		}
	}
	return resolved, nil
}

// splitShellSegments splits a command on shell control operators, honoring quotes so that an
// operator inside a string literal (grep 'a|b') does not produce a phantom segment.
func splitShellSegments(command string) []string {
	var (
		segments []string
		current  strings.Builder
		quote    rune
	)

	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			current.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			current.WriteRune(r)
		case r == '&':
			// Redirection tokens like 2>&1, >&, &>, &>> are file descriptor redirection, not command segment operators.
			if (i > 0 && runes[i-1] == '>') || (i+1 < len(runes) && runes[i+1] == '>') {
				current.WriteRune(r)
			} else {
				segments = append(segments, current.String())
				current.Reset()
			}
		case strings.ContainsRune(shellSegmentOperators, r):
			segments = append(segments, current.String())
			current.Reset()
		default:
			current.WriteRune(r)
		}
	}

	return append(segments, current.String())
}

// parseCommandTokens splits a command segment into tokens, honoring quotes and whitespace.
func parseCommandTokens(segment string) []string {
	_, tokens := parseCommandSegment(segment)
	return tokens
}

// parseCommandSegment splits a command segment into leading env assignments and command tokens,
// honoring quotes and whitespace.
func parseCommandSegment(segment string) (envVars []string, filtered []string) {
	var tokens []string
	var current strings.Builder
	var quote rune

	for _, r := range segment {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if current.Len() > 0 {
				tokens = append(tokens, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		tokens = append(tokens, current.String())
	}

	// Separate leading env assignments (e.g. GOFLAGS=-mod=mod) from command tokens.
	skippingEnv := true
	for _, tok := range tokens {
		if skippingEnv && envAssignmentPattern.MatchString(tok) {
			envVars = append(envVars, tok)
			continue
		}
		skippingEnv = false
		filtered = append(filtered, tok)
	}

	return envVars, filtered
}

// extractBaseExecutable returns the executable a shell would run for one command segment,
// skipping leading environment assignments so "GOFLAGS=-mod=mod go test" resolves to "go".
func extractBaseExecutable(command string) string {
	tokens := parseCommandTokens(command)
	if len(tokens) > 0 {
		return tokens[0]
	}
	return ""
}
