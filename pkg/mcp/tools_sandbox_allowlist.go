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
	sandboxExeRg   = "rg"
	sandboxExeSort = "sort"

	gitSubcmdConfig   = "config"
	gitFlagConfig     = "-c"
	gitFlagConfigEnv  = "--config-env"
	gitFlagExecPath   = "--exec-path"
	gitFlagUploadPack = "--upload-pack"
	gitFlagRecvPack   = "--receive-pack"
	gitFlagExtDiff    = "--ext-diff"
	gitFlagChangeDir  = "-C"
	gitFlagGitDir     = "--git-dir"
	gitFlagWorkTree   = "--work-tree"
	gitFlagNamespace  = "--namespace"
	gitFlagSuperPfx   = "--super-prefix"
	gitEnvPrefix      = "GIT_"
	ldEnvPrefix       = "LD_"
	dyldEnvPrefix     = "DYLD_"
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
// interpreters, build runners like make, and network fetchers are intentionally missing.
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
	"go", "gofmt", "git", "golangci-lint",
}

// sandboxAllowedEnvVars is the fail-closed allowlist of benign environment variable
// overrides permitted in inline command prefixes. Anything outside this set
// (e.g. BASH_ENV, ENV, PATH, CDPATH, IFS, CC, CXX, MAKEFLAGS, GOFLAGS, GOROOT,
// GOPATH, HOME, SHELL, RIPGREP_CONFIG_PATH, GIT_*, LD_*, DYLD_*, ZQK_*) is denied.
var sandboxAllowedEnvVars = []string{
	"GOOS",
	"GOARCH",
	"CGO_ENABLED",
	"NO_COLOR",
	"TZ",
	"LANG",
	"LC_ALL",
	"GO111MODULE",
}

// shellSubstitutionPatterns hide a second command inside an otherwise allowed one, which would
// let the allowlist inspect only the wrapper. They are refused wherever they appear.
var shellSubstitutionPatterns = []string{"$(", "`", "<(", ">("}

var envAssignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

type sandboxSegmentOp string

const (
	opNone sandboxSegmentOp = ""
	opPipe sandboxSegmentOp = "|"
	opAnd  sandboxSegmentOp = "&&"
	opOr   sandboxSegmentOp = "||"
	opSeq  sandboxSegmentOp = ";"
)

type sandboxCommandSegment struct {
	envVars []string
	tokens  []string
	nextOp  sandboxSegmentOp
}

// checkSandboxAllowlist reports whether every command in a bash string is permitted. Compound
// commands are decomposed so that a permitted head (echo, cat) cannot smuggle a denied tail.
func checkSandboxAllowlist(command string) error {
	_, err := parseAndValidateSandboxAllowlist(command)
	return err
}

func parseAndValidateSandboxAllowlist(command string) ([]sandboxCommandSegment, error) {
	if strings.ContainsRune(command, '\x00') {
		return nil, fmt.Errorf("%s: null byte is not permitted in the agent sandbox", sandboxDenyPrefix)
	}

	for _, pattern := range shellSubstitutionPatterns {
		if strings.Contains(command, pattern) {
			return nil, fmt.Errorf("%s: command substitution %q is not permitted in the agent sandbox", sandboxDenyPrefix, pattern)
		}
	}

	if redirOp, found := findUnquotedRedirection(command); found {
		return nil, fmt.Errorf("%s: shell redirection %q is not permitted in the agent sandbox", sandboxDenyPrefix, redirOp)
	}

	segments, err := parseSandboxCommand(command, true)
	if err != nil {
		return nil, err
	}

	for _, seg := range segments {
		if err := checkSandboxEnvAssignments(seg.envVars); err != nil {
			return nil, err
		}
		if len(seg.tokens) == 0 {
			continue
		}
		if err := checkSandboxSegmentExecutableAndArgs(seg.tokens); err != nil {
			return nil, err
		}
	}

	return segments, nil
}

