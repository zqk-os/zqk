package grep

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/zqk-os/zqk/pkg/search"
	"gopkg.in/yaml.v3"
)

var languageExtensions = map[string][]string{
	"go":         {".go"},
	"golang":     {".go"},
	"c":          {".c", ".h"},
	"cpp":        {".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"},
	"c++":        {".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"},
	"rust":       {".rs"},
	"rs":         {".rs"},
	"java":       {".java"},
	"python":     {".py"},
	"py":         {".py"},
	"typescript": {".ts"},
	"ts":         {".ts"},
	"react":      {".tsx", ".jsx"},
	"tsx":        {".tsx"},
	"jsx":        {".jsx"},
	"javascript": {".js", ".mjs", ".cjs"},
	"js":         {".js", ".mjs", ".cjs"},
	"vue":        {".vue"},
}

func extensionsForLanguages(rawLangs []string) ([]string, error) {
	if len(rawLangs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{})
	var exts []string
	for _, entry := range rawLangs {
		for _, part := range strings.Split(entry, ",") {
			lang := strings.ToLower(strings.TrimSpace(part))
			if lang == "" {
				continue
			}
			mapped, ok := languageExtensions[lang]
			if !ok {
				return nil, fmt.Errorf("unsupported language %q for --lang (supported: go, c, cpp, rust, java, python, typescript, react, javascript, vue)", lang)
			}
			for _, ext := range mapped {
				if _, exists := seen[ext]; !exists {
					seen[ext] = struct{}{}
					exts = append(exts, ext)
				}
			}
		}
	}
	return exts, nil
}

func runGrepCallers(out io.Writer, engine *search.Engine, opts search.SearchOptions, symbol, format string) error {
	result, err := engine.FindCallers(opts, symbol)
	if err != nil {
		return err
	}
	return renderCallerResult(out, format, opts.MaxTokens, result)
}

func renderCallerResult(out io.Writer, format string, maxTokens int, result *search.CallerResult) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "compact":
		return renderCallerCompact(out, maxTokens, result)
	case "table":
		return renderCallerTable(out, result)
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	case "yaml":
		enc := yaml.NewEncoder(out)
		return enc.Encode(result)
	default:
		return renderCallerLines(out, result)
	}
}

func renderCallerCompact(out io.Writer, maxTokens int, result *search.CallerResult) error {
	if result == nil || len(result.Callers) == 0 {
		return nil
	}

	fileOrder := make([]string, 0, len(result.Callers))
	byFile := make(map[string][]search.CallerMatch)
	for _, c := range result.Callers {
		if _, seen := byFile[c.File]; !seen {
			fileOrder = append(fileOrder, c.File)
		}
		byFile[c.File] = append(byFile[c.File], c)
	}

	var (
		b         strings.Builder
		shown     int
		budgetHit bool
		maxChars  = maxTokens * 4
	)

	for _, file := range fileOrder {
		header := file + "\n"
		headerWritten := false
		for _, c := range byFile[file] {
			line := fmt.Sprintf("  [%s] %s (%s:%d) -> L%d: %s\n",
				c.CallerKind, c.CallerName, c.File, c.CallerLine, c.CallLine, c.CallText)
			addLen := len(line)
			if !headerWritten {
				addLen += len(header)
			}
			if maxChars > 0 && shown > 0 && b.Len()+addLen > maxChars {
				budgetHit = true
				break
			}
			if !headerWritten {
				b.WriteString(header)
				headerWritten = true
			}
			b.WriteString(line)
			shown++
		}
		if budgetHit {
			break
		}
	}

	if budgetHit {
		fmt.Fprintf(&b, "# ... truncated (showing %d of %d callers; max_tokens)\n", shown, result.TotalCalls)
	} else if result.TotalCalls > shown {
		fmt.Fprintf(&b, "# ... truncated (showing %d of %d callers; max_matches)\n", shown, result.TotalCalls)
	}

	_, err := io.WriteString(out, b.String())
	return err
}

func renderCallerTable(out io.Writer, result *search.CallerResult) error {
	if result == nil || len(result.Callers) == 0 {
		return nil
	}

	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CALLER\tKIND\tFILE\tCALLER_LINE\tCALL_LINE\tLANG\tCALL_TEXT")
	for _, c := range result.Callers {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\t%s\n",
			c.CallerName, c.CallerKind, c.File, c.CallerLine, c.CallLine, c.Language, c.CallText)
	}
	return tw.Flush()
}

func renderCallerLines(out io.Writer, result *search.CallerResult) error {
	if result == nil || len(result.Callers) == 0 {
		return nil
	}
	for _, c := range result.Callers {
		fmt.Fprintf(out, "%s:%d: [%s] %s (call L%d): %s\n",
			c.File, c.CallerLine, c.CallerKind, c.CallerName, c.CallLine, c.CallText)
	}
	return nil
}
