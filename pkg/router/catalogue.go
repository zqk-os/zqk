package router

import (
	"io/fs"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/strutil"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// RuleIDCodeSearch identifies the built-in code search capability rule.
	RuleIDCodeSearch = "code_search"
	// RuleIDProcessStateSnapshot identifies process directory archival/copy rules.
	RuleIDProcessStateSnapshot = "process_state_snapshot"
	// RuleIDProcessObjectRead identifies raw reads of files under .zqk/process.
	RuleIDProcessObjectRead = "process_object_read"
	// RuleIDProcessObjectEdit identifies forbidden direct edits under .zqk/process.
	RuleIDProcessObjectEdit = "process_object_edit"
	// RuleIDDocURLFetch identifies fetching documentation URLs via curl/wget.
	RuleIDDocURLFetch = "doc_url_fetch"
	// RuleIDDocChecksumVerify identifies manual checksum verification of project documents.
	RuleIDDocChecksumVerify = "doc_checksum_verify"
	// RuleIDAgentUsageMetrics identifies custom scripts that count model/token usage.
	RuleIDAgentUsageMetrics = "agent_usage_metrics"

	// NoZQKEquivalent is rendered in router stats when a command word has no matching capability rule.
	NoZQKEquivalent = "no zqk equivalent"

	// ReasonNativeZQKCommand indicates the command is already a zqk invocation.
	ReasonNativeZQKCommand = "native_zqk_command"
)

var processDirScope = filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "process"))

// CapabilityRule declaratively describes an operation zqk already provides so
// the router, CLI explain mode, and stats reports can stay in sync without
// hand-maintained per-project maps.
type CapabilityRule struct {
	ID              string   `json:"id" yaml:"id"`
	ZQKCommand      string   `json:"zqk_command" yaml:"zqk_command"`
	Summary         string   `json:"summary" yaml:"summary"`
	CommandWords    []string `json:"command_words,omitempty" yaml:"command_words,omitempty"`
	PathScopes      []string `json:"path_scopes,omitempty" yaml:"path_scopes,omitempty"`
	RewriteTemplate string   `json:"rewrite_template,omitempty" yaml:"rewrite_template,omitempty"`
	Keywords        []string `json:"keywords,omitempty" yaml:"keywords,omitempty"`
	ForbiddenRaw    bool     `json:"forbidden_raw,omitempty" yaml:"forbidden_raw,omitempty"`
	Rationale       string   `json:"rationale,omitempty" yaml:"rationale,omitempty"`
}

// CatalogueMatch captures the matched CapabilityRule and concrete rewrite for a shell command.
type CatalogueMatch struct {
	Rule             CapabilityRule
	RewrittenCommand string
	Note             string
}

// ExplainResult answers whether a zqk equivalent exists for a shell command or plain-language task.
type ExplainResult struct {
	Query            string           `json:"query" yaml:"query"`
	InputKind        string           `json:"input_kind" yaml:"input_kind"`
	HasEquivalent    bool             `json:"has_equivalent" yaml:"has_equivalent"`
	SuggestedCommand string           `json:"suggested_command,omitempty" yaml:"suggested_command,omitempty"`
	RewriteTemplate  string           `json:"rewrite_template,omitempty" yaml:"rewrite_template,omitempty"`
	ForbiddenRaw     bool             `json:"forbidden_raw,omitempty" yaml:"forbidden_raw,omitempty"`
	Rationale        string           `json:"rationale" yaml:"rationale"`
	MatchedRules     []CapabilityRule `json:"matched_rules,omitempty" yaml:"matched_rules,omitempty"`
	Decision         *RouteDecision   `json:"decision,omitempty" yaml:"decision,omitempty"`
}

// Catalogue holds declarative CapabilityRules used by GradientRouter and CLI diagnostics.
type Catalogue struct {
	mu    sync.RWMutex
	rules []CapabilityRule
	byID  map[string]int
}

// NewCatalogue constructs a Catalogue seeded with the provided rules.
func NewCatalogue(rules ...CapabilityRule) *Catalogue {
	c := &Catalogue{
		byID: make(map[string]int, len(rules)),
	}
	for _, r := range rules {
		c.Register(r)
	}
	return c
}

// DefaultCatalogue returns the built-in declarative capability catalogue covering
// operations zqk already provides.
func DefaultCatalogue() *Catalogue {
	return NewCatalogue(defaultCapabilityRules()...)
}

