// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultSelfTestTimeout is the default upper bound for offline self-test execution.
	DefaultSelfTestTimeout = 5 * time.Second

	// SelfTestStatusPass indicates a self-test check succeeded.
	SelfTestStatusPass = "pass"
	// SelfTestStatusFail indicates a self-test check failed.
	SelfTestStatusFail = "fail"
	// SelfTestStatusSkip indicates a self-test check was intentionally skipped.
	SelfTestStatusSkip = "skip"

	// Canonical check names emitted in SelfTestReport.
	SelfTestCheckWorkspaceLayout = "workspace_layout"
	SelfTestCheckPolyglotSearch  = "polyglot_search"
	SelfTestCheckSkillSeals      = "skill_seals"
	SelfTestCheckMCPConfig       = "mcp_config"

	selfTestAgentDirName    = ".agent"
	selfTestSkillDocName    = "SKILL.md"
	selfTestMCPConfigName   = ".mcp.json"
	selfTestMCPTransport    = "stdio"
	selfTestProjectRootEnvS = "_PROJECT_ROOT"
	selfTestTempDirPrefix   = "selftest-polyglot-*"
	selfTestTargetSymbol    = "selfTestTarget"
	selfTestGoCallerSymbol  = "selfTestGoCaller"
	selfTestPyCallerSymbol  = "selfTestPyCaller"
)

// SelfTestOptions configures a bounded offline post-install self-test run.
type SelfTestOptions struct {
	ProjectRoot string
	Timeout     time.Duration
	SkipMCP     bool
}

// SelfTestCheck captures the outcome and latency of one bounded self-test check.
type SelfTestCheck struct {
	Name       string `json:"name" yaml:"name"`
	Status     string `json:"status" yaml:"status"`
	DurationMs int64  `json:"duration_ms" yaml:"duration_ms"`
	Detail     string `json:"detail" yaml:"detail"`
}

// SelfTestReport aggregates all check outcomes for a bounded offline self-test run.
type SelfTestReport struct {
	Passed          bool            `json:"passed" yaml:"passed"`
	Total           int             `json:"total" yaml:"total"`
	PassedCount     int             `json:"passed_count" yaml:"passed_count"`
	FailedCount     int             `json:"failed_count" yaml:"failed_count"`
	SkippedCount    int             `json:"skipped_count" yaml:"skipped_count"`
	TotalDurationMs int64           `json:"total_duration_ms" yaml:"total_duration_ms"`
	Checks          []SelfTestCheck `json:"checks" yaml:"checks"`
}

type selfTestMCPDocument struct {
	MCPServers map[string]selfTestMCPServer `json:"mcpServers"`
}

type selfTestMCPServer struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Cwd     string            `json:"cwd"`
	Env     map[string]string `json:"env"`
}

// RunSelfTest executes 4 strictly bounded, in-process, zero-subprocess offline checks:
// workspace_layout, polyglot_search, skill_seals, and mcp_config.
func RunSelfTest(ctx context.Context, opts SelfTestOptions) *SelfTestReport {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultSelfTestTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	root := strings.TrimSpace(opts.ProjectRoot)

	checks := []SelfTestCheck{
		runBoundedSelfTestCheck(runCtx, SelfTestCheckWorkspaceLayout, func() (string, string) {
			return checkSelfTestWorkspaceLayout(root)
		}),
		runBoundedSelfTestCheck(runCtx, SelfTestCheckPolyglotSearch, func() (string, string) {
			return checkSelfTestPolyglotSearch()
		}),
		runBoundedSelfTestCheck(runCtx, SelfTestCheckSkillSeals, func() (string, string) {
			return checkSelfTestSkillSeals(root)
		}),
		runBoundedSelfTestCheck(runCtx, SelfTestCheckMCPConfig, func() (string, string) {
			if opts.SkipMCP {
				return SelfTestStatusSkip, "skipped by option"
			}
			return checkSelfTestMCPConfig(root)
		}),
	}

	report := &SelfTestReport{
		Passed:          true,
		Total:           len(checks),
		TotalDurationMs: time.Since(start).Milliseconds(),
		Checks:          checks,
	}
	for _, c := range checks {
		switch c.Status {
		case SelfTestStatusPass:
			report.PassedCount++
		case SelfTestStatusFail:
			report.FailedCount++
			report.Passed = false
		case SelfTestStatusSkip:
			report.SkippedCount++
		}
	}
	return report
}

func runBoundedSelfTestCheck(ctx context.Context, name string, fn func() (status, detail string)) SelfTestCheck {
	checkStart := time.Now()
	if err := ctx.Err(); err != nil {
		return SelfTestCheck{
			Name:       name,
			Status:     SelfTestStatusFail,
			DurationMs: time.Since(checkStart).Milliseconds(),
			Detail:     fmt.Sprintf("aborted before check: %v", err),
		}
	}

	status, detail := fn()
	if err := ctx.Err(); err != nil && status != SelfTestStatusFail {
		status = SelfTestStatusFail
		detail = fmt.Sprintf("timeout exceeded: %v", err)
	}
	return SelfTestCheck{
		Name:       name,
		Status:     status,
		DurationMs: time.Since(checkStart).Milliseconds(),
		Detail:     detail,
	}
}

