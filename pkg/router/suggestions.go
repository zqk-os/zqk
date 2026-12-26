package router

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// SeqRuleProcessReadThenSearch detects repeated reads followed by a search command.
	SeqRuleProcessReadThenSearch = "process_reads_then_search"
	// SeqRuleExportEditImport detects export -> edit -> import workflows.
	SeqRuleExportEditImport = "export_edit_import"
	// SeqRuleSnapshotBeforeMutation detects copying/archiving before mutating commands.
	SeqRuleSnapshotBeforeMutation = "snapshot_before_mutation"

	defaultSequenceWindow = 6
)

// SequenceSuggestion describes a detected multi-command sequence observed in
// `.zqk/logs/router_decisions.jsonl` that can be replaced by a single zqk command.
type SequenceSuggestion struct {
	RuleID           string   `json:"rule_id" yaml:"rule_id"`
	Pattern          string   `json:"pattern" yaml:"pattern"`
	ObservedSequence []string `json:"observed_sequence" yaml:"observed_sequence"`
	Occurrences      int      `json:"occurrences" yaml:"occurrences"`
	SuggestedCommand string   `json:"suggested_command" yaml:"suggested_command"`
	Rationale        string   `json:"rationale" yaml:"rationale"`
}

// FallenThroughCommandStat reports a command word that fell through the router
// along with its observed count and suggested zqk equivalent (or "no zqk equivalent").
type FallenThroughCommandStat struct {
	CommandWord      string `json:"command_word" yaml:"command_word"`
	Count            uint64 `json:"count" yaml:"count"`
	SuggestedCommand string `json:"suggested_command" yaml:"suggested_command"`
	RuleID           string `json:"rule_id,omitempty" yaml:"rule_id,omitempty"`
}

// ReadDecisionLog reads all valid DecisionLogEntry records from `.zqk/logs/router_decisions.jsonl`.
func ReadDecisionLog(projectRoot string) ([]DecisionLogEntry, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	logPath := DecisionLogPath(projectRoot)
	f, err := fileutil.OpenFile(logPath, os.O_RDONLY, 0)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	var entries []DecisionLogEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, decisionScannerInitBuf), decisionScannerMaxBufSize)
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
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// AnalyzeDecisionLog reads `.zqk/logs/router_decisions.jsonl` and returns
// deterministic sequence suggestions.
func AnalyzeDecisionLog(projectRoot string) ([]SequenceSuggestion, error) {
	entries, err := ReadDecisionLog(projectRoot)
	if err != nil {
		return nil, err
	}
	return DetectSequenceSuggestions(entries), nil
}

// DetectSequenceSuggestions runs deterministic, reproducible pattern rules over
// observed decision log entries. Identical input logs always produce identical output.
func DetectSequenceSuggestions(entries []DecisionLogEntry) []SequenceSuggestion {
	if len(entries) < 2 {
		return nil
	}

	var suggestions []SequenceSuggestion

	if s, ok := detectReadsThenSearch(entries); ok {
		suggestions = append(suggestions, s)
	}
	if s, ok := detectExportEditImport(entries); ok {
		suggestions = append(suggestions, s)
	}
	if s, ok := detectSnapshotBeforeMutation(entries); ok {
		suggestions = append(suggestions, s)
	}

	sort.Slice(suggestions, func(i, j int) bool {
		if suggestions[i].Occurrences != suggestions[j].Occurrences {
			return suggestions[i].Occurrences > suggestions[j].Occurrences
		}
		return suggestions[i].RuleID < suggestions[j].RuleID
	})
	return suggestions
}

func isReadCommandWord(w string) bool {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "cat", "less", "more", "head", "tail":
		return true
	default:
		return false
	}
}

func isSearchCommandWord(w string) bool {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "grep", "rg", "ripgrep", "egrep", "fgrep", "awk":
		return true
	default:
		return false
	}
}

func isEditCommandWord(w string) bool {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "sed", "perl", "ed", "ex", "vi", "vim", "nano", "edit":
		return true
	default:
		return false
	}
}

func isArchiveOrCopyCommandWord(w string) bool {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "tar", "cp", "rsync", "zip":
		return true
	default:
		return false
	}
}

func isExportCommandEntry(ev DecisionLogEntry) bool {
	w := strings.ToLower(strings.TrimSpace(ev.CommandWord))
	if w == "export" || w == "yq" || w == "jq" {
		return true
	}
	return strings.Contains(strings.ToLower(ev.Reason), "export") || strings.Contains(strings.ToLower(ev.TargetTool), "export")
}

func isImportCommandEntry(ev DecisionLogEntry) bool {
	w := strings.ToLower(strings.TrimSpace(ev.CommandWord))
	if w == "import" || w == "cp" || w == "mv" || w == "tee" {
		return true
	}
	return strings.Contains(strings.ToLower(ev.Reason), "import") || strings.Contains(strings.ToLower(ev.TargetTool), "import")
}

func isMutatingCommandWord(w string) bool {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "sed", "perl", "vi", "vim", "nano", "ed", "tee", "rm", "mv", "patch", "apply":
		return true
	default:
		return false
	}
}