func defaultCapabilityRules() []CapabilityRule {
	return []CapabilityRule{
		{
			ID:              RuleIDCodeSearch,
			ZQKCommand:      paths.CLIUsage("grep"),
			Summary:         "Token-budgeted trigram and AST code search inside the repository",
			CommandWords:    []string{"grep", "rg", "ripgrep", "egrep", "fgrep", "git grep"},
			PathScopes:      []string{"."},
			RewriteTemplate: paths.CLIUsage("grep", "<pattern>", "[path]"),
			Keywords:        []string{"search", "grep", "code search", "find text", "pattern", "regex", "symbol", "ast"},
			Rationale:       paths.CLIUsage("grep") + " provides token-budgeted trigram and Go AST search over the repository.",
		},
		{
			ID:              RuleIDProcessStateSnapshot,
			ZQKCommand:      paths.CLIUsage("system", "state-commit"),
			Summary:         "Snapshot and checkpoint " + processDirScope + " state before risky changes",
			CommandWords:    []string{"tar", "cp", "rsync", "zip"},
			PathScopes:      []string{processDirScope},
			RewriteTemplate: paths.CLIUsage("system", "state-commit", "-m", `"snapshot before change"`),
			Keywords:        []string{"snapshot", "checkpoint", "backup", "archive", "process state", "risky change", "state-commit", "rollback", "save state"},
			Rationale:       paths.CLIUsage("system", "state-commit") + " creates a versioned snapshot of " + processDirScope + " state that can be diffed with " + paths.CLIUsage("system", "state-diff") + ".",
		},
		{
			ID:              RuleIDProcessObjectEdit,
			ZQKCommand:      paths.CLIUsage("object", "update"),
			Summary:         "Update process objects safely via CLI instead of hand-editing " + processDirScope + " files",
			CommandWords:    []string{"sed", "perl", "ed", "ex", "vi", "vim", "nano", "tee"},
			PathScopes:      []string{processDirScope},
			RewriteTemplate: paths.CLIUsage("object", "update", "<kind>", "<id>", "--field", "<key>=<value>"),
			Keywords:        []string{"edit object", "update object", "modify object", "edit process", "mutate process", "object update", "set field", "bulk update"},
			ForbiddenRaw:    true,
			Rationale:       "Direct edits to " + processDirScope + " files are forbidden; use " + paths.CLIUsage("object", "update") + " to preserve schema validation, audit logging, and state integrity.",
		},
		{
			ID:              RuleIDProcessObjectRead,
			ZQKCommand:      paths.CLIUsage("object", "get"),
			Summary:         "Read structured process objects under " + processDirScope,
			CommandWords:    []string{"cat", "less", "more", "head", "tail"},
			PathScopes:      []string{processDirScope},
			RewriteTemplate: paths.CLIUsage("object", "get", "<kind>", "<id>"),
			Keywords:        []string{"read object", "view object", "inspect object", "get object", "read process", "process file", "object get"},
			Rationale:       paths.CLIUsage("object", "get") + " retrieves validated process objects with structured formatting and field projection.",
		},
		{
			ID:              RuleIDDocURLFetch,
			ZQKCommand:      paths.CLIUsage("io", "fetch"),
			Summary:         "Fetch and cache external documentation URLs through zqk IO",
			CommandWords:    []string{"curl", "wget"},
			RewriteTemplate: paths.CLIUsage("io", "fetch", "<url>"),
			Keywords:        []string{"fetch", "download", "documentation", "docs", "url", "web page", "http", "https", "io fetch"},
			Rationale:       paths.CLIUsage("io", "fetch") + " retrieves documentation URLs with caching, content extraction, and policy compliance.",
		},
		{
			ID:              RuleIDDocChecksumVerify,
			ZQKCommand:      paths.CLIUsage("docman", "verify"),
			Summary:         "Verify checksums and integrity of registered project documents",
			CommandWords:    []string{"shasum", "sha256sum", "sha1sum", "md5sum", "cksum"},
			PathScopes:      []string{"."},
			RewriteTemplate: paths.CLIUsage("docman", "verify", "[path-or-id]"),
			Keywords:        []string{"checksum", "hash", "sha256", "shasum", "verify document", "document integrity", "docman", "verify"},
			Rationale:       paths.CLIUsage("docman", "verify") + " validates registered document checksums against the document manifest.",
		},
		{
			ID:              RuleIDAgentUsageMetrics,
			ZQKCommand:      paths.CLIUsage("agent", "usage"),
			Summary:         "Inspect agent token consumption, model usage, and session cost metrics",
			CommandWords:    []string{"usage", "token-usage", "count-tokens"},
			RewriteTemplate: paths.CLIUsage("agent", "usage"),
			Keywords:        []string{"token", "tokens", "usage", "model usage", "token usage", "agent usage", "cost", "spend", "token count", "quota"},
			Rationale:       paths.CLIUsage("agent", "usage") + " reports recorded model and token utilization without ad-hoc counting scripts.",
		},
	}
}

