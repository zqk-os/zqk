package swarm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var usageLedgerMu sync.Mutex

// UsageRecord captures LLM token consumption and cost telemetry for an agent execution.
type UsageRecord struct {
	Timestamp        string  `json:"timestamp"`
	ExecutionID      string  `json:"execution_id,omitempty"`
	SessionID        string  `json:"session_id,omitempty"`
	TaskID           string  `json:"task_id,omitempty"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	BaseURL          string  `json:"base_url,omitempty"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	Status           string  `json:"status"`
	Error            string  `json:"error,omitempty"`
}

// AppendUsageRecord persists a single UsageRecord as a JSONL entry under
// <projectRoot>/.zqk/state/llm_usage.jsonl.
func AppendUsageRecord(projectRoot string, rec UsageRecord) error {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return errfmt.Errorf("project root is required to persist LLM usage record")
	}
	if strings.TrimSpace(rec.Timestamp) == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if rec.TotalTokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
		rec.TotalTokens = rec.PromptTokens + rec.CompletionTokens
	}

	line, err := json.Marshal(rec)
	if err != nil {
		return errfmt.Newf("marshal LLM usage record").Wrap(err)
	}
	line = append(line, '\n')

	ledgerPath := paths.LLMUsageLedgerPath(root)
	usageLedgerMu.Lock()
	defer usageLedgerMu.Unlock()

	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		return errfmt.Newf("ensure LLM usage ledger directory").Wrap(err)
	}
	f, err := fileutil.OpenAppend(ledgerPath)
	if err != nil {
		return errfmt.Newf("open LLM usage ledger").Wrap(err)
	}
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return errfmt.Newf("write LLM usage record").Wrap(writeErr)
	}
	if closeErr != nil {
		return errfmt.Newf("close LLM usage ledger").Wrap(closeErr)
	}
	return nil
}

// ReadUsageRecords loads all persisted UsageRecord entries from
// <projectRoot>/.zqk/state/llm_usage.jsonl. Returns nil, nil if no ledger exists yet.
func ReadUsageRecords(projectRoot string) ([]UsageRecord, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil, errfmt.Errorf("project root is required to read LLM usage records")
	}
	ledgerPath := paths.LLMUsageLedgerPath(root)
	raw, err := fileutil.ReadFile(ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errfmt.Newf("read LLM usage ledger").Wrap(err)
	}

	var records []UsageRecord
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec UsageRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			return nil, errfmt.Newf("decode LLM usage record").Wrap(err)
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("scan LLM usage ledger").Wrap(err)
	}
	return records, nil
}
