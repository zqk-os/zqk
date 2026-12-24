package policy

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// FieldKeysGate checks that object field keys are referenced via objects.FieldKey* constants
// rather than raw string literals in Go source files.
type FieldKeysGate struct{}

func (g *FieldKeysGate) Name() string {
	return "field-keys"
}

func (g *FieldKeysGate) Description() string {
	return "Asserts that system object field access uses typed objects.FieldKey* constants instead of raw string literals"
}

var keyDefRegex = regexp.MustCompile(`FieldKey[a-zA-Z0-9_]+\s*=\s*"([^"]+)"`)

func (g *FieldKeysGate) Run(ctx context.Context, opts RunOptions) (*Result, error) {
	return runWithResolvedRoot(opts, func(root string) (*Result, error) {
		keysMap, err := extractCanonicalFieldKeys(root)
		if err != nil {
			logging.LogSwallowedError(err)
			return &Result{
				GateName: g.Name(),
				Passed:   true,
				Message:  "pkg/objects/field_keys.go not found, skipping field key checks",
			}, nil
		}

		if len(keysMap) == 0 {
			return &Result{
				GateName: g.Name(),
				Passed:   true,
				Message:  "No canonical field keys extracted from pkg/objects/field_keys.go",
			}, nil
		}

		filesToScan := filterGoFiles(opts.Files)
		if len(filesToScan) == 0 {
			return &Result{
				GateName: g.Name(),
				Passed:   true,
				Message:  fmt.Sprintf("Loaded %d canonical field keys; no scoped Go files specified to scan", len(keysMap)),
			}, nil
		}

		var violations []string
		for _, file := range filesToScan {
			violations = append(violations, scanFieldKeysFile(root, file, keysMap)...)
		}

		if len(violations) > 0 {
			return &Result{
				GateName:   g.Name(),
				Passed:     false,
				Message:    fmt.Sprintf("Detected %d raw field key literal violation(s)", len(violations)),
				Violations: violations,
			}, nil
		}

		return &Result{
			GateName: g.Name(),
			Passed:   true,
			Message:  "All Go files use typed objects.FieldKey constants",
		}, nil
	})
}

func extractCanonicalFieldKeys(root string) (map[string]bool, error) {
	fieldKeysFile := filepath.Join(root, "pkg", "objects", "field_keys.go")
	content, err := fileutil.ReadFile(fieldKeysFile)
	if err != nil {
		return nil, err
	}

	keysMap := make(map[string]bool)
	matches := keyDefRegex.FindAllStringSubmatch(string(content), -1)
	for _, m := range matches {
		if len(m) >= 2 {
			keysMap[m[1]] = true
		}
	}
	return keysMap, nil
}

func scanFieldKeysFile(root, file string, keysMap map[string]bool) []string {
	rel, normalized, fullPath := resolveScopedFile(root, file)
	if normalized == "pkg/objects/field_keys.go" ||
		strings.HasPrefix(normalized, "pkg/specbuilder/") ||
		strings.HasSuffix(normalized, "_test.go") {
		return nil
	}

	var violations []string
	scanFileLines(fullPath, func(lineNum int, line string) {
		if v := findRawFieldKeyViolation(rel, lineNum, line, keysMap); v != "" {
			violations = append(violations, v)
		}
	})
	return violations
}

func findRawFieldKeyViolation(rel string, lineNum int, line string, keysMap map[string]bool) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") {
		return ""
	}
	for key := range keysMap {
		pattern := fmt.Sprintf(`"%s"`, key)
		if !strings.Contains(line, pattern) {
			continue
		}
		if strings.Contains(line, fmt.Sprintf(`:"%s"`, key)) || strings.Contains(line, fmt.Sprintf(`,"%s"`, key)) {
			continue
		}
		if strings.Contains(line, "FieldKey") {
			continue
		}
		return fmt.Sprintf("%s:%d: literal string %q used instead of objects.FieldKey constant", rel, lineNum, key)
	}
	return ""
}