// specCapabilityContainer reads optional router_capabilities blocks from CLI command spec YAML files.
type specCapabilityContainer struct {
	RouterCapabilities []CapabilityRule `yaml:"router_capabilities"`
}

// LoadCatalogueFromSpecsDir loads the default catalogue and merges any
// router_capabilities declared in YAML files under specsDir.
func LoadCatalogueFromSpecsDir(specsDir string) (*Catalogue, error) {
	cat := DefaultCatalogue()
	if strings.TrimSpace(specsDir) == "" {
		return cat, nil
	}
	if _, err := fileutil.Stat(specsDir); err != nil {
		if fileutil.IsNotExist(err) {
			return cat, nil
		}
		return nil, err
	}

	var specFiles []string
	err := filepath.WalkDir(specsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".yaml" || ext == ".yml" {
			specFiles = append(specFiles, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(specFiles)

	for _, f := range specFiles {
		raw, readErr := fileutil.ReadFile(f)
		if readErr != nil {
			continue
		}
		var container specCapabilityContainer
		if unmarshalErr := yaml.Unmarshal(raw, &container); unmarshalErr != nil {
			continue
		}
		for _, rule := range container.RouterCapabilities {
			if strings.TrimSpace(rule.ID) == "" || strings.TrimSpace(rule.ZQKCommand) == "" {
				continue
			}
			cat.Register(rule)
		}
	}
	return cat, nil
}

// Register adds or updates a CapabilityRule by ID.
func (c *Catalogue) Register(rule CapabilityRule) {
	if c == nil || strings.TrimSpace(rule.ID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = make(map[string]int)
	}
	if idx, exists := c.byID[rule.ID]; exists {
		c.rules[idx] = rule
		return
	}
	c.byID[rule.ID] = len(c.rules)
	c.rules = append(c.rules, rule)
}

// Rules returns a copy of all registered rules in deterministic registration order.
func (c *Catalogue) Rules() []CapabilityRule {
	if c == nil {
		return nil
	}
	return concurrency.WithRLocked(&c.mu, func() []CapabilityRule {
		out := make([]CapabilityRule, len(c.rules))
		copy(out, c.rules)
		return out
	})
}

// RuleByID looks up a CapabilityRule by its identifier.
func (c *Catalogue) RuleByID(id string) (CapabilityRule, bool) {
	if c == nil {
		return CapabilityRule{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	idx, ok := c.byID[id]
	if !ok {
		return CapabilityRule{}, false
	}
	return c.rules[idx], true
}

// MatchCommandWord finds the first capability rule that declares commandWord.
// Used by router stats to map fallen-through command words to zqk equivalents.
func (c *Catalogue) MatchCommandWord(commandWord string) (CapabilityRule, bool) {
	if c == nil {
		return CapabilityRule{}, false
	}
	norm := strings.ToLower(strings.TrimSpace(commandWord))
	if norm == "" {
		return CapabilityRule{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, rule := range c.rules {
		for _, cw := range rule.CommandWords {
			if strings.ToLower(strings.TrimSpace(cw)) == norm {
				return rule, true
			}
		}
	}
	return CapabilityRule{}, false
}

// MatchCommand evaluates a shell command line against the catalogue's non-search
// capability rules, enforcing passthrough for pipelines, zqk commands, and external paths.
func (c *Catalogue) MatchCommand(cmdLine, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if c == nil {
		return nil, "", false
	}
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return nil, ReasonEmptyRequest, false
	}
	if hasUnquotedPipe(trimmed) {
		return nil, ReasonStreamPipeline, false
	}

	tokens := tokenizeCommandLine(trimmed)
	if len(tokens) == 0 {
		return nil, ReasonEmptyRequest, false
	}

	exe, exeIdx := extractCommandExecutable(tokens)
	if exe == "" {
		return nil, "", false
	}
	args := tokens[exeIdx+1:]

	if isNativeZQKCommand(exe) {
		return nil, ReasonNativeZQKCommand, false
	}

	// Check usage/token-counting scripts (either interpreter + script or direct ./script).
	if isUsageCountingCommand(exe, tokens[exeIdx:]) {
		if rule, ok := c.RuleByID(RuleIDAgentUsageMetrics); ok {
			return &CatalogueMatch{
				Rule:             rule,
				RewrittenCommand: rule.ZQKCommand,
				Note:             rule.Rationale,
			}, "", true
		}
	}

	// Evaluate declared rules in order.
	rules := c.Rules()
	for _, rule := range rules {
		switch rule.ID {
		case RuleIDCodeSearch:
			// Handled by the dedicated trigram/AST search interceptor stage.
			continue
		case RuleIDProcessStateSnapshot:
			if match, reason, ok := matchProcessSnapshotRule(rule, exe, args, cwd, projectRoot); ok || reason != "" {
				return match, reason, ok
			}
		case RuleIDProcessObjectEdit:
			if match, reason, ok := matchProcessEditRule(rule, exe, args, cwd, projectRoot); ok || reason != "" {
				return match, reason, ok
			}
		case RuleIDProcessObjectRead:
			if match, reason, ok := matchProcessReadRule(rule, exe, args, cwd, projectRoot); ok || reason != "" {
				return match, reason, ok
			}
		case RuleIDDocURLFetch:
			if match, ok := matchDocURLFetchRule(rule, exe, args); ok {
				return match, "", true
			}
		case RuleIDDocChecksumVerify:
			if match, reason, ok := matchDocChecksumRule(rule, exe, args, cwd, projectRoot); ok || reason != "" {
				return match, reason, ok
			}
		default:
			if match, reason, ok := matchGenericRule(rule, exe, args, cwd, projectRoot); ok || reason != "" {
				return match, reason, ok
			}
		}
	}

	return nil, "", false
}

func matchProcessSnapshotRule(rule CapabilityRule, exe string, args []string, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, "", false
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if targetsProcessScope(arg, cwd, projectRoot) {
			return &CatalogueMatch{
				Rule:             rule,
				RewrittenCommand: rule.RewriteTemplate,
				Note:             rule.Rationale,
			}, "", true
		}
	}
	return nil, "", false
}

func matchProcessEditRule(rule CapabilityRule, exe string, args []string, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, "", false
	}
	// For sed/perl, require in-place flag (-i / --in-place) to classify as direct edit.
	if exe == "sed" || exe == "perl" {
		hasInPlace := false
		for _, arg := range args {
			if arg == "-i" || strings.HasPrefix(arg, "-i") || arg == "--in-place" || strings.HasPrefix(arg, "--in-place=") {
				hasInPlace = true
				break
			}
		}
		if !hasInPlace {
			return nil, "", false
		}
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if targetsProcessScope(arg, cwd, projectRoot) {
			rewritten := buildProcessObjectRewrite(rule.ZQKCommand, arg, true)
			return &CatalogueMatch{
				Rule:             rule,
				RewrittenCommand: rewritten,
				Note:             rule.Rationale,
			}, "", true
		}
	}
	return nil, "", false
}

func matchProcessReadRule(rule CapabilityRule, exe string, args []string, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, "", false
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if targetsProcessScope(arg, cwd, projectRoot) {
			rewritten := buildProcessObjectRewrite(rule.ZQKCommand, arg, false)
			return &CatalogueMatch{
				Rule:             rule,
				RewrittenCommand: rewritten,
				Note:             rule.Rationale,
			}, "", true
		}
	}
	return nil, "", false
}

func matchDocURLFetchRule(rule CapabilityRule, exe string, args []string) (*CatalogueMatch, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, false
	}
	// Do not intercept mutating API calls (POST/PUT/DELETE/PATCH or request body flags).
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-d" || a == "--data" || a == "--data-raw" || a == "--data-binary" || a == "-F" || a == "--form" || a == "-T" || a == "--upload-file" {
			return nil, false
		}
		if (a == "-X" || a == "--request") && i+1 < len(args) {
			method := strings.ToUpper(strings.TrimSpace(args[i+1]))
			if method != "" && method != "GET" && method != "HEAD" {
				return nil, false
			}
		}
	}

	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if isDocumentationURL(arg) {
			return &CatalogueMatch{
				Rule:             rule,
				RewrittenCommand: rule.ZQKCommand + " " + arg,
				Note:             rule.Rationale,
			}, true
		}
	}
	return nil, false
}

