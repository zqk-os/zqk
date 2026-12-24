package router

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	decisionLogRelFile        = "router_decisions.jsonl"
	decisionScannerInitBuf    = 64 * 1024
	decisionScannerMaxBufSize = 2 * 1024 * 1024
)

var decisionLogMu sync.Mutex

// DecisionLogEntry records a single router/pre-command decision using only the
// command word (never arguments) so router stats can report redirections safely.
type DecisionLogEntry struct {
	Timestamp   string `json:"timestamp"`
	CommandWord string `json:"command_word"`
	Action      string `json:"action"`
	TargetTool  string `json:"target_tool,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// ExtractCommandWord returns the first executable command word from commandLine,
// stripping leading environment assignments and directory prefixes.
// Arguments are never included.
func ExtractCommandWord(commandLine string) string {
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		return ""
	}
	fields := strings.Fields(trimmed)
	for _, tok := range fields {
		if tok == "" {
			continue
		}
		// Skip leading shell wrappers / env assignments (e.g. FOO=bar, env).
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "=") && !strings.HasPrefix(tok, "-") {
			continue
		}
		if tok == "env" || tok == "command" || tok == "exec" || tok == "nohup" {
			continue
		}
		tok = strings.Trim(tok, `"'`)
		if tok == "" {
			continue
		}
		base := filepath.Base(tok)
		if base == "." || base == "/" || base == "" {
			return ""
		}
		return base
	}
	return ""
}

// DecisionLogPath returns the project-scoped JSONL path for router decision telemetry.
func DecisionLogPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, decisionLogRelFile)
}

// RecordDecision appends a command-word-only decision entry to `.zqk/logs/router_decisions.jsonl`.
func RecordDecision(projectRoot string, entry DecisionLogEntry) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	// Enforce command-word-only invariant: never persist arguments.
	entry.CommandWord = ExtractCommandWord(entry.CommandWord)
	if entry.CommandWord == "" {
		entry.CommandWord = "unknown"
	}

	return fileutil.WithJSONLine(DecisionLogPath(projectRoot), entry, func(lineBuf []byte) error {

		decisionLogMu.Lock()
		defer decisionLogMu.Unlock()

		f, err := fileutil.OpenFile(DecisionLogPath(projectRoot), os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm644)
		if err != nil {
			return err
		}
		return fileutil.WriteAndClose(f, lineBuf)
	})
}

// SummarizeDecisions aggregates persisted router decisions from `.zqk/logs/router_decisions.jsonl`
// into a RouterStats snapshot.
func SummarizeDecisions(projectRoot string) (RouterStats, error) {
	stats := RouterStats{
		ModelRequestsByTier: map[ModelTier]uint64{
			TierFast:     0,
			TierStandard: 0,
			TierHeavy:    0,
			TierLocal:    0,
		},
		RoutesChosen:  make(map[string]uint64),
		BypassReasons: make(map[string]uint64),
	}
	if strings.TrimSpace(projectRoot) == "" {
		return stats, nil
	}
	logPath := DecisionLogPath(projectRoot)
	f, err := fileutil.OpenFile(logPath, os.O_RDONLY, 0)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return stats, nil
		}
		return stats, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, decisionScannerInitBuf), decisionScannerMaxBufSize)
	var entries []DecisionLogEntry
	fallenThroughCounts := make(map[string]uint64)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev DecisionLogEntry
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		entries = append(entries, ev)
		stats.RouteRequestsTotal++
		stats.ToolCallsTotal++
		switch ev.Action {
		case ActionIntercept:
			stats.ToolCallsIntercepted++
		case ActionPassthrough:
			stats.ToolCallsPassthrough++
		case ActionFallback:
			stats.ToolCallsPassthrough++
			stats.FallbackEventsTotal++
		}
		if ev.TargetTool != "" {
			stats.RoutesChosen[ev.TargetTool]++
		}
		if ev.Action != ActionIntercept && ev.Reason != "" {
			stats.BypassReasons[ev.Reason]++
		}
		if ev.CommandWord != "" {
			if stats.CommandWords == nil {
				stats.CommandWords = make(map[string]uint64)
			}
			stats.CommandWords[ev.CommandWord]++
			if ev.Action == ActionFallback && !isNativeZQKCommand(ev.CommandWord) {
				fallenThroughCounts[ev.CommandWord]++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return stats, err
	}

	if len(fallenThroughCounts) > 0 {
		stats.FallenThroughCommands = buildFallenThroughStats(fallenThroughCounts)
	}

	if seqs := DetectSequenceSuggestions(entries); len(seqs) > 0 {
		stats.SequenceSuggestions = seqs
	}

	return stats, nil
}

func buildFallenThroughStats(fallenThroughCounts map[string]uint64) []FallenThroughCommandStat {
	cat := DefaultCatalogue()
	fallen := make([]FallenThroughCommandStat, 0, len(fallenThroughCounts))
	for word, count := range fallenThroughCounts {
		item := FallenThroughCommandStat{
			CommandWord:      word,
			Count:            count,
			SuggestedCommand: NoZQKEquivalent,
		}
		if rule, ok := cat.MatchCommandWord(word); ok {
			item.SuggestedCommand = rule.ZQKCommand
			item.RuleID = rule.ID
		}
		fallen = append(fallen, item)
	}
	sort.Slice(fallen, func(i, j int) bool {
		if fallen[i].Count != fallen[j].Count {
			return fallen[i].Count > fallen[j].Count
		}
		return fallen[i].CommandWord < fallen[j].CommandWord
	})
	return fallen
}