func checkSelfTestWorkspaceLayout(projectRoot string) (string, string) {
	if projectRoot == "" {
		return SelfTestStatusFail, "project root is required"
	}

	dataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	dataInfo, err := fileutil.Stat(dataDir)
	if err != nil || !dataInfo.IsDir() {
		return SelfTestStatusFail, fmt.Sprintf("missing workspace data directory %s", paths.ProjectDataDir)
	}

	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	processInfo, err := fileutil.Stat(processDir)
	if err != nil || !processInfo.IsDir() {
		return SelfTestStatusFail, fmt.Sprintf("missing CAS process directory %s", paths.ProcessDir)
	}

	return SelfTestStatusPass, fmt.Sprintf("verified %s and %s directories", paths.ProjectDataDir, paths.ProcessDir)
}

func checkSelfTestPolyglotSearch() (string, string) {
	tmpDir, err := fileutil.MkdirTemp("", selfTestTempDirPrefix)
	if err != nil {
		return SelfTestStatusFail, fmt.Sprintf("create temp fixture dir: %v", err)
	}
	defer func() {
		_ = fileutil.RemoveAll(tmpDir)
	}()

	goFixture := fmt.Sprintf("package sample\n\nfunc %s() {}\n\nfunc %s() {\n\t%s()\n}\n",
		selfTestTargetSymbol, selfTestGoCallerSymbol, selfTestTargetSymbol)
	pyFixture := fmt.Sprintf("def %s():\n    return 1\n\ndef %s():\n    return %s()\n",
		selfTestTargetSymbol, selfTestPyCallerSymbol, selfTestTargetSymbol)

	if err := fileutil.WriteStandardFile(filepath.Join(tmpDir, "sample.go"), []byte(goFixture)); err != nil {
		return SelfTestStatusFail, fmt.Sprintf("write go fixture: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(tmpDir, "sample.py"), []byte(pyFixture)); err != nil {
		return SelfTestStatusFail, fmt.Sprintf("write python fixture: %v", err)
	}

	engine := search.NewEngine(tmpDir)
	callersRes, err := engine.FindCallers(search.SearchOptions{Path: tmpDir}, selfTestTargetSymbol)
	if err != nil {
		return SelfTestStatusFail, fmt.Sprintf("FindCallers failed: %v", err)
	}

	foundGoCaller := false
	foundPyCaller := false
	for _, c := range callersRes.Callers {
		if c.CallerName == selfTestGoCallerSymbol {
			foundGoCaller = true
		}
		if c.CallerName == selfTestPyCallerSymbol {
			foundPyCaller = true
		}
	}
	if !foundGoCaller || !foundPyCaller {
		return SelfTestStatusFail, fmt.Sprintf(
			"FindCallers missing expected polyglot callers (go=%v, python=%v, total=%d)",
			foundGoCaller, foundPyCaller, len(callersRes.Callers),
		)
	}

	calleesRes, err := search.FindCallees(search.CalleeOptions{
		Root:   tmpDir,
		Symbol: selfTestGoCallerSymbol,
	})
	if err != nil {
		return SelfTestStatusFail, fmt.Sprintf("FindCallees failed: %v", err)
	}

	foundTargetCallee := false
	for _, c := range calleesRes.Callees {
		if c.CalleeName == selfTestTargetSymbol {
			foundTargetCallee = true
			break
		}
	}
	if !foundTargetCallee {
		return SelfTestStatusFail, fmt.Sprintf("FindCallees did not resolve %s from %s", selfTestTargetSymbol, selfTestGoCallerSymbol)
	}

	return SelfTestStatusPass, fmt.Sprintf("verified Go+Python FindCallers (%d callers) and FindCallees (%d callees)",
		len(callersRes.Callers), len(calleesRes.Callees))
}

func checkSelfTestSkillSeals(projectRoot string) (string, string) {
	if projectRoot == "" {
		return SelfTestStatusFail, "project root is required"
	}

	candidates := []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir),
		filepath.Join(projectRoot, selfTestAgentDirName, paths.SkillsSubdir),
	}

	var skillsDir string
	var names []string
	foundAnyDir := false
	for _, dir := range candidates {
		info, err := fileutil.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		foundAnyDir = true
		discovered, derr := discoverSelfTestSkillPacks(dir)
		if derr != nil {
			return SelfTestStatusFail, fmt.Sprintf("read skill directory: %v", derr)
		}
		if len(discovered) > 0 {
			skillsDir = dir
			names = discovered
			break
		}
	}
	if !foundAnyDir {
		return SelfTestStatusSkip, "no workspace skill packs directory found"
	}
	if skillsDir == "" || len(names) == 0 {
		return SelfTestStatusSkip, "no workspace skill packs found"
	}

	checked := 0
	var invalid []string
	var firstErr string
	for _, name := range names {
		skillPath := filepath.Join(skillsDir, name, selfTestSkillDocName)
		raw, rerr := fileutil.ReadFile(skillPath)
		if rerr != nil {
			invalid = append(invalid, name)
			if firstErr == "" {
				firstErr = fmt.Sprintf("%s: %v", name, rerr)
			}
			continue
		}
		checked++
		res := skill.VerifySeal(string(raw))
		if !res.Valid {
			invalid = append(invalid, name)
			if firstErr == "" {
				firstErr = fmt.Sprintf("%s: %s", name, res.Error)
			}
		}
	}

	if checked == 0 && len(invalid) == 0 {
		return SelfTestStatusSkip, "no workspace skill packs found"
	}
	if len(invalid) > 0 {
		return SelfTestStatusFail, fmt.Sprintf("%d/%d skill seal(s) invalid (%s); first: %s",
			len(invalid), checked, strings.Join(invalid, ", "), firstErr)
	}

	return SelfTestStatusPass, fmt.Sprintf("verified %d sealed workspace skill pack(s)", checked)
}