func matchDocChecksumRule(rule CapabilityRule, exe string, args []string, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, "", false
	}
	var targetPaths []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		// shasum -a 256 <file>
		if (arg == "-a" || arg == "--algorithm") && i+1 < len(args) {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		targetPaths = append(targetPaths, arg)
	}
	if len(targetPaths) == 0 {
		return nil, "", false
	}
	for _, tp := range targetPaths {
		if isPathOutsideProject(tp, cwd, projectRoot) {
			return nil, ReasonExternalPath, false
		}
	}
	rewritten := rule.ZQKCommand + " " + targetPaths[0]
	return &CatalogueMatch{
		Rule:             rule,
		RewrittenCommand: rewritten,
		Note:             rule.Rationale,
	}, "", true
}

func matchGenericRule(rule CapabilityRule, exe string, args []string, cwd, projectRoot string) (*CatalogueMatch, string, bool) {
	if !ruleHasCommandWord(rule, exe) {
		return nil, "", false
	}
	if len(rule.PathScopes) > 0 {
		matchedScope := false
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if isPathOutsideProject(arg, cwd, projectRoot) {
				return nil, ReasonExternalPath, false
			}
			for _, scope := range rule.PathScopes {
				if scope == "." || matchesScopePrefix(arg, scope, cwd, projectRoot) {
					matchedScope = true
					break
				}
			}
		}
		if !matchedScope {
			return nil, "", false
		}
	}
	rewritten := rule.RewriteTemplate
	if rewritten == "" {
		rewritten = rule.ZQKCommand
	}
	return &CatalogueMatch{
		Rule:             rule,
		RewrittenCommand: rewritten,
		Note:             rule.Rationale,
	}, "", true
}

