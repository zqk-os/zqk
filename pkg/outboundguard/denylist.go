package outboundguard

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stringutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	// DefaultPolicyID is cited in block explanations and audit entries unless overridden in the denylist config.
	DefaultPolicyID = "POL-SEC-OUTBOUND-GUARD"

	// DenylistFileName is the project-scoped denylist filename under .zqk/config/.
	DenylistFileName = "outbound_denylist.yaml"
)

// Scope controls which outbound operations a denylist rule applies to.
type Scope string

const (
	// ScopePublish applies to outbound write/publish operations (issues, PRs, git push, registry publishes, HTTP uploads).
	ScopePublish Scope = "publish"
	// ScopeAny applies to all outbound operations, including read-only queries (web search/fetch, GET requests, forge search).
	ScopeAny Scope = "any"
)

// Rule defines a single labelled denylist pattern.
type Rule struct {
	Label   string `yaml:"label" json:"label"`
	Pattern string `yaml:"pattern" json:"pattern"`
	IsRegex bool   `yaml:"is_regex,omitempty" json:"is_regex,omitempty"`
	Scope   Scope  `yaml:"scope,omitempty" json:"scope,omitempty"`
}

// DenylistConfig is the YAML schema for `.zqk/config/outbound_denylist.yaml`.
type DenylistConfig struct {
	PolicyID            string   `yaml:"policy_id,omitempty" json:"policy_id,omitempty"`
	PolicyRefs          []string `yaml:"policy_refs,omitempty" json:"policy_refs,omitempty"`
	PrivateDestinations []string `yaml:"private_destinations,omitempty" json:"private_destinations,omitempty"`
	Rules               []Rule   `yaml:"rules" json:"rules"`
}

type compiledRule struct {
	label        string
	scope        Scope
	isRegex      bool
	patternLower string
	regex        *regexp.Regexp
}

// Denylist holds validated, precompiled outbound guard rules and private destination patterns.
type Denylist struct {
	PolicyID            string
	PolicyRefs          []string
	PrivateDestinations []string
	rules               []compiledRule
}

// DenylistPath returns the canonical path to the project outbound denylist YAML file.
func DenylistPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.ConfigDir, DenylistFileName)
}

// DenylistExists reports whether `.zqk/config/outbound_denylist.yaml` exists in projectRoot.
func DenylistExists(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	info, err := fileutil.Stat(DenylistPath(projectRoot))
	return err == nil && !info.IsDir()
}

// LoadDenylist reads and validates `.zqk/config/outbound_denylist.yaml` for projectRoot.
// Any missing file, unreadable file, invalid YAML, or invalid rule returns an error so callers fail closed.
func LoadDenylist(projectRoot string) (*Denylist, error) {
	if err := stringutil.ErrorOnBlank(projectRoot, "outbound denylist: empty project root"); err != nil {
		return nil, err
	}
	data, err := fileutil.ReadFile(DenylistPath(projectRoot))
	if err != nil {
		return nil, fmt.Errorf("outbound denylist: failed to read %s: %w", DenylistFileName, err)
	}
	return ParseDenylist(data)
}

