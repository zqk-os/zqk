package swarm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
)

const (
	// UsageVendorClaudeCode identifies Claude Code JSONL host transcripts.
	UsageVendorClaudeCode = vendorregistry.VendorClaudeCode
	// UsageVendorCursor identifies Cursor host hook attributions.
	UsageVendorCursor = vendorregistry.VendorCursor
	// UsageVendorGrokBuild identifies Grok Build host hook attributions.
	UsageVendorGrokBuild = vendorregistry.VendorGrokBuild

	// UsageScopeMain identifies usage records originating from a host's main session transcript.
	UsageScopeMain = "main"
	// UsageScopeSubagent identifies usage records originating from a nested subagent transcript.
	UsageScopeSubagent = "subagent"
	// UsageScopeDirect identifies usage records emitted directly by `zqk agent execute`.
	UsageScopeDirect = "direct"

	subagentAttributionFileName   = "subagent_attributions.jsonl"
	claudeCodeProviderName        = "anthropic"
	claudeCodeInitialScanBufBytes = 64 * 1024
	claudeCodeMaxScanLineBytes    = 16 * 1024 * 1024 // 16 MiB for large tool outputs/diffs
	attributionTimeMatchWindow    = 5 * time.Minute
)

var (
	subagentAttributionMu sync.Mutex

	reContextHash      = regexp.MustCompile(`(?i)zqk_context_hash:\s*([a-f0-9]{6,64})`)
	reTargetPod        = regexp.MustCompile(`(?i)Target Agent/Pod:\s*([A-Za-z0-9._:/-]+)`)
	reModelRoutingLine = regexp.MustCompile(`(?m)(Model Routing(?:\s*\([^)]*\))?:\s*[^\r\n]+)`)
	rePlanRef          = regexp.MustCompile(`\b(PRI-[A-Za-z0-9][A-Za-z0-9_-]*)\b`)
	reBLIRef           = regexp.MustCompile(`\b(BLI-[A-Za-z0-9][A-Za-z0-9_-]*)\b`)
	reTaskRef          = regexp.MustCompile(`\b(ATK-[A-Za-z0-9][A-Za-z0-9_-]*)\b`)
)

// UsageIngestOptions configures host transcript ingestion into the workspace LLM usage ledger.
type UsageIngestOptions struct {
	ProjectRoot   string
	Vendor        string
	TranscriptDir string
}

// UsageIngestResult summarizes an idempotent host transcript ingestion pass.
type UsageIngestResult struct {
	Vendor                      string  `json:"vendor" yaml:"vendor"`
	TranscriptDir               string  `json:"transcript_dir" yaml:"transcript_dir"`
	LedgerPath                  string  `json:"ledger_path" yaml:"ledger_path"`
	FilesScanned                int     `json:"files_scanned" yaml:"files_scanned"`
	MainFilesScanned            int     `json:"main_files_scanned" yaml:"main_files_scanned"`
	SubagentFilesScanned        int     `json:"subagent_files_scanned" yaml:"subagent_files_scanned"`
	RecordsParsed               int     `json:"records_parsed" yaml:"records_parsed"`
	RecordsIngested             int     `json:"records_ingested" yaml:"records_ingested"`
	SkippedDuplicates           int     `json:"skipped_duplicates" yaml:"skipped_duplicates"`
	MalformedLines              int     `json:"malformed_lines,omitempty" yaml:"malformed_lines,omitempty"`
	AttributedRecords           int     `json:"attributed_records,omitempty" yaml:"attributed_records,omitempty"`
	IngestedPromptTokens        int64   `json:"ingested_prompt_tokens" yaml:"ingested_prompt_tokens"`
	IngestedCompletionTokens    int64   `json:"ingested_completion_tokens" yaml:"ingested_completion_tokens"`
	IngestedCacheCreationTokens int64   `json:"ingested_cache_creation_input_tokens" yaml:"ingested_cache_creation_input_tokens"`
	IngestedCacheReadTokens     int64   `json:"ingested_cache_read_input_tokens" yaml:"ingested_cache_read_input_tokens"`
	IngestedTotalTokens         int64   `json:"ingested_total_tokens" yaml:"ingested_total_tokens"`
	IngestedCostUSD             float64 `json:"ingested_cost_usd,omitempty" yaml:"ingested_cost_usd,omitempty"`
	UnpricedRecords             int     `json:"unpriced_records,omitempty" yaml:"unpriced_records,omitempty"`
}