// ExplainTask scores plain-language task descriptions against the catalogue rules
// and returns deterministic ranked matches.
func (c *Catalogue) ExplainTask(query string) *ExplainResult {
	trimmed := strings.TrimSpace(query)
	res := &ExplainResult{
		Query:     trimmed,
		InputKind: "task",
	}
	if c == nil || trimmed == "" {
		res.Rationale = NoZQKEquivalent
		return res
	}

	lowerQuery := strings.ToLower(trimmed)
	queryTokens := tokenizePlainLanguage(lowerQuery)

	type scoredRule struct {
		rule  CapabilityRule
		score int
	}

	var scored []scoredRule
	for _, rule := range c.Rules() {
		score := scoreRuleForTask(rule, lowerQuery, queryTokens)
		if score > 0 {
			scored = append(scored, scoredRule{rule: rule, score: score})
		}
	}

	if len(scored) == 0 {
		res.HasEquivalent = false
		res.Rationale = "No zqk equivalent found for this task."
		return res
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].rule.ID < scored[j].rule.ID
	})

	top := scored[0].rule
	res.HasEquivalent = true
	res.SuggestedCommand = top.ZQKCommand
	res.RewriteTemplate = top.RewriteTemplate
	res.ForbiddenRaw = top.ForbiddenRaw
	res.Rationale = top.Rationale
	if res.Rationale == "" {
		res.Rationale = top.Summary
	}
	for _, s := range scored {
		// Include top matches within reasonable relevance of the leader.
		if s.score >= scored[0].score/2 && len(res.MatchedRules) < 3 {
			res.MatchedRules = append(res.MatchedRules, s.rule)
		}
	}
	return res
}

func scoreRuleForTask(rule CapabilityRule, lowerQuery string, queryTokens map[string]struct{}) int {
	score := 0
	for _, kw := range rule.Keywords {
		kwLower := strings.ToLower(strings.TrimSpace(kw))
		if kwLower == "" {
			continue
		}
		if strings.Contains(kwLower, " ") {
			if strings.Contains(lowerQuery, kwLower) {
				score += 4
				continue
			}
			// Partial overlap on multi-word keyword phrase.
			parts := strings.Fields(kwLower)
			matchedParts := 0
			for _, p := range parts {
				if _, ok := queryTokens[p]; ok {
					matchedParts++
				}
			}
			if matchedParts == len(parts) && len(parts) > 0 {
				score += 3
			}
			continue
		}
		if _, ok := queryTokens[kwLower]; ok {
			score += 2
		}
	}

	// Bonus if the query explicitly mentions a path scope like .zqk/process.
	for _, ps := range rule.PathScopes {
		if ps != "." && ps != "" && strings.Contains(lowerQuery, strings.ToLower(ps)) {
			score += 3
		}
	}

	// Bonus if the query explicitly names the zqk subcommand words.
	zqkParts := strings.Fields(strings.ToLower(rule.ZQKCommand))
	if len(zqkParts) > 1 {
		sub := strings.Join(zqkParts[1:], " ")
		if strings.Contains(lowerQuery, sub) {
			score += 5
		}
	}

	return score
}