func checkSandboxSegmentExecutableAndArgs(tokens []string) error {
	executable := tokens[0]
	if strings.ContainsAny(executable, "/\\") {
		return fmt.Errorf("%s: path-qualified executable %q is not permitted in the agent sandbox; use a bare allowlisted command name",
			sandboxDenyPrefix, executable)
	}
	if !slices.Contains(sandboxAllowedExecutableList, executable) {
		return fmt.Errorf("%s: %q is not in the agent sandbox allowlist; use a dedicated %s MCP tool instead",
			sandboxDenyPrefix, executable, brand.ExecutableName())
	}

	// Prevent sandbox escapes via allowlisted tools that can spawn arbitrary processes.
	switch executable {
	case sandboxExeFind:
		return checkFindSandboxArgs(tokens)
	case sandboxExeGo:
		return checkGoSandboxArgs(tokens)
	case sandboxExeRg:
		return checkRgSandboxArgs(tokens)
	case sandboxExeGit:
		return checkGitSandboxArgs(tokens)
	case sandboxExeSort:
		return checkSortSandboxArgs(tokens)
	}
	return nil
}

func checkFindSandboxArgs(tokens []string) error {
	for _, tok := range tokens[1:] {
		lower := strings.ToLower(tok)
		if strings.HasPrefix(lower, "-exec") || strings.HasPrefix(lower, "-ok") ||
			lower == "-delete" || lower == "-fls" ||
			lower == "-fprint" || lower == "-fprint0" || lower == "-fprintf" {
			return fmt.Errorf("%s: find with %q execution flag is not permitted in the agent sandbox", sandboxDenyPrefix, tok)
		}
	}
	return nil
}

func checkGoSandboxArgs(tokens []string) error {
	subcmd := ""
	skipNext := false
	for _, tok := range tokens[1:] {
		if skipNext {
			skipNext = false
			continue
		}
		if tok == "--" {
			break
		}
		if tok == "-exec" || tok == "--exec" || strings.HasPrefix(tok, "-exec=") || strings.HasPrefix(tok, "--exec=") ||
			tok == "-toolexec" || tok == "--toolexec" || strings.HasPrefix(tok, "-toolexec=") || strings.HasPrefix(tok, "--toolexec=") {
			return fmt.Errorf("%s: go with %q execution flag is not permitted in the agent sandbox", sandboxDenyPrefix, tok)
		}
		if subcmd == "" {
			if tok == "-C" {
				skipNext = true
				continue
			}
			if !strings.HasPrefix(tok, "-") {
				subcmd = tok
			}
		}
	}

	if subcmd == "run" || subcmd == "generate" {
		return fmt.Errorf("%s: 'go %s' is not permitted in the agent sandbox; use 'go test' or 'go build' instead", sandboxDenyPrefix, subcmd)
	}
	return nil
}

func checkRgSandboxArgs(tokens []string) error {
	for _, tok := range tokens[1:] {
		if tok == "--" {
			break
		}
		if tok == "--pre" || strings.HasPrefix(tok, "--pre=") ||
			tok == "--pre-glob" || strings.HasPrefix(tok, "--pre-glob=") {
			return fmt.Errorf("%s: rg with %q preprocessor flag is not permitted in the agent sandbox", sandboxDenyPrefix, tok)
		}
	}
	return nil
}

func checkSortSandboxArgs(tokens []string) error {
	for _, tok := range tokens[1:] {
		if tok == "--" {
			break
		}
		if tok == "--compress-program" || strings.HasPrefix(tok, "--compress-program=") {
			return fmt.Errorf("%s: sort with %q execution flag is not permitted in the agent sandbox", sandboxDenyPrefix, tok)
		}
	}
	return nil
}

