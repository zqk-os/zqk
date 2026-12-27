package testrunner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// resolvedPathCommand is the argv form of a path_or_id command before criterion IDs are appended.
type resolvedPathCommand struct {
	argv   []string
	runner string
	err    string
}

func isGoTestTarget(cleanPath string) bool {
	if strings.Contains(cleanPath, "_test.go:") || strings.HasSuffix(cleanPath, "_test.go") || strings.HasSuffix(cleanPath, ".go") || strings.Contains(cleanPath, "/...") {
		return true
	}
	return strings.HasPrefix(cleanPath, "pkg/") || strings.HasPrefix(cleanPath, "cmd/") || strings.HasPrefix(cleanPath, "internal/")
}

func existingRegularFile(path, projectRoot string) bool {
	info, err := statProjectPath(path, projectRoot)
	return err == nil && !info.IsDir()
}

// goTestTarget reports whether path_or_id keeps the existing go test interpretation.
// An existing regular file under pkg/, cmd/, or internal/ that is not Go source is a
// compiled executable or script and is executed as a command.
func goTestTarget(cleanPath, projectRoot string) bool {
	if !isGoTestTarget(cleanPath) {
		return false
	}
	if strings.Contains(cleanPath, "_test.go:") || strings.HasSuffix(cleanPath, "_test.go") || strings.HasSuffix(cleanPath, ".go") || strings.Contains(cleanPath, "/...") {
		return true
	}
	fields, err := splitPathOrID(cleanPath)
	if err != nil || len(fields) == 0 {
		return true
	}
	if existingRegularFile(fields[0], projectRoot) && !strings.HasSuffix(fields[0], ".go") {
		return false
	}
	return true
}

// splitPathOrID splits a command line into arguments using whitespace and quotes.
// It does not expand variables, globs, or shell operators.
func splitPathOrID(value string) ([]string, error) {
	scan := &strutil.CommandLineScanner{}
	runes := []rune(value)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case scan.InSingleQuote:
			if c == '\'' {
				scan.InSingleQuote = false
			} else {
				scan.Current.WriteRune(c)
			}
		case scan.InDoubleQuote:
			if c == '"' {
				scan.InDoubleQuote = false
				continue
			}
			if c == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
				i++
				scan.Current.WriteRune(runes[i])
				continue
			}
			scan.Current.WriteRune(c)
		case c == '\'':
			scan.InSingleQuote = true
			scan.InToken = true
		case c == '"':
			scan.InDoubleQuote = true
			scan.InToken = true
		case c == '\\' && runtime.GOOS != "windows" && i+1 < len(runes):
			i++
			scan.Current.WriteRune(runes[i])
			scan.InToken = true
		case c == ' ' || c == '\t':
			if scan.InToken {
				scan.Tokens = append(scan.Tokens, scan.Current.String())
				scan.Current.Reset()
				scan.InToken = false
			}
		case c == '\n' || c == '\r' || strings.ContainsRune(";|&<>()`", c):
			return nil, fmt.Errorf("malformed path_or_id %q: unsupported shell syntax %q; shell operators are not executed", value, string(c))
		default:
			scan.Current.WriteRune(c)
			scan.InToken = true
		}
	}
	if scan.InSingleQuote || scan.InDoubleQuote {
		return nil, fmt.Errorf("malformed path_or_id %q: unmatched quote", value)
	}
	if scan.InToken {
		scan.Tokens = append(scan.Tokens, scan.Current.String())
	}
	if len(scan.Tokens) == 0 {
		return nil, fmt.Errorf("malformed path_or_id %q: no command", value)
	}
	return scan.Tokens, nil
}

func resolvePathOrIDCommand(pathOrID, projectRoot string) resolvedPathCommand {
	clean := strings.TrimSpace(pathOrID)
	var argv []string
	if existingRegularFile(clean, projectRoot) || existingDirectory(clean, projectRoot) {
		argv = []string{clean}
	} else {
		parsed, err := splitPathOrID(clean)
		if err != nil {
			return resolvedPathCommand{err: err.Error()}
		}
		argv = parsed
	}

	program := argv[0]
	if strings.HasSuffix(program, ".sh") {
		if msg := checkScriptFile(program, projectRoot, clean); msg != "" {
			return resolvedPathCommand{err: msg}
		}
		argv = append([]string{"bash"}, argv...)
	} else if msg := checkExecutable(program, projectRoot, clean); msg != "" {
		return resolvedPathCommand{err: msg}
	}

	return resolvedPathCommand{
		argv:   argv,
		runner: formatCommand(argv),
	}
}