func tokenizePlainLanguage(s string) map[string]struct{} {
	tokens := make(map[string]struct{})
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens[cur.String()] = struct{}{}
			cur.Reset()
		}
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == '/' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func ruleHasCommandWord(rule CapabilityRule, exe string) bool {
	norm := strings.ToLower(strings.TrimSpace(exe))
	for _, cw := range rule.CommandWords {
		if strings.ToLower(strings.TrimSpace(cw)) == norm {
			return true
		}
	}
	return false
}

func isNativeZQKCommand(exe string) bool {
	norm := strings.ToLower(strings.TrimSpace(exe))
	return norm == "zqk" || norm == "zgrep" || strings.HasPrefix(norm, "zqk-")
}

func hasUnquotedPipe(cmdLine string) bool {
	scan := &strutil.CommandLineScanner{}
	for i := 0; i < len(cmdLine); i++ {
		c := cmdLine[i]
		if scan.Escaped {
			scan.Escaped = false
			continue
		}
		if c == '\\' && !scan.InSingleQuote {
			scan.Escaped = true
			continue
		}
		if c == '\'' && !scan.InDoubleQuote {
			scan.InSingleQuote = !scan.InSingleQuote
			continue
		}
		if c == '"' && !scan.InSingleQuote {
			scan.InDoubleQuote = !scan.InDoubleQuote
			continue
		}
		if c == '|' && !scan.InSingleQuote && !scan.InDoubleQuote {
			if i+1 < len(cmdLine) && cmdLine[i+1] == '|' {
				i++
				continue
			}
			return true
		}
	}
	return false
}

func tokenizeCommandLine(cmdLine string) []string {
	scan := &strutil.CommandLineScanner{}

	for i := 0; i < len(cmdLine); i++ {
		c := cmdLine[i]
		if scan.Escaped {
			scan.Current.WriteByte(c)
			scan.Escaped = false
			scan.InToken = true
			continue
		}
		if c == '\\' && !scan.InSingleQuote {
			scan.Escaped = true
			continue
		}
		if c == '\'' && !scan.InDoubleQuote {
			scan.InSingleQuote = !scan.InSingleQuote
			scan.InToken = true
			continue
		}
		if c == '"' && !scan.InSingleQuote {
			scan.InDoubleQuote = !scan.InDoubleQuote
			scan.InToken = true
			continue
		}
		if (c == ' ' || c == '\t' || c == '\n') && !scan.InSingleQuote && !scan.InDoubleQuote {
			if scan.InToken {
				scan.Tokens = append(scan.Tokens, scan.Current.String())
				scan.Current.Reset()
				scan.InToken = false
			}
			continue
		}
		scan.Current.WriteByte(c)
		scan.InToken = true
	}
	if scan.InToken {
		scan.Tokens = append(scan.Tokens, scan.Current.String())
	}
	return scan.Tokens
}

func extractCommandExecutable(tokens []string) (string, int) {
	for i, tok := range tokens {
		if tok == "" {
			continue
		}
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "=") && !strings.HasPrefix(tok, "-") {
			continue
		}
		if tok == "env" || tok == "command" || tok == "exec" || tok == "nohup" {
			continue
		}
		base := filepath.Base(tok)
		if base == "." || base == "/" || base == "" {
			return "", -1
		}
		return strings.ToLower(base), i
	}
	return "", -1
}

func targetsProcessScope(arg, cwd, projectRoot string) bool {
	return matchesScopePrefix(arg, processDirScope, cwd, projectRoot)
}