// detectReadsThenSearch identifies >=2 read commands followed by a search command
// within a sliding window, suggesting `zqk query`.
func detectReadsThenSearch(entries []DecisionLogEntry) (SequenceSuggestion, bool) {
	occurrences, firstSeq, i := newSequenceScan()
	for i < len(entries) {
		if !isReadCommandWord(entries[i].CommandWord) {
			i++
			continue
		}
		readCount := 0
		end := i + defaultSequenceWindow
		if end > len(entries) {
			end = len(entries)
		}
		matchedIdx := -1
		seq := make([]string, 0, defaultSequenceWindow)
		for j := i; j < end; j++ {
			w := strings.ToLower(strings.TrimSpace(entries[j].CommandWord))
			if isReadCommandWord(w) {
				readCount++
				seq = append(seq, w)
				continue
			}
			if isSearchCommandWord(w) && readCount >= 2 {
				seq = append(seq, w)
				matchedIdx = j
				break
			}
		}
		if matchedIdx >= 0 {
			occurrences++
			if len(firstSeq) == 0 {
				firstSeq = seq
			}
			i = matchedIdx + 1
		} else {
			i++
		}
	}

	if occurrences == 0 {
		return SequenceSuggestion{}, false
	}
	return SequenceSuggestion{
		RuleID:           SeqRuleProcessReadThenSearch,
		Pattern:          "repeated reads followed by search",
		ObservedSequence: firstSeq,
		Occurrences:      occurrences,
		SuggestedCommand: paths.CLIUsage("query"),
		Rationale:        "Multiple file reads followed by a search can be replaced by a single structured `" + paths.CLIUsage("query") + "`.",
	}, true
}

// detectExportEditImport identifies export -> edit -> import sequences,
// suggesting `zqk object update --field` / `zqk object bulk update`.
func detectExportEditImport(entries []DecisionLogEntry) (SequenceSuggestion, bool) {
	occurrences, firstSeq, i := newSequenceScan()
	for i < len(entries) {
		if !isExportCommandEntry(entries[i]) {
			i++
			continue
		}
		end := i + defaultSequenceWindow
		if end > len(entries) {
			end = len(entries)
		}
		editIdx := -1
		importIdx := -1
		for j := i + 1; j < end; j++ {
			if editIdx < 0 {
				if isEditCommandWord(entries[j].CommandWord) {
					editIdx = j
				}
				continue
			}
			if isImportCommandEntry(entries[j]) {
				importIdx = j
				break
			}
		}
		if editIdx >= 0 && importIdx >= 0 {
			occurrences++
			if len(firstSeq) == 0 {
				firstSeq = []string{
					strings.ToLower(strings.TrimSpace(entries[i].CommandWord)),
					strings.ToLower(strings.TrimSpace(entries[editIdx].CommandWord)),
					strings.ToLower(strings.TrimSpace(entries[importIdx].CommandWord)),
				}
			}
			i = importIdx + 1
		} else {
			i++
		}
	}

	if occurrences == 0 {
		return SequenceSuggestion{}, false
	}
	return SequenceSuggestion{
		RuleID:           SeqRuleExportEditImport,
		Pattern:          "export, edit, then import",
		ObservedSequence: firstSeq,
		Occurrences:      occurrences,
		SuggestedCommand: paths.CLIUsage("object", "update", "--field") + " / " + paths.CLIUsage("object", "bulk", "update"),
		Rationale:        "Exporting, editing, and re-importing objects can be replaced with `" + paths.CLIUsage("object", "update", "--field") + "` or `" + paths.CLIUsage("object", "bulk", "update") + "`.",
	}, true
}

// detectSnapshotBeforeMutation identifies tar/cp/rsync/zip before mutating commands,
// suggesting `zqk system state-commit` + `zqk system state-diff`.
func detectSnapshotBeforeMutation(entries []DecisionLogEntry) (SequenceSuggestion, bool) {
	occurrences, firstSeq, i := newSequenceScan()
	for i < len(entries) {
		if !isArchiveOrCopyCommandWord(entries[i].CommandWord) {
			i++
			continue
		}
		end := i + defaultSequenceWindow
		if end > len(entries) {
			end = len(entries)
		}
		mutIdx := -1
		for j := i + 1; j < end; j++ {
			if isMutatingCommandWord(entries[j].CommandWord) {
				mutIdx = j
				break
			}
		}
		if mutIdx >= 0 {
			occurrences++
			if len(firstSeq) == 0 {
				firstSeq = []string{
					strings.ToLower(strings.TrimSpace(entries[i].CommandWord)),
					strings.ToLower(strings.TrimSpace(entries[mutIdx].CommandWord)),
				}
			}
			i = mutIdx + 1
		} else {
			i++
		}
	}

	if occurrences == 0 {
		return SequenceSuggestion{}, false
	}
	return SequenceSuggestion{
		RuleID:           SeqRuleSnapshotBeforeMutation,
		Pattern:          "copy/archive before changes",
		ObservedSequence: firstSeq,
		Occurrences:      occurrences,
		SuggestedCommand: paths.CLIUsage("system", "state-commit") + " + " + paths.CLIUsage("system", "state-diff"),
		Rationale:        "Archiving or copying state before changes can be replaced by `" + paths.CLIUsage("system", "state-commit") + "` before and `" + paths.CLIUsage("system", "state-diff") + "` after.",
	}, true
}