func discoverSelfTestSkillPacks(skillsDir string) ([]string, error) {
	entries, err := fileutil.ReadDir(skillsDir)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !isSelfTestSkillDirEntry(skillsDir, entry) {
			continue
		}
		skillPath := filepath.Join(skillsDir, entry.Name(), selfTestSkillDocName)
		if !fileutil.Exists(skillPath) {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func isSelfTestSkillDirEntry(skillsDir string, entry fileutil.DirEntry) bool {
	if strings.HasPrefix(entry.Name(), ".") {
		return false
	}
	if entry.IsDir() {
		return true
	}
	if entry.Type()&fileutil.ModeSymlink == 0 {
		return false
	}
	info, err := fileutil.Stat(filepath.Join(skillsDir, entry.Name()))
	return err == nil && info.IsDir()
}

func checkSelfTestMCPConfig(projectRoot string) (string, string) {
	if projectRoot == "" {
		return SelfTestStatusFail, "project root is required"
	}

	mcpPath := filepath.Join(projectRoot, selfTestMCPConfigName)
	raw, err := fileutil.ReadFile(mcpPath)
	if err != nil {
		return SelfTestStatusFail, fmt.Sprintf("missing or unreadable %s: %v", selfTestMCPConfigName, err)
	}

	var doc selfTestMCPDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SelfTestStatusFail, fmt.Sprintf("invalid JSON in %s: %v", selfTestMCPConfigName, err)
	}

	serverKey := brand.NamespacePrefix()
	entry, ok := doc.MCPServers[serverKey]
	if !ok {
		return SelfTestStatusFail, fmt.Sprintf("missing %q stdio server entry in %s", serverKey, selfTestMCPConfigName)
	}

	if entry.Type != "" && !strings.EqualFold(strings.TrimSpace(entry.Type), selfTestMCPTransport) {
		return SelfTestStatusFail, fmt.Sprintf("MCP server %q has unsupported transport %q (expected %q)", serverKey, entry.Type, selfTestMCPTransport)
	}
	if strings.TrimSpace(entry.Command) == "" {
		return SelfTestStatusFail, fmt.Sprintf("MCP server %q is missing command", serverKey)
	}

	projectRootEnvKey := brand.EnvPrefix() + selfTestProjectRootEnvS
	scopedRoot := strings.TrimSpace(entry.Env[projectRootEnvKey])
	if scopedRoot == "" {
		scopedRoot = strings.TrimSpace(entry.Cwd)
	}
	if scopedRoot == "" {
		return SelfTestStatusFail, fmt.Sprintf("MCP server %q is not scoped to project root (missing env.%s)", serverKey, projectRootEnvKey)
	}

	wantRoot := canonicalSelfTestPath(projectRoot)
	gotRoot := canonicalSelfTestPath(scopedRoot)
	if wantRoot != gotRoot {
		return SelfTestStatusFail, fmt.Sprintf("MCP server %q scoped to %s, expected %s", serverKey, gotRoot, wantRoot)
	}

	return SelfTestStatusPass, fmt.Sprintf("verified %s MCP server %q scoped to project root", selfTestMCPTransport, serverKey)
}

func canonicalSelfTestPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

// FormatSelfTestText renders a deterministic, concise terminal summary for a SelfTestReport.
func FormatSelfTestText(r *SelfTestReport) string {
	if r == nil {
		return "Self-Test: no report available\n"
	}

	overall := "PASS"
	if !r.Passed {
		overall = "FAIL"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Self-Test: %s (%d/%d passed, %d failed, %d skipped, %dms)\n",
		overall, r.PassedCount, r.Total, r.FailedCount, r.SkippedCount, r.TotalDurationMs)

	for _, c := range r.Checks {
		tag := strings.ToUpper(c.Status)
		if tag == "" {
			tag = "UNKNOWN"
		}
		fmt.Fprintf(&b, "  [%s] %s (%dms): %s\n", tag, c.Name, c.DurationMs, c.Detail)
	}

	return b.String()
}