func matchesScopePrefix(arg, scope, cwd, projectRoot string) bool {
	if arg == "" || scope == "" {
		return false
	}
	cleanSlash := filepath.ToSlash(filepath.Clean(arg))
	scopeSlash := filepath.ToSlash(filepath.Clean(scope))
	if cleanSlash == scopeSlash || strings.HasPrefix(cleanSlash, scopeSlash+"/") || strings.Contains(cleanSlash, "/"+scopeSlash+"/") || strings.HasSuffix(cleanSlash, "/"+scopeSlash) {
		return true
	}
	if projectRoot != "" {
		absTarget := arg
		if !filepath.IsAbs(absTarget) {
			base := cwd
			if base == "" {
				base = projectRoot
			}
			absTarget = filepath.Join(base, absTarget)
		}
		absRoot, err1 := filepath.Abs(projectRoot)
		absT, err2 := filepath.Abs(absTarget)
		if err1 == nil && err2 == nil {
			if rel, err := filepath.Rel(absRoot, absT); err == nil {
				relSlash := filepath.ToSlash(filepath.Clean(rel))
				if relSlash == scopeSlash || strings.HasPrefix(relSlash, scopeSlash+"/") {
					return true
				}
			}
		}
	}
	return false
}

func isPathOutsideProject(arg, cwd, projectRoot string) bool {
	if arg == "" || projectRoot == "" {
		return false
	}
	if strings.HasPrefix(arg, "http://") || strings.HasPrefix(arg, "https://") {
		return false
	}
	if strings.HasPrefix(arg, "~/") || arg == "~" {
		home, err := fileutil.UserHomeDir()
		if err != nil {
			return true
		}
		if arg == "~" {
			arg = home
		} else {
			arg = filepath.Join(home, arg[2:])
		}
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return false
	}
	absTarget := arg
	if !filepath.IsAbs(absTarget) {
		base := cwd
		if base == "" {
			base = absRoot
		}
		absTarget = filepath.Join(base, absTarget)
	}
	absTarget, err = filepath.Abs(absTarget)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(absTarget))
	if err != nil {
		return true
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func buildProcessObjectRewrite(zqkCmd, arg string, isUpdate bool) string {
	slash := filepath.ToSlash(filepath.Clean(arg))
	idx := strings.Index(slash, processDirScope+"/")
	if idx >= 0 {
		rest := slash[idx+len(processDirScope)+1:]
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			kind := parts[0]
			id := strings.TrimSuffix(parts[len(parts)-1], filepath.Ext(parts[len(parts)-1]))
			if kind != "" && id != "" {
				if isUpdate {
					return zqkCmd + " " + kind + " " + id + " --field <key>=<value>"
				}
				return zqkCmd + " " + kind + " " + id
			}
		}
	}
	if isUpdate {
		return zqkCmd + " <kind> <id> --field <key>=<value>"
	}
	return zqkCmd + " <kind> <id>"
}

func isDocumentationURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "0.0.0.0" || host == "::1" {
		return false
	}
	return true
}

func isUsageCountingCommand(exe string, cmdTokens []string) bool {
	interpreters := map[string]bool{
		"python":  true,
		"python3": true,
		"node":    true,
		"ruby":    true,
		"bash":    true,
		"sh":      true,
		"zsh":     true,
		"go":      true,
	}

	joined := strings.ToLower(strings.Join(cmdTokens, " "))
	isDirectScript := len(cmdTokens) > 0 && (strings.HasPrefix(cmdTokens[0], "./") || strings.HasPrefix(cmdTokens[0], "scripts/") || strings.HasSuffix(exe, ".py") || strings.HasSuffix(exe, ".sh") || strings.HasSuffix(exe, ".js") || strings.HasSuffix(exe, ".ts"))
	if !interpreters[exe] && !isDirectScript {
		return false
	}

	usageMarkers := []string{
		"token_usage", "token-usage", "tokens_used", "count_tokens", "count-tokens",
		"model_usage", "model-usage", "agent_usage", "agent-usage",
		"usage_total", "usage-total", "total_usage", "total-usage",
		"usage_report", "usage-report", "token_count", "token-count",
		"llm_usage", "llm-usage", "llm_cost", "token_cost",
	}
	for _, m := range usageMarkers {
		if strings.Contains(joined, m) {
			return true
		}
	}

	// Combination check: "usage" paired with "token" or "model" or "cost" in a script invocation.
	hasUsage := strings.Contains(joined, "usage")
	hasMetric := strings.Contains(joined, "token") || strings.Contains(joined, "model") || strings.Contains(joined, "cost")
	return hasUsage && hasMetric
}