// ParseDenylist parses and validates YAML denylist bytes.
func ParseDenylist(data []byte) (*Denylist, error) {
	if err := stringutil.ErrorOnBlank(string(data), "outbound denylist: empty configuration"); err != nil {
		return nil, err
	}

	var cfg DenylistConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("outbound denylist: invalid YAML: %w", err)
	}

	policyID := strings.TrimSpace(cfg.PolicyID)
	if policyID == "" {
		for _, ref := range cfg.PolicyRefs {
			if trimmed := strings.TrimSpace(ref); trimmed != "" {
				policyID = trimmed
				break
			}
		}
	}
	if policyID == "" {
		policyID = DefaultPolicyID
	}

	compiled := make([]compiledRule, 0, len(cfg.Rules))
	for i, r := range cfg.Rules {
		label := strings.TrimSpace(r.Label)
		if label == "" {
			return nil, fmt.Errorf("outbound denylist: rule[%d] missing required label", i)
		}
		if r.Pattern == "" {
			return nil, fmt.Errorf("outbound denylist: rule[%d] (%s) missing required pattern", i, label)
		}

		scope := Scope(strings.ToLower(strings.TrimSpace(string(r.Scope))))
		if scope == "" {
			scope = ScopePublish
		}
		if scope != ScopePublish && scope != ScopeAny {
			return nil, fmt.Errorf("outbound denylist: rule[%d] (%s) invalid scope %q (must be %q or %q)", i, label, r.Scope, ScopePublish, ScopeAny)
		}

		cr := compiledRule{
			label:   label,
			scope:   scope,
			isRegex: r.IsRegex,
		}
		if r.IsRegex {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				return nil, fmt.Errorf("outbound denylist: rule[%d] (%s) invalid regex: %w", i, label, err)
			}
			cr.regex = re
		} else {
			cr.patternLower = strings.ToLower(r.Pattern)
		}
		compiled = append(compiled, cr)
	}

	priv := make([]string, 0, len(cfg.PrivateDestinations))
	for _, p := range cfg.PrivateDestinations {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			priv = append(priv, trimmed)
		}
	}

	refs := make([]string, 0, len(cfg.PolicyRefs))
	for _, ref := range cfg.PolicyRefs {
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			refs = append(refs, trimmed)
		}
	}

	return &Denylist{
		PolicyID:            policyID,
		PolicyRefs:          refs,
		PrivateDestinations: priv,
		rules:               compiled,
	}, nil
}

// MatchLabels scans content against all rules applicable to kind and returns deduplicated matched labels.
// Matched content values are never returned.
func (d *Denylist) MatchLabels(content string, kind OutboundKind) []string {
	if d == nil || content == "" {
		return nil
	}
	lowerContent := strings.ToLower(content)
	seen := make(map[string]struct{})
	var labels []string

	for _, r := range d.rules {
		if !ruleAppliesToKind(r.scope, kind) {
			continue
		}
		matched := false
		if r.isRegex {
			matched = r.regex.MatchString(content)
		} else {
			matched = strings.Contains(lowerContent, r.patternLower)
		}
		if matched {
			if _, exists := seen[r.label]; !exists {
				seen[r.label] = struct{}{}
				labels = append(labels, r.label)
			}
		}
	}
	return labels
}

func ruleAppliesToKind(scope Scope, kind OutboundKind) bool {
	switch kind {
	case KindQuery:
		return scope == ScopeAny
	case KindPublish:
		return scope == ScopePublish || scope == ScopeAny
	default:
		return false
	}
}

// IsPrivateDestination reports whether dest matches any declared private_destinations entry.
// Entries may be hostnames (e.g. "git.corp.local", "*.corp.local"), org/repo prefixes
// (e.g. "my-private-org/", "my-private-org/secret-repo"), or git/HTTP URL patterns
// (e.g. "git@github.com:my-private-org/*", "https://git.corp.local/*").
func (d *Denylist) IsPrivateDestination(dest string) bool {
	if d == nil || len(d.PrivateDestinations) == 0 {
		return false
	}
	trimmedDest := strings.TrimSpace(dest)
	if trimmedDest == "" {
		return false
	}

	destHost, destPath := normalizeDestination(trimmedDest)
	destHostPath := destHost
	if destPath != "" {
		if destHost != "" {
			destHostPath = destHost + "/" + destPath
		} else {
			destHostPath = destPath
		}
	}

	for _, pattern := range d.PrivateDestinations {
		if matchesPrivatePattern(trimmedDest, destHost, destPath, destHostPath, pattern) {
			return true
		}
	}
	return false
}