func existingDirectory(path, projectRoot string) bool {
	info, err := statProjectPath(path, projectRoot)
	return err == nil && info.IsDir()
}

func resolveFilePath(path, projectRoot string) string {
	if filepath.IsAbs(path) || projectRoot == "" {
		return path
	}
	return filepath.Join(projectRoot, path)
}

func checkScriptFile(program, projectRoot, original string) string {
	if !strings.ContainsAny(program, `/\`) && !filepath.IsAbs(program) {
		if _, err := exec.LookPath(program); err == nil {
			return ""
		}
	}
	full := resolveFilePath(program, projectRoot)
	info, err := fileutil.Stat(full)
	if err != nil {
		if _, lookErr := exec.LookPath(program); lookErr == nil && !strings.ContainsAny(program, `/\`) {
			return ""
		}
		return fmt.Sprintf("path_or_id %q: path %q not found", original, program)
	}
	if info.IsDir() {
		return fmt.Sprintf("path_or_id %q: %q is a directory and is not executable", original, program)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0444 == 0 {
		return fmt.Sprintf("path_or_id %q: script %q is not readable", original, program)
	}
	return ""
}

func checkExecutable(program, projectRoot, original string) string {
	hasPath := strings.ContainsAny(program, `/\`) || filepath.IsAbs(program)
	if !hasPath {
		if _, err := exec.LookPath(program); err == nil {
			return ""
		}
		if pathHasNonExecutable(program) {
			return fmt.Sprintf("path_or_id %q: command %q is not executable", original, program)
		}
		return fmt.Sprintf("path_or_id %q: command %q not found", original, program)
	}
	full := resolveFilePath(program, projectRoot)
	info, err := fileutil.Stat(full)
	if err != nil {
		return fmt.Sprintf("path_or_id %q: path %q not found", original, program)
	}
	if info.IsDir() {
		return fmt.Sprintf("path_or_id %q: %q is a directory and is not executable", original, program)
	}
	if !fileIsExecutable(full, info) {
		return fmt.Sprintf("path_or_id %q: file %q is not executable", original, program)
	}
	return ""
}

func pathHasNonExecutable(name string) bool {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		info, err := fileutil.Stat(candidate)
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func fileIsExecutable(path string, info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".bat", ".cmd", ".com":
			return true
		}
		return info.Mode().Perm()&0111 != 0
	}
	return info.Mode().Perm()&0111 != 0
}

func formatCommand(args []string) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = quoteArg(arg)
	}
	return strings.Join(parts, " ")
}

func quoteArg(arg string) string {
	if arg == "" {
		return "''"
	}
	if !strings.ContainsAny(arg, " \t\n\r'\"\\$;&|<>()`*?[]{}~#!") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

const (
	placeholderFailurePrefix = "echo '"
	placeholderFailureSuffix = "' >&2; exit 1"
)

// UnresolvedInvocationReason reports why invocations cannot pass as resolved:
// there are none (no linked criteria), one has a ResolutionError, or one is a
// placeholder command that always exits 1 (for example a missing test file).
// It returns "" when every invocation can run.
func UnresolvedInvocationReason(invocations []CriterionInvocation) string {
	if len(invocations) == 0 {
		return "no linked criteria to run"
	}
	for _, inv := range invocations {
		if inv.ResolutionError != "" {
			return inv.ResolutionError
		}
		cmd := strings.TrimSpace(inv.Command)
		if strings.HasPrefix(cmd, placeholderFailurePrefix) && strings.HasSuffix(cmd, placeholderFailureSuffix) {
			return strings.TrimSuffix(strings.TrimPrefix(cmd, placeholderFailurePrefix), placeholderFailureSuffix)
		}
	}
	return ""
}

func isExecFormatError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "exec format error")
}
