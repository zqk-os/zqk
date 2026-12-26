package policy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// GoroutinesGate validates that goroutine spawns adhere to goroutinelabels policies.
type GoroutinesGate struct{}

func (g *GoroutinesGate) Name() string {
	return "goroutines"
}

func (g *GoroutinesGate) Description() string {
	return "Validates that Go files use goroutinelabels and avoid bare unmonitored goroutines"
}

var rawGoRegex = regexp.MustCompile(`^\s*go\s+(func\(|[A-Za-z_*(&])`)
var errgroupGoRegex = regexp.MustCompile(`\b[a-zA-Z0-9_]+\.Go\(\s*func\(`)

func (g *GoroutinesGate) Run(ctx context.Context, opts RunOptions) (*Result, error) {
	return runWithResolvedRoot(opts, func(root string) (*Result, error) {
		var violations []string
		var warnings []string

		filesToScan := resolveGoroutinesFilesToScan(root, opts)
		strict := len(opts.Files) > 0 || opts.Scope == "staged"

		for _, file := range filesToScan {
			fileViolations, fileWarnings := scanGoroutinesFile(root, file, strict)
			violations = append(violations, fileViolations...)
			warnings = append(warnings, fileWarnings...)
		}

		if len(violations) > 0 {
			return &Result{
				GateName:   g.Name(),
				Passed:     false,
				Message:    fmt.Sprintf("Found %d goroutine policy violation(s)", len(violations)),
				Violations: violations,
				Warnings:   warnings,
			}, nil
		}

		return &Result{
			GateName: g.Name(),
			Passed:   true,
			Message:  fmt.Sprintf("All scoped goroutines comply with policies (%d pre-existing debt warning(s))", len(warnings)),
			Warnings: warnings,
		}, nil
	})
}

func resolveGoroutinesFilesToScan(root string, opts RunOptions) []string {
	if len(opts.Files) > 0 {
		return filterGoFiles(opts.Files)
	}
	if opts.Scope == "staged" {
		return getStagedGoFiles(root)
	}
	return walkRepoGoFiles(root)
}

func filterGoFiles(files []string) []string {
	var goFiles []string
	for _, f := range files {
		if strings.HasSuffix(f, ".go") {
			goFiles = append(goFiles, f)
		}
	}
	return goFiles
}

func walkRepoGoFiles(root string) []string {
	dirs := []string{
		filepath.Join(root, "cmd"),
		filepath.Join(root, "pkg"),
		filepath.Join(root, "internal"),
	}
	var files []string
	for _, dir := range dirs {
		if _, err := fileutil.Stat(dir); fileutil.IsNotExist(err) {
			continue
		}
		walkErr := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				logging.LogSwallowedError(err)
				return nil
			}
			if strings.HasSuffix(path, ".go") {
				files = append(files, path)
			}
			return nil
		})
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
		}
	}
	return files
}

func scanGoroutinesFile(root, file string, strict bool) ([]string, []string) {
	rel, normalizedRel, fullPath := resolveScopedFile(root, file)
	if strings.HasPrefix(normalizedRel, "pkg/goroutinelabels/") ||
		strings.HasPrefix(normalizedRel, "scripts/") ||
		strings.HasPrefix(normalizedRel, "internal/testing/") {
		return nil, nil
	}

	var violations []string
	var warnings []string
	inBlockComment := false

	scanFileLines(fullPath, func(lineNum int, line string) {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "/*") {
			inBlockComment = true
		}
		if inBlockComment {
			if strings.Contains(trimmed, "*/") {
				inBlockComment = false
			}
			return
		}

		if strings.HasPrefix(trimmed, "//") || isGoCommandSnippet(trimmed) {
			return
		}

		msg := detectGoroutineViolation(rel, lineNum, line, trimmed)
		if msg == "" {
			return
		}
		if strict {
			violations = append(violations, msg)
		} else {
			warnings = append(warnings, msg)
		}
	})
	return violations, warnings
}

func isGoCommandSnippet(trimmed string) bool {
	return strings.HasPrefix(trimmed, "go install") ||
		strings.HasPrefix(trimmed, "go build") ||
		strings.HasPrefix(trimmed, "go test") ||
		strings.HasPrefix(trimmed, "go get") ||
		strings.HasPrefix(trimmed, "go run") ||
		strings.HasPrefix(trimmed, "go vet") ||
		strings.HasPrefix(trimmed, "go mod")
}

func detectGoroutineViolation(rel string, lineNum int, line, trimmed string) string {
	if strings.Contains(line, "goroutinelabels") || strings.Contains(line, "nolint:goroutine") {
		return ""
	}
	if rawGoRegex.MatchString(line) {
		return fmt.Sprintf("%s:%d: bare goroutine spawn detected (use goroutinelabels or concurrency pool): %s", rel, lineNum, trimmed)
	}
	if errgroupGoRegex.MatchString(line) {
		return fmt.Sprintf("%s:%d: unmonitored errgroup .Go spawn detected (use goroutinelabels or concurrency pool): %s", rel, lineNum, trimmed)
	}
	return ""
}

func getStagedGoFiles(root string) []string {
	if _, err := fileutil.Stat(filepath.Join(root, ".git")); err != nil {
		return nil
	}
	out, err := git.NewFacade(root).Diff("--cached", "--name-only", "--diff-filter=ACMR", "--", "*.go")
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.HasSuffix(trimmed, ".go") {
			continue
		}
		files = append(files, filepath.Join(root, filepath.FromSlash(trimmed)))
	}
	return files
}
