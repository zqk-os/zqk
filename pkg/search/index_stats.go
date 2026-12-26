package search

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// polyglotStatsPercentScale converts a [0, 1] ratio into a [0, 100] percentage.
	polyglotStatsPercentScale = 100.0
	// polyglotStatsRoundFactor rounds coverage percentages to two decimal places.
	polyglotStatsRoundFactor = 100.0
	// polyglotStatsMaxFileBytes matches walker's per-file memory bound (2 MiB).
	polyglotStatsMaxFileBytes = 2 * 1024 * 1024
	// polyglotStatsExecPermMask identifies executable permission bits on extensionless binaries.
	polyglotStatsExecPermMask = 0111
	// polyglotStatsKBDivisor converts bytes to KiB for formatted summaries.
	polyglotStatsKBDivisor = 1024.0
	// polyglotStatsMBDivisor converts bytes to MiB for formatted summaries.
	polyglotStatsMBDivisor = 1024.0 * 1024.0
	// polyglotStatsTabPadding sets minimum column padding in formatted tables.
	polyglotStatsTabPadding = 2
	// polyglotStatsDefaultKind is used when a matched symbol omits a kind label.
	polyglotStatsDefaultKind = "symbol"
)

var errPolyglotStatsMaxFilesReached = errors.New("polyglot index stats max files reached")

// polyglotLanguageAliases maps common shorthand language names to canonical identifiers.
var polyglotLanguageAliases = map[string]string{
	"py":    "python",
	"ts":    "typescript",
	"js":    "javascript",
	"rs":    "rust",
	"c++":   "cpp",
	"cxx":   "cpp",
	"rb":    "ruby",
	"sh":    "shell",
	"bash":  "shell",
	"zsh":   "shell",
	"jsx":   "react",
	"tsx":   "react",
	"vuejs": "vue",
	"kt":    "kotlin",
	"kts":   "kotlin",
}

// PolyglotIndexStatsOptions configures polyglot symbol-index coverage telemetry.
type PolyglotIndexStatsOptions struct {
	// MaxFiles caps the number of recognized source files scanned (0 = unlimited).
	MaxFiles int
	// Languages optionally restricts scanning to a subset of language identifiers
	// (e.g. "go", "python", "typescript"). Empty scans all recognized languages.
	Languages []string
	// IncludeHidden includes hidden directories normally skipped by walker defaults.
	IncludeHidden bool
	// ExcludePatterns specifies additional directory names to skip during walk.
	ExcludePatterns []string
}

// LanguageSymbolStats aggregates symbol-index coverage metrics for a single language.
type LanguageSymbolStats struct {
	Language         string         `json:"language" yaml:"language"`
	FilesScanned     int            `json:"files_scanned" yaml:"files_scanned"`
	FilesWithSymbols int            `json:"files_with_symbols" yaml:"files_with_symbols"`
	SymbolCount      int            `json:"symbol_count" yaml:"symbol_count"`
	Kinds            map[string]int `json:"kinds" yaml:"kinds"`
	TotalBytes       int64          `json:"total_bytes" yaml:"total_bytes"`
	CoveragePct      float64        `json:"coverage_pct" yaml:"coverage_pct"`
}

// PolyglotIndexStats holds repository-wide and per-language symbol-index telemetry.
type PolyglotIndexStats struct {
	Root              string                `json:"root" yaml:"root"`
	TotalFiles        int                   `json:"total_files" yaml:"total_files"`
	TotalIndexedFiles int                   `json:"total_indexed_files" yaml:"total_indexed_files"`
	TotalSymbols      int                   `json:"total_symbols" yaml:"total_symbols"`
	TotalBytes        int64                 `json:"total_bytes" yaml:"total_bytes"`
	LanguagesDetected int                   `json:"languages_detected" yaml:"languages_detected"`
	DurationMs        int64                 `json:"duration_ms" yaml:"duration_ms"`
	Truncated         bool                  `json:"truncated" yaml:"truncated"`
	ByLanguage        []LanguageSymbolStats `json:"by_language" yaml:"by_language"`
}