// normalizeDestination extracts a lowercase host and clean repo/URL path from a destination string
// (supporting https://, ssh://, git://, SCP-style git@host:org/repo.git, host/org/repo, or org/repo).
func normalizeDestination(raw string) (host, cleanPath string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}

	// SCP-style git remote: git@github.com:org/repo.git
	if !strings.Contains(s, "://") && strings.Contains(s, ":") {
		colonIdx := strings.Index(s, ":")
		left := s[:colonIdx]
		right := s[colonIdx+1:]
		if strings.Contains(left, "@") || (!strings.Contains(left, "/") && strings.Contains(left, ".")) {
			if atIdx := strings.LastIndex(left, "@"); atIdx >= 0 {
				left = left[atIdx+1:]
			}
			host = strings.ToLower(strings.TrimSpace(left))
			cleanPath = cleanDestPath(right)
			return host, cleanPath
		}
	}

	// Standard URL with scheme.
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			host = strings.ToLower(u.Hostname())
			cleanPath = cleanDestPath(u.Path)
			return host, cleanPath
		}
	}

	// Bare host/path or org/repo.
	parts := strings.SplitN(strings.TrimPrefix(s, "/"), "/", 2)
	first := strings.ToLower(parts[0])
	if strings.Contains(first, ".") || first == "localhost" {
		host = first
		if idx := strings.Index(host, ":"); idx >= 0 {
			host = host[:idx]
		}
		if len(parts) == 2 {
			cleanPath = cleanDestPath(parts[1])
		}
		return host, cleanPath
	}

	// Org/repo shorthand (e.g. "my-private-org/my-repo").
	return "", cleanDestPath(s)
}

func cleanDestPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	p = strings.TrimSuffix(p, ".git")
	return strings.ToLower(p)
}

func matchesPrivatePattern(rawDest, destHost, destPath, destHostPath, pattern string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return false
	}
	lowerRaw := strings.ToLower(rawDest)
	lowerPat := strings.ToLower(p)

	// Direct wildcard match against raw destination (e.g. "git@github.com:private-org/*").
	if strings.Contains(lowerPat, "*") {
		if matchGlob(lowerPat, lowerRaw) {
			return true
		}
		if destHostPath != "" && matchGlob(lowerPat, destHostPath) {
			return true
		}
		// Wildcard hostname (e.g. "*.internal.corp").
		if strings.HasPrefix(lowerPat, "*.") && destHost != "" {
			suffix := lowerPat[1:] // ".internal.corp"
			if strings.HasSuffix(destHost, suffix) && len(destHost) > len(suffix) {
				return true
			}
		}
	}

	patHost, patPath := normalizeDestination(p)

	// Hostname-only pattern (e.g. "git.internal.corp" or "https://git.internal.corp").
	if patHost != "" && patPath == "" {
		if destHost != "" && destHost == patHost {
			return true
		}
		return false
	}

	// Host + path prefix pattern (e.g. "github.com/my-private-org" or "https://github.com/my-private-org/*").
	if patHost != "" && patPath != "" {
		if destHost != patHost {
			return false
		}
		return pathMatchesPrefix(destPath, patPath)
	}

	// Org or org/repo prefix pattern without host (e.g. "my-private-org/" or "my-private-org/secret-repo").
	if patHost == "" && patPath != "" && destPath != "" {
		return pathMatchesPrefix(destPath, patPath)
	}

	return false
}

func pathMatchesPrefix(targetPath, patternPath string) bool {
	pat := strings.TrimSuffix(patternPath, "/*")
	pat = strings.TrimSuffix(pat, "*")
	pat = strings.TrimSuffix(pat, "/")
	if pat == "" {
		return false
	}
	if targetPath == pat {
		return true
	}
	return strings.HasPrefix(targetPath, pat+"/")
}

func matchGlob(pattern, value string) bool {
	if strings.HasSuffix(pattern, "*") && strings.Count(pattern, "*") == 1 {
		return strings.HasPrefix(value, strings.TrimSuffix(pattern, "*"))
	}
	matched, err := path.Match(pattern, value)
	return err == nil && matched
}
