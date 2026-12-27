package configsync

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	// AnnotationTimeoutClass marks a Cobra command's timeout requirement class
	// ("model", "network", or "long_scan").
	AnnotationTimeoutClass = "zqk.timeout_class"
	// AnnotationRequiresTimeoutRule marks a Cobra command as requiring an explicit
	// timeout rule or built-in timeout fallback when set to "true".
	AnnotationRequiresTimeoutRule = "zqk.requires_timeout_rule"
)

// DefaultRequiredTimeoutCommands returns the declared policy list of commands
// that wait on a model, network call, or long scan and therefore must have either
// a rule in config/command_timeouts.yaml or a compiled-in default in pkg/cli.
func DefaultRequiredTimeoutCommands() []string {
	return []string{
		"agent execute",
		"agent cap wait",
		"agent orchestrate",
		"agent sync-loop",
		"agent boot",
		"agent prepare-context",
		"agent launch",
		"ops level-up",
		"observer populate",
		"eval llm-scrutiny",
		"system check",
		"system align",
		"system doctor",
		"ci release-preflight",
		"test run",
		"test discover",
		"mcp doctor",
	}
}

// CommandTimeoutsValidator validates config/command_timeouts.yaml against the
// live Cobra command tree and pkg/cli built-in timeout rules.
type CommandTimeoutsValidator struct {
	rootCmd          *cobra.Command
	requiredCommands []string
	requireFile      bool
}

// NewCommandTimeoutsValidator constructs a CommandTimeoutsValidator.
func NewCommandTimeoutsValidator(rootCmd *cobra.Command, requiredCommands []string, requireFile bool) *CommandTimeoutsValidator {
	req := requiredCommands
	if req == nil {
		req = DefaultRequiredTimeoutCommands()
	}
	return &CommandTimeoutsValidator{
		rootCmd:          rootCmd,
		requiredCommands: req,
		requireFile:      requireFile,
	}
}

func (v *CommandTimeoutsValidator) Name() string {
	return "command_timeouts"
}

func (v *CommandTimeoutsValidator) ConfigSource() string {
	return filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile)
}

func (v *CommandTimeoutsValidator) TruthSource() string {
	return "cobra command tree + pkg/cli builtinCommandTimeoutRules"
}

type parsedTimeoutRule struct {
	pattern string
	line    int
}

// Validate checks config/command_timeouts.yaml for orphan patterns, shadowed or
// duplicate patterns, and missing rules for model/network/long-scan commands.
func (v *CommandTimeoutsValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	relPath := filepath.ToSlash(filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile))
	data, missingFindings, err := readConfigOrMissing(projectRoot, relPath, v.Name(), "command timeout configuration", v.requireFile)
	if err != nil || data == nil {
		return missingFindings, err
	}

	rules, err := parseTimeoutRulesWithLines(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}

	findings := v.findShadowedOrDuplicateRules(relPath, rules)
	if v.rootCmd == nil {
		return findings, nil
	}

	cmdEntries := collectCommandTreeEntries(v.rootCmd)
	findings = append(findings, v.findOrphanTimeoutRules(relPath, rules, cmdEntries)...)
	findings = append(findings, v.findMissingRequiredTimeoutRules(relPath, rules, cmdEntries)...)
	return findings, nil
}

func (v *CommandTimeoutsValidator) findShadowedOrDuplicateRules(relPath string, rules []parsedTimeoutRule) []Finding {
	var findings []Finding
	for j := 0; j < len(rules); j++ {
		pat := rules[j].pattern
		if pat == "" {
			continue
		}
		for i := 0; i < j; i++ {
			earlier := rules[i].pattern
			if earlier == "" {
				continue
			}
			if earlier == pat {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					File:      relPath,
					Line:      rules[j].line,
					Entry:     pat,
					Message:   fmt.Sprintf("duplicate timeout rule pattern %q (already defined at line %d)", pat, rules[i].line),
					Severity:  SeverityError,
				})
				break
			}
			if strings.Contains(pat, earlier) {
				findings = append(findings, Finding{
					Validator: v.Name(),
					Kind:      FindingShadowed,
					File:      relPath,
					Line:      rules[j].line,
					Entry:     pat,
					Message:   fmt.Sprintf("timeout rule pattern %q is shadowed by earlier substring pattern %q at line %d", pat, earlier, rules[i].line),
					Severity:  SeverityError,
				})
				break
			}
		}
	}
	return findings
}