// ComputePolyglotIndexStats walks root and computes per-language file counts,
// symbol counts, kind distributions, and AST coverage metrics across supported
// polyglot languages.
func ComputePolyglotIndexStats(ctx context.Context, root string, opts PolyglotIndexStatsOptions) (*PolyglotIndexStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	trimmedRoot := strings.TrimSpace(root)
	if trimmedRoot == "" {
		return nil, fmt.Errorf("root path is required")
	}

	cleanRoot := filepath.Clean(trimmedRoot)
	rootInfo, err := fileutil.Stat(cleanRoot)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	langFilter := normalizeLanguageFilter(opts.Languages)
	byLangMap := make(map[string]*LanguageSymbolStats)
	stats := &PolyglotIndexStats{Root: cleanRoot}

	if err := walkPolyglotStatsRoot(ctx, cleanRoot, rootInfo, opts, langFilter, byLangMap, stats); err != nil {
		return nil, err
	}

	stats.ByLanguage = finalizeLanguageStats(byLangMap)
	stats.LanguagesDetected = len(stats.ByLanguage)
	stats.DurationMs = time.Since(start).Milliseconds()

	return stats, nil
}

func walkPolyglotStatsRoot(
	ctx context.Context,
	cleanRoot string,
	rootInfo fs.FileInfo,
	opts PolyglotIndexStatsOptions,
	langFilter map[string]bool,
	byLangMap map[string]*LanguageSymbolStats,
	stats *PolyglotIndexStats,
) error {
	if !rootInfo.IsDir() {
		procErr := processPolyglotStatsFile(ctx, cleanRoot, opts, langFilter, byLangMap, stats)
		if procErr != nil && !errors.Is(procErr, errPolyglotStatsMaxFilesReached) {
			return procErr
		}
		return nil
	}

	walkErr := filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, entryErr error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entryErr != nil {
			logging.LogSwallowedError(entryErr)
			return nil
		}
		if d.IsDir() {
			if path == cleanRoot {
				return nil
			}
			if ShouldSkipDir(d.Name(), opts.IncludeHidden, opts.ExcludePatterns) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || shouldSkipStatsFile(d) {
			return nil
		}
		return processPolyglotStatsFile(ctx, path, opts, langFilter, byLangMap, stats)
	})
	if walkErr != nil && !errors.Is(walkErr, errPolyglotStatsMaxFilesReached) {
		return walkErr
	}
	return nil
}

func processPolyglotStatsFile(
	ctx context.Context,
	path string,
	opts PolyglotIndexStatsOptions,
	langFilter map[string]bool,
	byLangMap map[string]*LanguageSymbolStats,
	stats *PolyglotIndexStats,
) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	lang, astSupported, ok := classifyStatsLanguage(path)
	if !ok || (len(langFilter) > 0 && !langFilter[lang]) {
		return nil
	}
	data, readErr := fileutil.ReadFile(path)
	if readErr != nil || IsBinary(data) {
		logging.LogSwallowedError(readErr)
		return nil
	}
	if opts.MaxFiles > 0 && stats.TotalFiles >= opts.MaxFiles {
		stats.Truncated = true
		return errPolyglotStatsMaxFilesReached
	}

	entry, exists := byLangMap[lang]
	if !exists {
		entry = &LanguageSymbolStats{
			Language: lang,
			Kinds:    make(map[string]int),
		}
		byLangMap[lang] = entry
	}

	fileBytes := int64(len(data))
	entry.FilesScanned++
	entry.TotalBytes += fileBytes
	stats.TotalFiles++
	stats.TotalBytes += fileBytes

	if astSupported {
		recordPolyglotASTSymbols(path, data, entry, stats)
	}
	return nil
}

func recordPolyglotASTSymbols(path string, data []byte, entry *LanguageSymbolStats, stats *PolyglotIndexStats) {
	matches, astErr := ASTSearchFile(path, data, SearchOptions{Mode: ModeAST})
	if astErr != nil || len(matches) == 0 {
		return
	}
	entry.FilesWithSymbols++
	entry.SymbolCount += len(matches)
	stats.TotalIndexedFiles++
	stats.TotalSymbols += len(matches)
	for _, m := range matches {
		kind := strings.ToLower(strings.TrimSpace(m.SymbolKind))
		if kind == "" {
			kind = polyglotStatsDefaultKind
		}
		entry.Kinds[kind]++
	}
}