// SubagentAttributionRecord captures kernel metadata recorded by the pre-subagent hook
// when launching a host subagent so subsequent transcript ingestion can attribute token usage.
type SubagentAttributionRecord struct {
	Timestamp            string `json:"timestamp" yaml:"timestamp"`
	Vendor               string `json:"vendor,omitempty" yaml:"vendor,omitempty"`
	SessionID            string `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	SubagentType         string `json:"subagent_type,omitempty" yaml:"subagent_type,omitempty"`
	Persona              string `json:"persona,omitempty" yaml:"persona,omitempty"`
	ContextHash          string `json:"context_hash,omitempty" yaml:"context_hash,omitempty"`
	KernelObjectID       string `json:"kernel_object_id,omitempty" yaml:"kernel_object_id,omitempty"`
	PlanID               string `json:"plan_id,omitempty" yaml:"plan_id,omitempty"`
	BLIID                string `json:"bli_id,omitempty" yaml:"bli_id,omitempty"`
	TaskID               string `json:"task_id,omitempty" yaml:"task_id,omitempty"`
	ModelTier            string `json:"model_tier,omitempty" yaml:"model_tier,omitempty"`
	ResolvedModelRouting string `json:"resolved_model_routing,omitempty" yaml:"resolved_model_routing,omitempty"`
}

// SubagentAttributionLogPath returns the append-only attribution log path under .zqk/state/.
func SubagentAttributionLogPath(projectRoot string) string {
	return filepath.Join(paths.StateDirPath(projectRoot), subagentAttributionFileName)
}

// AppendSubagentAttribution records a pre-subagent hook attribution event for later usage correlation.
func AppendSubagentAttribution(projectRoot string, rec SubagentAttributionRecord) error {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return errfmt.Errorf("project root is required to persist subagent attribution")
	}
	if strings.TrimSpace(rec.Timestamp) == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return errfmt.Newf("marshal subagent attribution record").Wrap(err)
	}
	line = append(line, '\n')

	logPath := SubagentAttributionLogPath(root)
	subagentAttributionMu.Lock()
	defer subagentAttributionMu.Unlock()

	if err := fileutil.EnsureDir(filepath.Dir(logPath)); err != nil {
		return errfmt.Newf("ensure subagent attribution directory").Wrap(err)
	}
	f, err := fileutil.OpenAppend(logPath)
	if err != nil {
		return errfmt.Newf("open subagent attribution log").Wrap(err)
	}
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return errfmt.Newf("write subagent attribution record").Wrap(writeErr)
	}
	if closeErr != nil {
		return errfmt.Newf("close subagent attribution log").Wrap(closeErr)
	}
	return nil
}

// ReadSubagentAttributions reads recorded pre-subagent hook attributions.
// Missing files return nil, nil; malformed lines are skipped safely.
func ReadSubagentAttributions(projectRoot string) ([]SubagentAttributionRecord, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil, nil
	}
	raw, err := fileutil.ReadFile(SubagentAttributionLogPath(root))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errfmt.Newf("read subagent attribution log").Wrap(err)
	}
	var records []SubagentAttributionRecord
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, usageLedgerInitialScanBufBytes), maxUsageLedgerScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec SubagentAttributionRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("scan subagent attribution log").Wrap(err)
	}
	return records, nil
}

// ExtractKernelAttributionFromText extracts zqk_context_hash, Target Agent/Pod persona,
// and kernel object IDs (PRI-/BLI-/ATK-) from hydrated kernel context or prompt text.
func ExtractKernelAttributionFromText(text string) SubagentAttributionRecord {
	var attr SubagentAttributionRecord
	if strings.TrimSpace(text) == "" {
		return attr
	}
	if m := reContextHash.FindStringSubmatch(text); len(m) > 1 {
		attr.ContextHash = strings.TrimSpace(m[1])
	}
	if m := reTargetPod.FindStringSubmatch(text); len(m) > 1 {
		attr.Persona = strings.TrimSpace(m[1])
	}
	if m := reModelRoutingLine.FindStringSubmatch(text); len(m) > 1 {
		attr.ResolvedModelRouting = strings.TrimSpace(m[1])
		if tier, ok := extractTierFromResolvedModelRouting(attr.ResolvedModelRouting); ok {
			attr.ModelTier = tier
		}
	}
	if m := rePlanRef.FindStringSubmatch(text); len(m) > 1 {
		attr.PlanID = strings.TrimSpace(m[1])
	}
	if m := reBLIRef.FindStringSubmatch(text); len(m) > 1 {
		attr.BLIID = strings.TrimSpace(m[1])
	}
	if m := reTaskRef.FindStringSubmatch(text); len(m) > 1 {
		attr.TaskID = strings.TrimSpace(m[1])
	}
	switch {
	case attr.TaskID != "":
		attr.KernelObjectID = attr.TaskID
	case attr.BLIID != "":
		attr.KernelObjectID = attr.BLIID
	case attr.PlanID != "":
		attr.KernelObjectID = attr.PlanID
	}
	return attr
}

// NormalizeUsageVendor canonicalizes a --vendor flag value for usage ingestion.
func NormalizeUsageVendor(raw string) (string, error) {
	norm := vendorregistry.Normalize(raw)
	if norm == "" {
		return "", errfmt.Errorf("--vendor is required (supported: %s)", UsageVendorClaudeCode)
	}
	if vendorregistry.SupportsUsageIngest(norm) {
		return norm, nil
	}
	return "", errfmt.Errorf("unsupported --vendor %q (supported: %s)", raw, UsageVendorClaudeCode)
}

// ResolveClaudeCodeProjectTranscriptDir resolves Claude Code's per-project JSONL transcript directory
// under ~/.claude/projects/<encoded-project-root>.
func ResolveClaudeCodeProjectTranscriptDir(projectRoot string) (string, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return "", errfmt.Errorf("project root is required to locate Claude Code transcripts")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return "", errfmt.Errorf("could not resolve user home directory; pass --dir <path> explicitly")
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	candidates := []string{absRoot}
	if resolved, rErr := filepath.EvalSymlinks(absRoot); rErr == nil && resolved != absRoot {
		candidates = append(candidates, resolved)
	}

	projectsRoot := filepath.Join(homeDir, ".claude", "projects")
	for _, cand := range candidates {
		encoded := encodeClaudeCodeProjectPath(cand)
		dir := filepath.Join(projectsRoot, encoded)
		if info, statErr := fileutil.Stat(dir); statErr == nil && info.IsDir() {
			return dir, nil
		}
	}

	defaultDir := filepath.Join(projectsRoot, encodeClaudeCodeProjectPath(absRoot))
	return "", errfmt.Errorf("Claude Code transcript directory not found at %s (pass --dir <path> to specify explicitly)", defaultDir)
}

func encodeClaudeCodeProjectPath(projectPath string) string {
	cleaned := filepath.Clean(projectPath)
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// IngestHostUsage parses host agent transcripts (e.g., Claude Code main and subagent JSONL files)
// and idempotently appends deduplicated UsageRecord entries (keyed by message.id) to the workspace ledger.
func IngestHostUsage(opts UsageIngestOptions) (UsageIngestResult, error) {
	root := strings.TrimSpace(opts.ProjectRoot)
	if root == "" {
		return UsageIngestResult{}, errfmt.Errorf("project root is required to ingest host usage")
	}

	vendor, err := NormalizeUsageVendor(opts.Vendor)
	if err != nil {
		return UsageIngestResult{}, err
	}

	transcriptDir := strings.TrimSpace(opts.TranscriptDir)
	if transcriptDir == "" {
		transcriptDir, err = ResolveClaudeCodeProjectTranscriptDir(root)
		if err != nil {
			return UsageIngestResult{}, err
		}
	}

	info, err := fileutil.Stat(transcriptDir)
	if err != nil {
		return UsageIngestResult{}, errfmt.Newf("stat transcript directory %q", transcriptDir).Wrap(err)
	}
	if !info.IsDir() {
		return UsageIngestResult{}, errfmt.Errorf("transcript path %q is not a directory", transcriptDir)
	}

	attributions, attrErr := ReadSubagentAttributions(root)
	if attrErr != nil {
		logging.LogSwallowedError(attrErr)
	}

	pricingTable, err := LoadModelPricingTable(root)
	if err != nil {
		return UsageIngestResult{}, err
	}

	scanRes, err := scanClaudeCodeTranscriptDir(transcriptDir, attributions)
	if err != nil {
		return UsageIngestResult{}, err
	}

	ledgerPath := paths.LLMUsageLedgerPath(root)
	res := UsageIngestResult{
		Vendor:               vendor,
		TranscriptDir:        transcriptDir,
		LedgerPath:           ledgerPath,
		FilesScanned:         scanRes.filesScanned,
		MainFilesScanned:     scanRes.mainFilesScanned,
		SubagentFilesScanned: scanRes.subagentFilesScanned,
		RecordsParsed:        len(scanRes.records),
		MalformedLines:       scanRes.malformedLines,
	}

	if err := appendIngestedUsageRecords(ledgerPath, scanRes.records, pricingTable, &res); err != nil {
		return UsageIngestResult{}, err
	}
	return res, nil
}

func appendIngestedUsageRecords(ledgerPath string, records []UsageRecord, pricingTable *ModelPricingTable, res *UsageIngestResult) error {
	usageLedgerMu.Lock()
	defer usageLedgerMu.Unlock()

	seenMessageIDs, err := loadExistingUsageMessageIDs(ledgerPath)
	if err != nil {
		return err
	}

	toAppend := make([]UsageRecord, 0, len(records))
	for _, rec := range records {
		msgID := strings.TrimSpace(rec.MessageID)
		if msgID != "" {
			if _, exists := seenMessageIDs[msgID]; exists {
				res.SkippedDuplicates++
				continue
			}
			seenMessageIDs[msgID] = struct{}{}
		}
		pricingTable.PriceRecord(&rec)
		toAppend = append(toAppend, rec)
	}

	if len(toAppend) > 0 {
		if err := appendUsageRecordsLocked(ledgerPath, toAppend); err != nil {
			return err
		}
	}

	for _, rec := range toAppend {
		totalTokens := recordTotalTokens(rec)
		res.RecordsIngested++
		res.IngestedPromptTokens += int64(rec.PromptTokens)
		res.IngestedCompletionTokens += int64(rec.CompletionTokens)
		res.IngestedCacheCreationTokens += int64(rec.CacheCreationTokens)
		res.IngestedCacheReadTokens += int64(rec.CacheReadTokens)
		res.IngestedTotalTokens += int64(totalTokens)
		res.IngestedCostUSD += rec.CostUSD
		if isUsageRecordUnpriced(rec, totalTokens) {
			res.UnpricedRecords++
		}
		if rec.ContextHash != "" || rec.KernelObjectID != "" || rec.Persona != "" {
			res.AttributedRecords++
		}
	}
	res.IngestedCostUSD = roundCostUSD(res.IngestedCostUSD)
	return nil
}

func loadExistingUsageMessageIDs(ledgerPath string) (map[string]struct{}, error) {
	seen := make(map[string]struct{})
	raw, err := fileutil.ReadFile(ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return seen, nil
		}
		return nil, errfmt.Newf("read LLM usage ledger for deduplication").Wrap(err)
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, usageLedgerInitialScanBufBytes), maxUsageLedgerScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec struct {
			MessageID   string `json:"message_id"`
			ExecutionID string `json:"execution_id"`
		}
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		if id := strings.TrimSpace(rec.MessageID); id != "" {
			seen[id] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("scan LLM usage ledger for deduplication").Wrap(err)
	}
	return seen, nil
}

func appendUsageRecordsLocked(ledgerPath string, records []UsageRecord) error {
	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		return errfmt.Newf("ensure LLM usage ledger directory").Wrap(err)
	}
	f, err := fileutil.OpenAppend(ledgerPath)
	if err != nil {
		return errfmt.Newf("open LLM usage ledger").Wrap(err)
	}

	var buf bytes.Buffer
	for _, rec := range records {
		line, mErr := json.Marshal(rec)
		if mErr != nil {
			if closeErr := f.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
			return errfmt.Newf("marshal ingested usage record").Wrap(mErr)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

	_, writeErr := f.Write(buf.Bytes())
	closeErr := f.Close()
	if writeErr != nil {
		return errfmt.Newf("write ingested usage records").Wrap(writeErr)
	}
	if closeErr != nil {
		return errfmt.Newf("close LLM usage ledger").Wrap(closeErr)
	}
	return nil
}

type claudeCodeScanResult struct {
	records              []UsageRecord
	filesScanned         int
	mainFilesScanned     int
	subagentFilesScanned int
	malformedLines       int
}

type claudeCodeJSONLLine struct {
	Type        string             `json:"type"`
	SessionID   string             `json:"sessionId"`
	Timestamp   string             `json:"timestamp"`
	IsSidechain bool               `json:"isSidechain"`
	AgentID     string             `json:"agentId"`
	Message     *claudeCodeMessage `json:"message"`
}

type claudeCodeMessage struct {
	ID      string               `json:"id"`
	Role    string               `json:"role"`
	Model   string               `json:"model"`
	Content json.RawMessage      `json:"content"`
	Usage   *claudeCodeUsageData `json:"usage"`
}

type claudeCodeUsageData struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

type claudeCodeSubagentMeta struct {
	AgentType    string `json:"agentType"`
	AgentTypeSnk string `json:"agent_type"`
	SubagentType string `json:"subagent_type"`
	Persona      string `json:"persona"`
	Description  string `json:"description"`
}

func scanClaudeCodeTranscriptDir(rootDir string, attributions []SubagentAttributionRecord) (claudeCodeScanResult, error) {
	var res claudeCodeScanResult
	var jsonlFiles []string

	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			jsonlFiles = append(jsonlFiles, path)
		}
		return nil
	})
	if err != nil {
		return res, errfmt.Newf("walk Claude Code transcript directory %q", rootDir).Wrap(err)
	}
	sort.Strings(jsonlFiles)

	deduped := make(map[string]UsageRecord)
	for _, filePath := range jsonlFiles {
		isSubagent := isSubagentTranscriptPath(rootDir, filePath)
		res.filesScanned++
		if isSubagent {
			res.subagentFilesScanned++
		} else {
			res.mainFilesScanned++
		}

		fileRecs, malformed, pErr := parseClaudeCodeTranscriptFile(filePath, isSubagent, attributions)
		if pErr != nil {
			continue
		}
		res.malformedLines += malformed
		for _, rec := range fileRecs {
			mergeClaudeCodeUsageRecord(deduped, rec)
		}
	}

	records := make([]UsageRecord, 0, len(deduped))
	for _, rec := range deduped {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Timestamp != records[j].Timestamp {
			return records[i].Timestamp < records[j].Timestamp
		}
		return records[i].MessageID < records[j].MessageID
	})
	res.records = records
	return res, nil
}

func isSubagentTranscriptPath(rootDir, filePath string) bool {
	rel, err := filepath.Rel(rootDir, filePath)
	if err != nil {
		rel = filePath
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts[:max(0, len(parts)-1)] {
		if strings.EqualFold(part, "subagents") {
			return true
		}
	}
	return false
}

func readClaudeCodeSubagentMeta(jsonlPath string) (agentType, persona string) {
	metaPath := strings.TrimSuffix(jsonlPath, filepath.Ext(jsonlPath)) + ".meta.json"
	raw, err := fileutil.ReadFile(metaPath)
	if err != nil {
		return "", ""
	}
	var meta claudeCodeSubagentMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", ""
	}
	for _, cand := range []string{meta.AgentType, meta.AgentTypeSnk, meta.SubagentType} {
		if s := strings.TrimSpace(cand); s != "" {
			agentType = s
			break
		}
	}
	persona = strings.TrimSpace(meta.Persona)
	return agentType, persona
}

func parseClaudeCodeTranscriptFile(filePath string, isSubagentPath bool, attributions []SubagentAttributionRecord) ([]UsageRecord, int, error) {
	f, err := fileutil.Open(filePath)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	metaAgentType, metaPersona := "", ""
	if isSubagentPath {
		metaAgentType, metaPersona = readClaudeCodeSubagentMeta(filePath)
	}

	fallbackSessionID := inferSessionIDFromPath(filePath, isSubagentPath)
	var fileSessionID string
	var earliestTS time.Time
	var fileAttr SubagentAttributionRecord

	perFileDedup := make(map[string]UsageRecord)
	malformed := 0

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, claudeCodeInitialScanBufBytes), claudeCodeMaxScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var line claudeCodeJSONLLine
		if err := json.Unmarshal([]byte(trimmed), &line); err != nil {
			malformed++
			continue
		}

		if fileSessionID == "" && strings.TrimSpace(line.SessionID) != "" {
			fileSessionID = strings.TrimSpace(line.SessionID)
		}
		if ts, ok := parseUsageTimestamp(line.Timestamp); ok {
			if earliestTS.IsZero() || ts.Before(earliestTS) {
				earliestTS = ts
			}
		}

		// Inspect user/system prompts for embedded ZQK kernel attribution metadata.
		if line.Message != nil && len(line.Message.Content) > 0 && strings.EqualFold(line.Type, "user") {
			if extracted := ExtractKernelAttributionFromText(extractRawTextFromContent(line.Message.Content)); hasAttribution(extracted) {
				mergeAttribution(&fileAttr, extracted)
			}
		}

		if rec, ok := buildClaudeCodeUsageRecord(&line, isSubagentPath, fileSessionID, fallbackSessionID, metaAgentType, metaPersona); ok {
			mergeClaudeCodeUsageRecord(perFileDedup, rec)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, malformed, err
	}

	if fileSessionID == "" {
		fileSessionID = fallbackSessionID
	}

	// Correlate with pre-subagent hook attribution log when available.
	if isSubagentPath {
		if matched, ok := matchSubagentAttribution(attributions, fileSessionID, metaAgentType, earliestTS); ok {
			mergeAttribution(&fileAttr, matched)
		}
	}

	out := make([]UsageRecord, 0, len(perFileDedup))
	for _, rec := range perFileDedup {
		applyAttributionToRecord(&rec, fileAttr)
		out = append(out, rec)
	}
	return out, malformed, nil
}

func buildClaudeCodeUsageRecord(line *claudeCodeJSONLLine, isSubagentPath bool, fileSessionID, fallbackSessionID, metaAgentType, metaPersona string) (UsageRecord, bool) {
	if !strings.EqualFold(line.Type, "assistant") || line.Message == nil || line.Message.Usage == nil {
		return UsageRecord{}, false
	}
	msgID := strings.TrimSpace(line.Message.ID)
	if msgID == "" {
		return UsageRecord{}, false
	}

	u := line.Message.Usage
	totalTokens := u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
	if totalTokens <= 0 {
		return UsageRecord{}, false
	}

	scope := UsageScopeMain
	if isSubagentPath || line.IsSidechain || strings.TrimSpace(line.AgentID) != "" {
		scope = UsageScopeSubagent
	}

	tsStr := strings.TrimSpace(line.Timestamp)
	day := ""
	if ts, ok := parseUsageTimestamp(tsStr); ok {
		day = ts.UTC().Format("2006-01-02")
	}

	sessionID := strings.TrimSpace(line.SessionID)
	if sessionID == "" {
		sessionID = fileSessionID
	}
	if sessionID == "" {
		sessionID = fallbackSessionID
	}

	return UsageRecord{
		Timestamp:           tsStr,
		ExecutionID:         msgID,
		MessageID:           msgID,
		Day:                 day,
		SessionID:           sessionID,
		Scope:               scope,
		AgentType:           metaAgentType,
		Persona:             metaPersona,
		Vendor:              UsageVendorClaudeCode,
		Provider:            claudeCodeProviderName,
		Model:               strings.TrimSpace(line.Message.Model),
		PromptTokens:        u.InputTokens,
		CompletionTokens:    u.OutputTokens,
		CacheCreationTokens: u.CacheCreationInputTokens,
		CacheReadTokens:     u.CacheReadInputTokens,
		TotalTokens:         totalTokens,
		Status:              "success",
	}, true
}

func mergeClaudeCodeUsageRecord(dest map[string]UsageRecord, candidate UsageRecord) {
	existing, ok := dest[candidate.MessageID]
	if !ok {
		dest[candidate.MessageID] = candidate
		return
	}
	// Prefer the record with higher output_tokens (finalized streaming chunk) or higher total tokens.
	if candidate.CompletionTokens > existing.CompletionTokens ||
		(candidate.CompletionTokens == existing.CompletionTokens && candidate.TotalTokens >= existing.TotalTokens) {
		if candidate.AgentType == "" {
			candidate.AgentType = existing.AgentType
		}
		if candidate.Persona == "" {
			candidate.Persona = existing.Persona
		}
		if candidate.ContextHash == "" {
			candidate.ContextHash = existing.ContextHash
		}
		if candidate.KernelObjectID == "" {
			candidate.KernelObjectID = existing.KernelObjectID
		}
		if candidate.ModelTier == "" {
			candidate.ModelTier = existing.ModelTier
		}
		if candidate.ResolvedModelRouting == "" {
			candidate.ResolvedModelRouting = existing.ResolvedModelRouting
		}
		dest[candidate.MessageID] = candidate
	}
}

func inferSessionIDFromPath(filePath string, isSubagent bool) string {
	if isSubagent {
		// Expected layout: .../<session-id>/subagents/<agent-id>.jsonl
		parent := filepath.Dir(filePath)
		if strings.EqualFold(filepath.Base(parent), "subagents") {
			grandparent := filepath.Base(filepath.Dir(parent))
			if grandparent != "" && grandparent != "." && grandparent != string(filepath.Separator) {
				return grandparent
			}
		}
	}
	base := filepath.Base(filePath)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func extractRawTextFromContent(raw json.RawMessage) string {
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return asStr
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var b strings.Builder
		for _, blk := range blocks {
			if blk.Text != "" {
				b.WriteString(blk.Text)
				b.WriteByte('\n')
			}
		}
		return b.String()
	}
	return ""
}

func hasAttribution(a SubagentAttributionRecord) bool {
	return a.ContextHash != "" || a.Persona != "" || a.KernelObjectID != "" || a.PlanID != "" || a.BLIID != "" || a.TaskID != "" || a.ModelTier != "" || a.ResolvedModelRouting != ""
}

func mergeAttribution(dst *SubagentAttributionRecord, src SubagentAttributionRecord) {
	if dst.ContextHash == "" {
		dst.ContextHash = src.ContextHash
	}
	if dst.Persona == "" {
		dst.Persona = src.Persona
	}
	if dst.SubagentType == "" {
		dst.SubagentType = src.SubagentType
	}
	if dst.KernelObjectID == "" {
		dst.KernelObjectID = src.KernelObjectID
	}
	if dst.PlanID == "" {
		dst.PlanID = src.PlanID
	}
	if dst.BLIID == "" {
		dst.BLIID = src.BLIID
	}
	if dst.TaskID == "" {
		dst.TaskID = src.TaskID
	}
	if dst.ModelTier == "" {
		dst.ModelTier = src.ModelTier
	}
	if dst.ResolvedModelRouting == "" {
		dst.ResolvedModelRouting = src.ResolvedModelRouting
	}
}

func applyAttributionToRecord(rec *UsageRecord, attr SubagentAttributionRecord) {
	if rec.ContextHash == "" {
		rec.ContextHash = attr.ContextHash
	}
	if rec.Persona == "" {
		rec.Persona = attr.Persona
	}
	if rec.AgentType == "" {
		rec.AgentType = attr.SubagentType
	}
	if rec.KernelObjectID == "" {
		rec.KernelObjectID = attr.KernelObjectID
	}
	if rec.PlanID == "" {
		rec.PlanID = attr.PlanID
	}
	if rec.BLIID == "" {
		rec.BLIID = attr.BLIID
	}
	if rec.TaskID == "" {
		rec.TaskID = attr.TaskID
	}
	if rec.ModelTier == "" {
		rec.ModelTier = attr.ModelTier
	}
	if rec.ResolvedModelRouting == "" {
		rec.ResolvedModelRouting = attr.ResolvedModelRouting
	}
}

func matchSubagentAttribution(attributions []SubagentAttributionRecord, sessionID, agentType string, fileTS time.Time) (SubagentAttributionRecord, bool) {
	if len(attributions) == 0 {
		return SubagentAttributionRecord{}, false
	}
	var best SubagentAttributionRecord
	bestScore := -1
	bestDelta := time.Duration(1<<63 - 1)

	for _, attr := range attributions {
		if sessionID != "" && attr.SessionID != "" && !strings.EqualFold(attr.SessionID, sessionID) {
			continue
		}
		score := 0
		if sessionID != "" && strings.EqualFold(attr.SessionID, sessionID) {
			score += 2
		}
		if agentType != "" && attr.SubagentType != "" {
			if strings.EqualFold(attr.SubagentType, agentType) {
				score += 2
			} else {
				continue
			}
		}
		if score == 0 {
			continue
		}

		delta := time.Duration(0)
		if !fileTS.IsZero() {
			if attrTS, ok := parseUsageTimestamp(attr.Timestamp); ok {
				delta = fileTS.Sub(attrTS)
				if delta < 0 {
					delta = -delta
				}
				if delta > attributionTimeMatchWindow {
					continue
				}
			}
		}
		if score > bestScore || (score == bestScore && delta < bestDelta) {
			best = attr
			bestScore = score
			bestDelta = delta
		}
	}
	return best, bestScore > 0
}
