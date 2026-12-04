package main

import (
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestSeededSchedulerJobsRunWrapperCLIValidity verifies that every seeded
// run_wrapper scheduler job template under scripts/scheduler_jobs/*.yaml
// invokes a valid zqk subcommand and valid flags against the current CLI tree.
// Regression guard for GitHub Issue #1448 (SCH-improvement-report --emit-events).
func TestSeededSchedulerJobsRunWrapperCLIValidity(t *testing.T) {
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	repoRoot, err := paths.ModuleRootFromPath(wd)
	if err != nil {
		t.Fatalf("module root: %v", err)
	}
	pattern := filepath.Join(repoRoot, "scripts", "scheduler_jobs", "*.yaml")
	files, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(files) == 0 {
		t.Fatalf("no scheduler job templates found at %s", pattern)
	}

	type jobTemplate struct {
		ID          string   `yaml:"id"`
		JobType     string   `yaml:"job_type"`
		Command     string   `yaml:"command"`
		CommandArgs []string `yaml:"command_args"`
	}

	checkedInvocations := 0
	checkedImprovementReport := false

	for _, file := range files {
		data, err := fileutil.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var tmpl jobTemplate
		if err := yaml.Unmarshal(data, &tmpl); err != nil {
			t.Fatalf("unmarshal %s: %v", file, err)
		}
		if tmpl.JobType != "run_wrapper" {
			continue
		}
		script := extractInlineShellScript(tmpl.CommandArgs)
		if script == "" {
			continue
		}
		invocations := extractZQKInvocations(script)
		for _, tokens := range invocations {
			checkedInvocations++
			if tmpl.ID == "SCH-improvement-report" {
				checkedImprovementReport = true
			}
			rootCmd := app.NewRootCommand()
			targetCmd, remaining, err := rootCmd.Find(tokens)
			if err != nil {
				t.Errorf("%s (%s): zqk %s: subcommand resolution failed: %v",
					filepath.Base(file), tmpl.ID, strings.Join(tokens, " "), err)
				continue
			}
			if targetCmd == nil || targetCmd == rootCmd {
				t.Errorf("%s (%s): zqk %s: did not resolve to a concrete subcommand",
					filepath.Base(file), tmpl.ID, strings.Join(tokens, " "))
				continue
			}
			if err := targetCmd.ParseFlags(remaining); err != nil {
				t.Errorf("%s (%s): zqk %s: invalid flag(s): %v",
					filepath.Base(file), tmpl.ID, strings.Join(tokens, " "), err)
			}
		}
	}

	if checkedInvocations < 8 {
		t.Fatalf("expected at least 8 seeded run_wrapper zqk invocations, checked %d", checkedInvocations)
	}
	if !checkedImprovementReport {
		t.Fatal("expected SCH-improvement-report invocation to be verified")
	}
}

func extractInlineShellScript(args []string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-c" {
			return args[i+1]
		}
	}
	return ""
}

func extractZQKInvocations(script string) [][]string {
	// Join backslash-newline continuations into single logical lines.
	joined := strings.ReplaceAll(script, "\\\n", " ")
	var out [][]string
	for _, rawLine := range strings.Split(joined, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		idx := 0
		if fields[0] == "exec" {
			idx = 1
		}
		if idx >= len(fields) {
			continue
		}
		bin := strings.Trim(fields[idx], `"'`)
		if bin != "$ZQK" && bin != "$BIN" && bin != "zqk" && bin != "./bin/zqk" {
			continue
		}
		if idx+1 < len(fields) {
			out = append(out, fields[idx+1:])
		}
	}
	return out
}