// FormatPolyglotIndexStats renders a deterministic, human-readable summary table
// of polyglot symbol-index coverage telemetry.
func FormatPolyglotIndexStats(stats *PolyglotIndexStats) string {
	if stats == nil {
		return "No polyglot index stats available.\n"
	}

	var b strings.Builder
	overallPct := computeCoveragePct(stats.TotalIndexedFiles, stats.TotalFiles)
	truncNote := ""
	if stats.Truncated {
		truncNote = " [truncated]"
	}

	fmt.Fprintf(
		&b,
		"Polyglot Symbol Index Stats (%s)%s\n",
		stats.Root,
		truncNote,
	)
	fmt.Fprintf(
		&b,
		"Files: %d | Indexed: %d (%.2f%%) | Symbols: %d | Languages: %d | Size: %s | Duration: %dms\n",
		stats.TotalFiles,
		stats.TotalIndexedFiles,
		overallPct,
		stats.TotalSymbols,
		stats.LanguagesDetected,
		formatStatsBytes(stats.TotalBytes),
		stats.DurationMs,
	)

	if len(stats.ByLanguage) == 0 {
		b.WriteString("No recognized source files found.\n")
		return b.String()
	}

	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, polyglotStatsTabPadding, ' ', 0)
	fmt.Fprintln(tw, "LANGUAGE\tFILES\tINDEXED\tSYMBOLS\tCOVERAGE\tSIZE\tKINDS")
	for _, lang := range stats.ByLanguage {
		fmt.Fprintf(
			tw,
			"%s\t%d\t%d\t%d\t%.2f%%\t%s\t%s\n",
			lang.Language,
			lang.FilesScanned,
			lang.FilesWithSymbols,
			lang.SymbolCount,
			lang.CoveragePct,
			formatStatsBytes(lang.TotalBytes),
			formatKindBreakdown(lang.Kinds),
		)
	}
	if flushErr := tw.Flush(); flushErr != nil {
		logging.LogSwallowedError(flushErr)
	}

	return b.String()
}

func classifyStatsLanguage(path string) (lang string, astSupported bool, ok bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" || DefaultIgnoreExtensions[ext] {
		return "", false, false
	}
	if ext == ".go" || isPolyglotASTExt(ext) {
		return languageForExtension(ext), true, true
	}
	return "", false, false
}

func normalizeLanguageFilter(languages []string) map[string]bool {
	if len(languages) == 0 {
		return nil
	}
	filter := make(map[string]bool, len(languages))
	for _, raw := range languages {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			continue
		}
		if alias, ok := polyglotLanguageAliases[norm]; ok {
			norm = alias
		}
		filter[norm] = true
	}
	return filter
}

func shouldSkipStatsFile(d fs.DirEntry) bool {
	name := d.Name()
	if strings.HasSuffix(name, "_cache.json") || strings.HasSuffix(name, ".cache.json") || strings.HasSuffix(name, ".idx") {
		return true
	}
	info, err := d.Info()
	if err != nil {
		return false
	}
	if info.Size() > polyglotStatsMaxFileBytes {
		return true
	}
	if filepath.Ext(name) == "" && info.Mode()&polyglotStatsExecPermMask != 0 {
		return true
	}
	return false
}

func finalizeLanguageStats(byLangMap map[string]*LanguageSymbolStats) []LanguageSymbolStats {
	result := make([]LanguageSymbolStats, 0, len(byLangMap))
	for _, entry := range byLangMap {
		entry.CoveragePct = computeCoveragePct(entry.FilesWithSymbols, entry.FilesScanned)
		result = append(result, *entry)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].SymbolCount != result[j].SymbolCount {
			return result[i].SymbolCount > result[j].SymbolCount
		}
		if result[i].FilesScanned != result[j].FilesScanned {
			return result[i].FilesScanned > result[j].FilesScanned
		}
		return result[i].Language < result[j].Language
	})

	return result
}

func computeCoveragePct(indexed, scanned int) float64 {
	if scanned <= 0 {
		return 0
	}
	raw := (float64(indexed) / float64(scanned)) * polyglotStatsPercentScale
	return math.Round(raw*polyglotStatsRoundFactor) / polyglotStatsRoundFactor
}

func formatStatsBytes(n int64) string {
	switch {
	case n >= int64(polyglotStatsMBDivisor):
		return fmt.Sprintf("%.2f MiB", float64(n)/polyglotStatsMBDivisor)
	case n >= int64(polyglotStatsKBDivisor):
		return fmt.Sprintf("%.2f KiB", float64(n)/polyglotStatsKBDivisor)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatKindBreakdown(kinds map[string]int) string {
	if len(kinds) == 0 {
		return "-"
	}
	type kindCount struct {
		kind  string
		count int
	}
	pairs := make([]kindCount, 0, len(kinds))
	for k, v := range kinds {
		pairs = append(pairs, kindCount{kind: k, count: v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].count != pairs[j].count {
			return pairs[i].count > pairs[j].count
		}
		return pairs[i].kind < pairs[j].kind
	})
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, fmt.Sprintf("%s:%d", p.kind, p.count))
	}
	return strings.Join(parts, ", ")
}