func (v *CommandTimeoutsValidator) findOrphanTimeoutRules(relPath string, rules []parsedTimeoutRule, cmdEntries []commandTreeEntry) []Finding {
	var findings []Finding
	for _, rule := range rules {
		if rule.pattern == "" || patternMatchesAnyCommand(rule.pattern, cmdEntries) {
			continue
		}
		findings = append(findings, Finding{
			Validator: v.Name(),
			Kind:      FindingOrphan,
			File:      relPath,
			Line:      rule.line,
			Entry:     rule.pattern,
			Message:   fmt.Sprintf("timeout rule pattern %q matches no command in the live CLI command tree", rule.pattern),
			Severity:  SeverityError,
		})
	}
	return findings
}

func (v *CommandTimeoutsValidator) findMissingRequiredTimeoutRules(relPath string, rules []parsedTimeoutRule, cmdEntries []commandTreeEntry) []Finding {
	builtinPatterns := clipkg.BuiltinCommandTimeoutPatterns()
	requiredSet := make(map[string]string) // normalized command path -> reason
	for _, req := range v.requiredCommands {
		if trimmed := strings.TrimSpace(req); trimmed != "" {
			requiredSet[trimmed] = "declared model/network/long-scan policy"
		}
	}
	cmdPathSet := make(map[string]bool, len(cmdEntries))
	for _, entry := range cmdEntries {
		cmdPathSet[entry.path] = true
		if entry.timeoutClass != "" {
			requiredSet[entry.path] = fmt.Sprintf("command annotation %s=%s", AnnotationTimeoutClass, entry.timeoutClass)
		}
	}

	sortedRequired := make([]string, 0, len(requiredSet))
	for cmdPath := range requiredSet {
		if cmdPathSet[cmdPath] {
			sortedRequired = append(sortedRequired, cmdPath)
		}
	}
	sort.Strings(sortedRequired)

	var findings []Finding
	for _, cmdPath := range sortedRequired {
		normalizedSample := "zqk " + cmdPath + " "
		if isTimeoutCommandCovered(normalizedSample, rules, builtinPatterns) {
			continue
		}
		findings = append(findings, Finding{
			Validator: v.Name(),
			Kind:      FindingMissing,
			File:      relPath,
			Entry:     cmdPath,
			Message:   fmt.Sprintf("command %q (%s) has no timeout rule in %s and no built-in default in pkg/cli", cmdPath, requiredSet[cmdPath], relPath),
			Severity:  SeverityError,
		})
	}
	return findings
}

func isTimeoutCommandCovered(normalizedSample string, rules []parsedTimeoutRule, builtinPatterns []string) bool {
	for _, rule := range rules {
		if rule.pattern != "" && strings.Contains(normalizedSample, rule.pattern) {
			return true
		}
	}
	for _, bp := range builtinPatterns {
		if bp != "" && builtinPatternCoversSample(normalizedSample, bp) {
			return true
		}
	}
	return false
}

// builtinPatternCoversSample matches built-in fragments on command-path token boundaries,
// mirroring pkg/cli matchesCommandPrefix, so a short fragment such as "go" covers only
// `zqk go …` rather than every command whose text happens to contain "go".
func builtinPatternCoversSample(normalizedSample, pattern string) bool {
	sampleTokens := strings.Fields(normalizedSample)
	if len(sampleTokens) > 0 && sampleTokens[0] == paths.CLICommandNameDefault {
		sampleTokens = sampleTokens[1:]
	}
	patternTokens := strings.Fields(pattern)
	if len(patternTokens) == 0 || len(sampleTokens) < len(patternTokens) {
		return false
	}
	for i, tok := range patternTokens {
		if sampleTokens[i] != tok {
			return false
		}
	}
	return true
}