// sandboxedBashEnv returns a copy of baseEnv with git global/system configuration disabled
// and dynamic linker / shell startup / toolchain hijack vars stripped as defense-in-depth.
func sandboxedBashEnv(baseEnv []string) []string {
	strippedExact := []string{
		"BASH_ENV",
		"ENV",
		"IFS",
		"CDPATH",
		"GOFLAGS",
		"MAKEFLAGS",
		"RIPGREP_CONFIG_PATH",
		"LESSOPEN",
		"LESSCLOSE",
		"PROMPT_COMMAND",
		"ZQK_API_KEY",
		"ZQK_TEST_BYPASS_AUTH",
		"ZQK_LICENSE_KEY",
		"ZQK_MCP_STDIO_TOKEN",
		strings.ToUpper(brand.EnvVar("API_KEY")),
		strings.ToUpper(brand.EnvVar("TEST_BYPASS_AUTH")),
		strings.ToUpper(brand.EnvVar("LICENSE_KEY")),
		strings.ToUpper(brand.EnvVar("MCP_STDIO_TOKEN")),
	}
	out := make([]string, 0, len(baseEnv)+3)
	for _, entry := range baseEnv {
		name, _, hasValue := strings.Cut(entry, "=")
		if !hasValue {
			name = entry
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, gitEnvPrefix) ||
			strings.HasPrefix(upper, ldEnvPrefix) ||
			strings.HasPrefix(upper, dyldEnvPrefix) ||
			slices.Contains(strippedExact, upper) {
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

// checkSandboxEnvAssignments enforces a fail-closed allowlist for inline environment
// variable overrides in sandbox commands.
func checkSandboxEnvAssignments(envVars []string) error {
	for _, assignment := range envVars {
		name, _, hasValue := strings.Cut(assignment, "=")
		if !hasValue {
			name = assignment
		}
		upper := strings.ToUpper(name)
		if !slices.Contains(sandboxAllowedEnvVars, upper) {
			return fmt.Errorf("%s: environment override %q is not permitted in the agent sandbox", sandboxDenyPrefix, name)
		}
	}
	return nil
}

// checkGitSandboxArgs rejects git invocations that inject config overrides, spawn external
// helpers via --exec-path / --upload-pack / --ext-diff, or mutate/read git configuration.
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
		case tok == gitFlagUploadPack || strings.HasPrefix(tok, gitFlagUploadPack+"="):
			return fmt.Errorf("%s: 'git --upload-pack' is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagRecvPack || strings.HasPrefix(tok, gitFlagRecvPack+"="):
			return fmt.Errorf("%s: 'git --receive-pack' is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagExtDiff:
			return fmt.Errorf("%s: 'git --ext-diff' is not permitted in the agent sandbox", sandboxDenyPrefix)
		case tok == gitFlagChangeDir || tok == gitFlagGitDir || tok == gitFlagWorkTree || tok == gitFlagNamespace || tok == gitFlagSuperPfx:
			i++
		}
	}
	return nil
}

// checkSandboxCommandPaths verifies that every path-like argument across all segments of a
// bash command resolves inside projectRoot and does not read sensitive credential paths.
func checkSandboxCommandPaths(command, projectRoot, workDir string) error {
	absRoot, evalRoot, err := resolveSandboxRoots(projectRoot)
	if err != nil {
		return err
	}
	effectiveWorkDir := absRoot
	if workDir != "" {
		if err := checkMCPSensitiveCredentialReadDenylist(workDir); err != nil {
			return err
		}
		resolvedDir, err := validateSandboxPathArg(workDir, absRoot, evalRoot, absRoot)
		if err != nil {
			return err
		}
		if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, resolvedDir); err != nil {
			return err
		}
		effectiveWorkDir = resolvedDir
	}

	segments, err := parseSandboxCommand(command, true)
	if err != nil {
		return err
	}

	for _, seg := range segments {
		if len(seg.tokens) == 0 {
			continue
		}
		executable := seg.tokens[0]
		if strings.ContainsAny(executable, "/\\") {
			return fmt.Errorf("%s: path-qualified executable %q is not permitted in the agent sandbox", sandboxDenyPrefix, executable)
		}
		for _, tok := range seg.tokens[1:] {
			if err := checkSandboxTokenPath(executable, tok, absRoot, evalRoot, effectiveWorkDir); err != nil {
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
		evalRoot = filepath.Clean(ev)
	} else if resolved, resErr := resolveTargetPathWithSymlinks(absRoot); resErr == nil {
		evalRoot = filepath.Clean(resolved)
	}
	return absRoot, evalRoot, nil
}

func checkSandboxTokenPath(baseExe, tok, absRoot, evalRoot, workDir string) error {
	if tok == "" || tok == "-" {
		return nil
	}
	if strings.HasPrefix(tok, "-") {
		// Handle flag=value forms (e.g. --file=/etc/passwd, --file=.zqk/keystore/auditor.priv).
		if idx := strings.IndexByte(tok, '='); idx > 0 && idx+1 < len(tok) {
			val := tok[idx+1:]
			return checkCandidatePathArg(baseExe, val, tok, absRoot, evalRoot, workDir, true)
		}
		// Handle attached git -C<path>.
		if baseExe == sandboxExeGit && strings.HasPrefix(tok, gitFlagChangeDir) && len(tok) > len(gitFlagChangeDir) {
			val := tok[len(gitFlagChangeDir):]
			if err := checkMCPSensitiveCredentialReadDenylist(val); err != nil {
				return err
			}
			resolved, err := validateSandboxPathArg(val, absRoot, evalRoot, workDir)
			if err != nil {
				return err
			}
			return checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, resolved)
		}
		// Handle attached short-flag path forms like -f/etc/passwd, -o../out, or -f.zqk/keystore/auditor.priv.
		if len(tok) > 2 && !strings.HasPrefix(tok, "--") {
			rest := tok[2:]
			return checkCandidatePathArg(baseExe, rest, tok, absRoot, evalRoot, workDir, true)
		}
		return nil
	}
	if err := checkCandidatePathArg(baseExe, tok, tok, absRoot, evalRoot, workDir, true); err != nil {
		return err
	}
	// Handle git rev:path forms (e.g. HEAD:.zqk/keystore/auditor.priv).
	if baseExe == sandboxExeGit {
		if colonIdx := strings.IndexByte(tok, ':'); colonIdx >= 0 && colonIdx+1 < len(tok) {
			pathPart := tok[colonIdx+1:]
			if err := checkCandidatePathArg(baseExe, pathPart, tok, absRoot, evalRoot, workDir, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkCandidatePathArg(baseExe, candidate, rawDisplay, absRoot, evalRoot, workDir string, checkExistingSymlink bool) error {
	if err := checkMCPSensitiveCredentialReadDenylist(candidate); err != nil {
		return err
	}
	if isContentSearchExe(baseExe) && isExactProjectDataDir(candidate) {
		return fmt.Errorf("access denied: workspace tools cannot scan sensitive project data root %q", rawDisplay)
	}

	if isExplicitPathLike(candidate) {
		resolved, err := validateSandboxPathArg(candidate, absRoot, evalRoot, workDir)
		if err != nil {
			return err
		}
		return checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, resolved)
	}

	joined := filepath.Clean(filepath.Join(workDir, candidate))
	if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, joined); err != nil {
		return err
	}
	if isContentSearchExe(baseExe) && isExactProjectDataDirPath(absRoot, evalRoot, joined) {
		return fmt.Errorf("access denied: workspace tools cannot scan sensitive project data root %q", rawDisplay)
	}

	if !checkExistingSymlink {
		return nil
	}

	// Resolve symlinks (including dangling symlinks) so aliases to outside-root or credential paths cannot bypass.
	resolvedTarget, err := resolveTargetPathWithSymlinks(joined)
	if err != nil {
		return err
	}
	if !paths.UnderProjectRoot(evalRoot, resolvedTarget) && !paths.UnderProjectRoot(absRoot, resolvedTarget) {
		return fmt.Errorf("access denied: path %q escapes project root", rawDisplay)
	}
	if err := checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, resolvedTarget); err != nil {
		return err
	}
	if isContentSearchExe(baseExe) && isExactProjectDataDirPath(absRoot, evalRoot, resolvedTarget) {
		return fmt.Errorf("access denied: workspace tools cannot scan sensitive project data root %q", rawDisplay)
	}
	return nil
}

func isContentSearchExe(baseExe string) bool {
	return baseExe == "grep" || baseExe == "rg"
}

func isExactProjectDataDir(candidate string) bool {
	normalized := strings.ReplaceAll(strings.TrimSpace(candidate), "\\", "/")
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(normalized)), "./")
	return strings.EqualFold(clean, paths.ProjectDataDir)
}

func isExactProjectDataDirPath(absRoot, evalRoot, target string) bool {
	for _, root := range []string{absRoot, evalRoot} {
		if rel, err := filepath.Rel(root, target); err == nil {
			if strings.EqualFold(filepath.ToSlash(filepath.Clean(rel)), paths.ProjectDataDir) {
				return true
			}
		}
	}
	return false
}

func checkResolvedPathsAgainstCredentialDenylist(absRoot, evalRoot, target string) error {
	for _, root := range []string{absRoot, evalRoot} {
		if rel, err := filepath.Rel(root, target); err == nil {
			if err := checkMCPSensitiveCredentialReadDenylist(rel); err != nil {
				return err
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

	finalTarget, err := resolveTargetPathWithSymlinks(resolved)
	if err != nil {
		return "", err
	}
	if !paths.UnderProjectRoot(evalRoot, finalTarget) && !paths.UnderProjectRoot(absRoot, finalTarget) {
		return "", fmt.Errorf("access denied: path %q escapes project root", rawArg)
	}
	return finalTarget, nil
}

type sandboxCommandLexer struct {
	strict   bool
	runes    []rune
	segments []sandboxCommandSegment
	segToks  []string
	current  strings.Builder
	quote    rune
	hasToken bool
	pending  sandboxSegmentOp
}

func (l *sandboxCommandLexer) flushToken() {
	if !l.hasToken {
		return
	}
	l.segToks = append(l.segToks, l.current.String())
	l.current.Reset()
	l.hasToken = false
}

func (l *sandboxCommandLexer) finishSegment(op sandboxSegmentOp) error {
	l.flushToken()
	if l.strict && len(l.segToks) == 0 && (op == opPipe || op == opAnd || op == opOr || l.pending != opNone) {
		return fmt.Errorf("%s: invalid empty command around operator %q", sandboxDenyPrefix, op)
	}
	envVars, filtered := splitLeadingEnvAssignments(l.segToks)
	l.segments = append(l.segments, sandboxCommandSegment{
		envVars: envVars,
		tokens:  filtered,
		nextOp:  op,
	})
	l.segToks = nil
	l.pending = op
	return nil
}

func (l *sandboxCommandLexer) lexDoubleQuoted(i int, r rune) (nextIdx int, err error) {
	if r == '"' {
		l.quote = 0
		return i, nil
	}
	if r == '$' && l.strict {
		return i, fmt.Errorf("%s: variable expansion \"$\" inside double quotes is not permitted in the agent sandbox", sandboxDenyPrefix)
	}
	if r != '\\' {
		l.current.WriteRune(r)
		return i, nil
	}
	if i+1 >= len(l.runes) {
		if l.strict {
			return i, fmt.Errorf("%s: trailing backslash inside double quotes is not permitted", sandboxDenyPrefix)
		}
		l.current.WriteRune(r)
		return i, nil
	}
	next := l.runes[i+1]
	if next == '\n' && l.strict {
		return i, fmt.Errorf("%s: line continuation inside double quotes is not permitted", sandboxDenyPrefix)
	}
	if next == '"' || next == '\\' || next == '$' || next == '`' {
		l.current.WriteRune(next)
	} else {
		l.current.WriteRune('\\')
		l.current.WriteRune(next)
	}
	return i + 1, nil
}

func (l *sandboxCommandLexer) lexUnquotedEscape(i int) (nextIdx int, err error) {
	if i+1 >= len(l.runes) {
		if l.strict {
			return i, fmt.Errorf("%s: trailing backslash is not permitted in the agent sandbox", sandboxDenyPrefix)
		}
		l.current.WriteRune('\\')
		l.hasToken = true
		return i, nil
	}
	next := l.runes[i+1]
	if next == '\n' && l.strict {
		return i, fmt.Errorf("%s: line continuation is not permitted in the agent sandbox", sandboxDenyPrefix)
	}
	l.current.WriteRune(next)
	l.hasToken = true
	return i + 1, nil
}

func (l *sandboxCommandLexer) lexGroupingOrComment(i int, r rune) (nextIdx int, handled bool, err error) {
	if l.strict && r == '$' {
		return i, true, fmt.Errorf("%s: unquoted \"$\" expansion is not permitted in the agent sandbox", sandboxDenyPrefix)
	}
	if l.strict && (r == '(' || r == ')' || r == '{' || r == '}') {
		if r == '{' && i+1 < len(l.runes) && l.runes[i+1] == '}' && !l.hasToken {
			l.current.WriteString("{}")
			l.hasToken = true
			return i + 1, true, nil
		}
		return i, true, fmt.Errorf("%s: shell grouping/expansion %q is not permitted in the agent sandbox", sandboxDenyPrefix, string(r))
	}
	if r == '#' && !l.hasToken {
		for i+1 < len(l.runes) && l.runes[i+1] != '\n' {
			i++
		}
		return i, true, nil
	}
	return i, false, nil
}

func (l *sandboxCommandLexer) lexOperator(i int, r rune) (nextIdx int, err error) {
	op, advance, err := parseSegmentOperator(l.runes, i, l.strict)
	if err != nil {
		return i, err
	}
	i += advance
	if op == opNone {
		// Redirection token such as 2>&1 when strict == false.
		l.current.WriteRune(r)
		l.hasToken = true
		return i, nil
	}
	if err := l.finishSegment(op); err != nil {
		return i, err
	}
	return i, nil
}

func (l *sandboxCommandLexer) finalize() error {
	if l.quote != 0 && l.strict {
		return fmt.Errorf("%s: unterminated %c quote in command", sandboxDenyPrefix, l.quote)
	}
	l.flushToken()
	if l.strict && len(l.segToks) == 0 && (l.pending == opPipe || l.pending == opAnd || l.pending == opOr) {
		return fmt.Errorf("%s: trailing operator %q with no command", sandboxDenyPrefix, l.pending)
	}
	if len(l.segToks) > 0 || len(l.segments) == 0 {
		envVars, filtered := splitLeadingEnvAssignments(l.segToks)
		l.segments = append(l.segments, sandboxCommandSegment{
			envVars: envVars,
			tokens:  filtered,
			nextOp:  opNone,
		})
	}
	return nil
}

// parseSandboxCommand lexes a command into validated segments and control operators,
// matching POSIX quoting/escaping rules for single quotes, double quotes, and backslashes.
// When strict is true, it fails closed on unterminated quotes, trailing escapes, variable
// expansion ($), subshells/brace expansion (()/{}), backgrounding (&), and empty pipe operands.
func parseSandboxCommand(command string, strict bool) ([]sandboxCommandSegment, error) {
	lex := &sandboxCommandLexer{strict: strict, runes: []rune(command)}
	for i := 0; i < len(lex.runes); i++ {
		r := lex.runes[i]
		switch {
		case lex.quote == '\'':
			if r == '\'' {
				lex.quote = 0
			} else {
				lex.current.WriteRune(r)
			}
		case lex.quote == '"':
			nextIdx, err := lex.lexDoubleQuoted(i, r)
			if err != nil {
				return nil, err
			}
			i = nextIdx
		case r == '\'' || r == '"':
			lex.quote = r
			lex.hasToken = true
		case r == '\\':
			nextIdx, err := lex.lexUnquotedEscape(i)
			if err != nil {
				return nil, err
			}
			i = nextIdx
		default:
			if nextIdx, handled, err := lex.lexGroupingOrComment(i, r); handled {
				if err != nil {
					return nil, err
				}
				i = nextIdx
				continue
			}
			if r == ' ' || r == '\t' || r == '\r' {
				lex.flushToken()
				continue
			}
			if r == '|' || r == '&' || r == ';' || r == '\n' {
				nextIdx, err := lex.lexOperator(i, r)
				if err != nil {
					return nil, err
				}
				i = nextIdx
				continue
			}
			lex.current.WriteRune(r)
			lex.hasToken = true
		}
	}
	if err := lex.finalize(); err != nil {
		return nil, err
	}
	return lex.segments, nil
}

func parseSegmentOperator(runes []rune, idx int, strict bool) (sandboxSegmentOp, int, error) {
	r := runes[idx]
	switch r {
	case '|':
		if idx+1 < len(runes) && runes[idx+1] == '|' {
			return opOr, 1, nil
		}
		return opPipe, 0, nil
	case '&':
		if idx+1 < len(runes) && runes[idx+1] == '&' {
			return opAnd, 1, nil
		}
		// Redirection tokens like 2>&1, >&, &>, &>> are file descriptor redirections, not backgrounding.
		if !strict && ((idx > 0 && runes[idx-1] == '>') || (idx+1 < len(runes) && runes[idx+1] == '>')) {
			return opNone, 0, nil
		}
		if strict {
			return opNone, 0, fmt.Errorf("%s: background operator \"&\" is not permitted in the agent sandbox", sandboxDenyPrefix)
		}
		return opSeq, 0, nil
	case ';', '\n':
		return opSeq, 0, nil
	default:
		return opNone, 0, nil
	}
}

func splitLeadingEnvAssignments(tokens []string) (envVars []string, filtered []string) {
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

// splitShellSegments splits a command on shell control operators, honoring quotes and escapes.
func splitShellSegments(command string) []string {
	parsed, err := parseSandboxCommand(command, false)
	if err != nil {
		return []string{command}
	}
	out := make([]string, 0, len(parsed))
	for _, seg := range parsed {
		combined := make([]string, 0, len(seg.envVars)+len(seg.tokens))
		combined = append(combined, seg.envVars...)
		combined = append(combined, seg.tokens...)
		out = append(out, strings.Join(combined, " "))
	}
	return out
}

// parseCommandTokens splits a command segment into tokens, honoring quotes, escapes, and whitespace.
func parseCommandTokens(segment string) []string {
	_, tokens := parseCommandSegment(segment)
	return tokens
}

// parseCommandSegment splits a command segment into leading env assignments and command tokens.
func parseCommandSegment(segment string) (envVars []string, filtered []string) {
	parsed, err := parseSandboxCommand(segment, false)
	if err != nil || len(parsed) == 0 {
		return nil, nil
	}
	return parsed[0].envVars, parsed[0].tokens
}

// extractBaseExecutable returns the executable a shell would run for one command segment,
// skipping leading environment assignments so "GOFLAGS=-mod=mod go test" resolves to "go".
func extractBaseExecutable(command string) string {
	parsed, err := parseSandboxCommand(command, false)
	if err != nil || len(parsed) == 0 || len(parsed[0].tokens) == 0 {
		return ""
	}
	return parsed[0].tokens[0]
}
