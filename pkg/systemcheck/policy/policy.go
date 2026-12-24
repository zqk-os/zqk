package policy

import (
	"bufio"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ResolveProjectRoot resolves the project root from RunOptions, falling back to fileutil.Getwd().
func ResolveProjectRoot(opts RunOptions) (string, error) {
	if opts.ProjectRoot != "" {
		return opts.ProjectRoot, nil
	}
	root, err := fileutil.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get current working directory: %w", err)
	}
	return root, nil
}

// runWithResolvedRoot resolves the project root from opts and executes fn with it.
func runWithResolvedRoot(opts RunOptions, fn func(root string) (*Result, error)) (*Result, error) {
	root, err := ResolveProjectRoot(opts)
	if err != nil {
		return nil, err
	}
	return fn(root)
}

// resolveScopedFile computes the relative, slash-normalized, and full path for a file under root.
func resolveScopedFile(root, file string) (rel, normalized, fullPath string) {
	rel, err := filepath.Rel(root, file)
	if err != nil {
		rel = file
	}
	normalized = filepath.ToSlash(rel)
	fullPath = file
	if !filepath.IsAbs(fullPath) {
		fullPath = filepath.Join(root, file)
	}
	return rel, normalized, fullPath
}

// scanFileLines streams a file line-by-line (1-indexed), logging any close or scan errors.
func scanFileLines(fullPath string, onLine func(lineNum int, line string)) {
	f, openErr := fileutil.Open(fullPath)
	if openErr != nil {
		return
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		onLine(lineNum, scanner.Text())
	}
	if scanErr := scanner.Err(); scanErr != nil {
		logging.LogSwallowedError(scanErr)
	}
}

// Result represents the outcome of a policy gate execution.
type Result struct {
	GateName   string   `json:"gate_name" yaml:"gate_name"`
	Passed     bool     `json:"passed" yaml:"passed"`
	Message    string   `json:"message" yaml:"message"`
	Violations []string `json:"violations,omitempty" yaml:"violations,omitempty"`
	Warnings   []string `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// RunOptions configures policy gate execution.
type RunOptions struct {
	ProjectRoot string   `json:"project_root"`
	Files       []string `json:"files,omitempty"` // Specific files to check (e.g. staged files)
	Scope       string   `json:"scope,omitempty"` // "staged", "working", "all"
	Verbose     bool     `json:"verbose,omitempty"`
}

// Gate defines the interface for repository policy compliance checks.
type Gate interface {
	Name() string
	Description() string
	Run(ctx context.Context, opts RunOptions) (*Result, error)
}

// Registry holds all registered policy gates.
var Registry = map[string]Gate{
	"doc-links":          &DocLinksGate{},
	"secrets":            &SecretsGate{},
	"storage-boundaries": &StorageBoundariesGate{},
	"goroutines":         &GoroutinesGate{},
	"field-keys":         &FieldKeysGate{},
	"project-nesting":    &ProjectNestingGate{},
}

// AvailableGates returns a list of all registered gate names.
func AvailableGates() []string {
	gates := make([]string, 0, len(Registry))
	for name := range Registry {
		gates = append(gates, name)
	}
	return gates
}

// RunGates executes the specified gates (or all if empty) and returns individual results.
func RunGates(ctx context.Context, opts RunOptions, gateNames ...string) ([]*Result, bool) {
	if len(gateNames) == 0 || (len(gateNames) == 1 && gateNames[0] == "all") {
		gateNames = []string{"doc-links", "secrets", "storage-boundaries", "goroutines", "field-keys", "project-nesting"}
	}

	results := make([]*Result, 0, len(gateNames))
	allPassed := true

	for _, name := range gateNames {
		normalized := strings.ToLower(strings.TrimSpace(name))
		gate, exists := Registry[normalized]
		if !exists {
			results = append(results, &Result{
				GateName: normalized,
				Passed:   false,
				Message:  fmt.Sprintf("unknown policy gate: %s (available: %s)", normalized, strings.Join(AvailableGates(), ", ")),
			})
			allPassed = false
			continue
		}

		res, err := gate.Run(ctx, opts)
		if err != nil {
			results = append(results, &Result{
				GateName: normalized,
				Passed:   false,
				Message:  fmt.Sprintf("gate execution error: %v", err),
			})
			allPassed = false
			continue
		}

		if !res.Passed {
			allPassed = false
		}
		results = append(results, res)
	}

	return results, allPassed
}