func parseTimeoutRulesWithLines(data []byte) ([]parsedTimeoutRule, error) {
	root, err := parseYAMLRootNode(data)
	if err != nil || root == nil {
		return nil, err
	}
	rulesNode := findYAMLMappingValue(root, "rules")
	if rulesNode == nil || rulesNode.Kind != yaml.SequenceNode {
		return nil, nil
	}

	out := make([]parsedTimeoutRule, 0, len(rulesNode.Content))
	for _, item := range rulesNode.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(item.Content); i += 2 {
			if item.Content[i].Value == "pattern" {
				valNode := item.Content[i+1]
				out = append(out, parsedTimeoutRule{
					pattern: valNode.Value,
					line:    valNode.Line,
				})
				break
			}
		}
	}
	return out, nil
}

type commandTreeEntry struct {
	path         string
	aliases      []string
	timeoutClass string
}

func collectCommandTreeEntries(root *cobra.Command) []commandTreeEntry {
	var entries []commandTreeEntry
	rootName := root.Name()

	var walk func(cmd *cobra.Command, prefix string)
	walk = func(cmd *cobra.Command, prefix string) {
		name := cmd.Name()
		fullPath := name
		if prefix != "" {
			fullPath = prefix + " " + name
		}

		tc := ""
		if cmd.Annotations != nil {
			if cls := strings.TrimSpace(cmd.Annotations[AnnotationTimeoutClass]); cls != "" {
				tc = cls
			} else if strings.EqualFold(strings.TrimSpace(cmd.Annotations[AnnotationRequiresTimeoutRule]), "true") {
				tc = "required"
			}
		}

		var aliasPaths []string
		for _, alias := range cmd.Aliases {
			if prefix != "" {
				aliasPaths = append(aliasPaths, prefix+" "+alias)
			} else {
				aliasPaths = append(aliasPaths, alias)
			}
		}

		entries = append(entries, commandTreeEntry{
			path:         fullPath,
			aliases:      aliasPaths,
			timeoutClass: tc,
		})

		for _, sub := range cmd.Commands() {
			walk(sub, fullPath)
		}
	}

	for _, sub := range root.Commands() {
		if sub.Name() == rootName && len(sub.Commands()) == 0 {
			continue
		}
		walk(sub, "")
	}
	return entries
}

func patternMatchesAnyCommand(pattern string, entries []commandTreeEntry) bool {
	// Support normalization placeholder "<arg>" (e.g., "<arg> write-result")
	// by matching the remaining non-placeholder suffix tokens against command paths.
	if strings.Contains(pattern, "<arg>") {
		parts := strings.Split(pattern, "<arg>")
		for _, entry := range entries {
			if matchWithArgPlaceholder(parts, entry.path) {
				return true
			}
			for _, ap := range entry.aliases {
				if matchWithArgPlaceholder(parts, ap) {
					return true
				}
			}
		}
		return false
	}

	for _, entry := range entries {
		// Include trailing space so prefix patterns like "new " match "new <subcommand>".
		candidate := entry.path + " "
		if strings.Contains(candidate, pattern) {
			return true
		}
		for _, ap := range entry.aliases {
			if strings.Contains(ap+" ", pattern) {
				return true
			}
		}
	}
	return false
}

func matchWithArgPlaceholder(parts []string, candidate string) bool {
	pos := 0
	for idx, part := range parts {
		if part == "" {
			continue
		}
		found := strings.Index(candidate[pos:], part)
		if found < 0 {
			return false
		}
		// If there was a leading "<arg>", require at least one non-empty token before part.
		if idx > 0 && pos+found == 0 {
			return false
		}
		pos += found + len(part)
	}
	return true
}
