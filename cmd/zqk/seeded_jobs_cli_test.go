package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestSeededSchedulerJobsRunWrapperCLIValidity verifies that every seeded
// run_wrapper scheduler job template under scripts/scheduler_jobs/*.yaml
// invokes a valid zqk subcommand, valid flags, and passes required-flag validation
// against the current CLI tree.
// Regression guard for GitHub Issue #1448 (SCH-improvement-report --emit-events)
// and GitHub Issue #1463 (SCH-convergence-overseer-record --coordinator-session-id).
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
	checkedConvergenceOverseerRecord := false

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
			if tmpl.ID == "SCH-convergence-overseer-record" {
				checkedConvergenceOverseerRecord = true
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
				continue
			}
			if err := targetCmd.ValidateRequiredFlags(); err != nil {
				t.Errorf("%s (%s): zqk %s: missing required flag(s): %v",
					filepath.Base(file), tmpl.ID, strings.Join(tokens, " "), err)
			}
			if err := targetCmd.ValidateFlagGroups(); err != nil {
				t.Errorf("%s (%s): zqk %s: flag group validation failed: %v",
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
	if !checkedConvergenceOverseerRecord {
		t.Fatal("expected SCH-convergence-overseer-record invocation to be verified")
	}

	// Regression guard for GitHub Issue #1463: invoking `zqk scheduler convergence record-overseer-run`
	// with no --coordinator-session-id on an empty kernel must exit 0 with a skipped message.
	t.Run("record-overseer-run skips cleanly on empty kernel", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
		t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
		t.Setenv(zqkenv.TestBypassAuth().Name(), "1")

		rootCmd := app.NewRootCommand()
		var buf bytes.Buffer
		rootCmd.SetOut(&buf)
		rootCmd.SetErr(&buf)
		args := []string{"scheduler", "convergence", "record-overseer-run"}
		targetCmd, _, findErr := rootCmd.Find(args)
		if findErr != nil {
			t.Fatalf("find %v: %v", args, findErr)
		}
		outCtx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
		t.Cleanup(func() {
			targetCmd.SetContext(context.Background())
			rootCmd.SetContext(context.Background())
		})
		rootCmd.SetArgs(args)
		cli.SetContext(rootCmd, cli.ContextForProjectRoot(proj.Root))
		rootCmd.SetContext(outCtx)
		targetCmd.SetContext(outCtx)

		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("scheduler convergence record-overseer-run on empty kernel failed: %v (output: %s)", err, buf.String())
		}
		if !strings.Contains(buf.String(), "skipped") {
			t.Fatalf("expected skipped message in output, got: %q", buf.String())
		}
	})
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
