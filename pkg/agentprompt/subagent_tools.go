package agentprompt

import (
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const claudeAgentsRelDir = ".claude/agents"

// IsSubagentReadOnly inspects the target subagent definition (e.g. .claude/agents/<subagentType>.md)
// and reports whether the subagent is restricted to read-only operations.
//
// Resolution order:
//  1. If projectRoot is non-empty and .claude/agents/<subagentType>.md exists with a declared
//     frontmatter `tools` list, that declaration is authoritative: returns true when none of the
//     declared tools permits file edits (Edit, Write, MultiEdit, NotebookEdit, write_file, write_code).
//  2. If the file exists without `tools` but declares `disallowedTools` blocking Edit and Write,
//     returns true.
//  3. Otherwise, falls back to recognizing standard read-only subagent names (e.g. Explore, *-qa,
//     *-auditor, *-reviewer).
func IsSubagentReadOnly(projectRoot, subagentType string) bool {
	name := strings.TrimSpace(subagentType)
	if name == "" {
		return false
	}

	if root := strings.TrimSpace(projectRoot); root != "" && isSafeAgentFileName(name) {
		agentPath := filepath.Join(root, filepath.FromSlash(claudeAgentsRelDir), name+".md")
		if raw, err := fileutil.ReadFile(agentPath); err == nil {
			tools, hasTools, disallowed := parseAgentFrontmatterToolLists(string(raw))
			if hasTools {
				return !HasMutatingTools(tools)
			}
			if len(disallowed) > 0 && hasBothEditAndWrite(disallowed) {
				return true
			}
		}
	}

	return isReadOnlySubagentName(name)
}

// HasMutatingTools reports whether any tool in tools permits editing or writing files.
func HasMutatingTools(tools []string) bool {
	for _, tool := range tools {
		switch strings.ToLower(strings.TrimSpace(tool)) {
		case "edit", "write", "multiedit", "notebookedit", "write_file", "write_code":
			return true
		}
	}
	return false
}

// ParseAgentFrontmatterTools extracts the declared tool list from a Claude Code agent
// markdown file's YAML frontmatter (`tools: Read, Grep, Glob, Bash` or YAML list).
func ParseAgentFrontmatterTools(content string) ([]string, bool) {
	tools, hasTools, _ := parseAgentFrontmatterToolLists(content)
	return tools, hasTools
}

func parseAgentFrontmatterToolLists(content string) (tools []string, hasTools bool, disallowed []string) {
	frontmatter, ok := extractYAMLFrontmatter(content)
	if !ok {
		return nil, false, nil
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(frontmatter), &parsed); err != nil || parsed == nil {
		return nil, false, nil
	}
	if raw, exists := parsed["tools"]; exists {
		list := parseToolField(raw)
		if len(list) > 0 {
			tools = list
			hasTools = true
		}
	}
	if raw, exists := parsed["disallowedTools"]; exists {
		disallowed = parseToolField(raw)
	}
	return tools, hasTools, disallowed
}

func extractYAMLFrontmatter(content string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || (strings.HasPrefix(trimmed, "<!--") && strings.HasSuffix(trimmed, "-->")) {
			continue
		}
		if trimmed == "---" {
			start = i + 1
		}
		break
	}
	if start < 0 {
		return "", false
	}
	for i := start; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[start:i], "\n"), true
		}
	}
	return "", false
}

func parseToolField(raw any) []string {
	switch v := raw.(type) {
	case string:
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func hasBothEditAndWrite(tools []string) bool {
	var hasEdit, hasWrite bool
	for _, t := range tools {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "edit":
			hasEdit = true
		case "write":
			hasWrite = true
		}
	}
	return hasEdit && hasWrite
}

func isSafeAgentFileName(name string) bool {
	if name == "" || strings.Contains(name, "..") {
		return false
	}
	return !strings.ContainsAny(name, `/\`)
}

func isReadOnlySubagentName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "explore", "plan", "qa", "auditor", "reviewer", "research",
		"claude-code-guide", "web-fetch", "statusline-setup":
		return true
	}
	for _, suffix := range []string{"-qa", "_qa", "-auditor", "_auditor", "-reviewer", "_reviewer"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// IsReadOnlyUtilitySubagent reports whether subagentType is a built-in utility subagent
// without repository file-edit tools (e.g. docs lookup, web fetch, statusline helper)
// whose tool_input must be passed through unchanged by pre-subagent hooks.
func IsReadOnlyUtilitySubagent(subagentType string) bool {
	switch strings.ToLower(strings.TrimSpace(subagentType)) {
	case "claude-code-guide", "web-fetch", "statusline-setup":
		return true
	default:
		return false
	}
}

// IsGenericSubagent reports whether subagentType is a generic/ad-hoc built-in subagent
// rather than an explicit ZQK implementation/craftsman persona.
func IsGenericSubagent(subagentType string) bool {
	switch strings.ToLower(strings.TrimSpace(subagentType)) {
	case "", "general-purpose", "claude":
		return true
	default:
		return false
	}
}
