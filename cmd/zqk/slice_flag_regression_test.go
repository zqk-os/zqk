package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestGeneratedSliceFlagsReadableByCommandHandlers(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "zqk")
	build := testkit.ManagedCommand(t, context.Background(), "go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build zqk: %v\n%s", err, out)
	}

	type invocation struct {
		name string
		args []string
	}
	cases := []invocation{
		{name: "docman verify", args: []string{"docman", "verify"}},
		{name: "docman verify ids", args: []string{"docman", "verify", "--ids", "DOC-1,DOC-2"}},
		{name: "docman verify subtrees", args: []string{"docman", "verify", "--subtrees", "docs"}},
		{name: "broker grants show", args: []string{"broker", "grants", "show", "CGR-1730000000-abcd1234"}},
		{name: "broker serve", args: []string{"broker", "serve"}},
		{name: "system vendor-purge", args: []string{"system", "vendor-purge", "--dry-run"}},
		{name: "system vendor-purge vendor", args: []string{"system", "vendor-purge", "--dry-run", "--vendor", "cursor,claude"}},
		{name: "system check-policy", args: []string{"system", "check-policy"}},
		{name: "system check-policy files", args: []string{"system", "check-policy", "--files", "README.md"}},
		{name: "system export-gate", args: []string{"system", "export-gate"}},
		{name: "system export-gate pattern", args: []string{"system", "export-gate", "--prohibited-pattern", "*.secret"}},
		{name: "system truth-sentinel", args: []string{"system", "truth-sentinel", "--once"}},
		{name: "feed tail", args: []string{"feed", "tail", "--event-type", "steering,chat", "--limit", "1"}},
		{name: "agent feed tail", args: []string{"agent", "feed", "tail", "--event-type", "steering,chat", "--limit", "1"}},
		{name: "feed wait register", args: []string{"feed", "wait", "register", "--agent-id", "worker-1", "--kind", "person", "--expires-at", "2026-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,qa"}},
		{name: "agent feed wait register", args: []string{"agent", "feed", "wait", "register", "--agent-id", "worker-1", "--kind", "person", "--expires-at", "2026-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,qa"}},
		{name: "feed wait register", args: []string{"feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--expires-at", "2099-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,engineer"}},
		{name: "agent feed wait register", args: []string{"agent", "feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--expires-at", "2099-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,engineer"}},
		{name: "feed wait register", args: []string{"feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--expires-at", "2099-01-01T00:00:00Z", "--cleared-by", "operator", "--subscriber", "tpm,qa"}},
		{name: "agent feed wait register", args: []string{"agent", "feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--expires-at", "2099-01-01T00:00:00Z", "--cleared-by", "operator", "--subscriber", "tpm,qa"}},
		{name: "feed wait register", args: []string{"feed", "wait", "register", "--agent-id", "worker-1", "--kind", "person", "--expires-at", "2027-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,architect"}},
		{name: "agent feed wait register", args: []string{"agent", "feed", "wait", "register", "--agent-id", "worker-1", "--kind", "person", "--expires-at", "2027-12-31T23:59:59Z", "--cleared-by", "operator", "--subscriber", "tpm,architect"}},
		{name: "grep lang", args: []string{"grep", "--lang", "go,python", "--max-count", "1", "zqk"}},
		{name: "grep ext", args: []string{"grep", "--ext", ".go,.yaml", "--max-count", "1", "zqk"}},
		{name: "grep callers lang", args: []string{"grep", "--callers", "zqk", "--lang", "go,python"}},
		{name: "reports roi", args: []string{"reports", "roi", "--benchmark", "--repos", "."}},
		{name: "grant issue", args: []string{"grant", "issue", "--paths", "a.go"}},
		{name: "grant request", args: []string{"grant", "request", "--constraint", "a=b"}},
		{name: "grant approve", args: []string{"grant", "approve", "--constraint", "a=b"}},
		{name: "grant delegate", args: []string{"grant", "delegate", "--allow", "steering", "--exclude", "deploy"}},
		{name: "attest record", args: []string{"attest", "record", "--files", "a.go"}},
		{name: "scheduler escalate", args: []string{"scheduler", "escalate", "--issue", "x"}},
		{name: "scheduler skip-window set", args: []string{"scheduler", "skip-window", "set", "--for", "1m", "--job-type", "test", "--trigger-type", "timer"}},
		{name: "agent cap start", args: []string{"agent", "cap", "start", "--allowed-tools", "Read,Edit"}},
		{name: "agent cert issue", args: []string{"agent", "cert", "issue", "--session", "SES-1", "--account", "ACC-1", "--roles", "tpm,engineer"}},
		{name: "agent cert issue", args: []string{"agent", "cert", "issue", "--session", "SES-1", "--account", "ACC-1", "--roles", "tpm,engineer"}},
		{name: "docman register", args: []string{"docman", "register", "--dry-run", "--subtrees", "docs"}},
		{name: "system clean-branches", args: []string{"system", "clean-branches", "--dry-run"}},
		{name: "system disk-maintenance only", args: []string{"system", "disk-maintenance", "--dry-run", "--only", "worktrees"}},
		{name: "system reports roi", args: []string{"system", "reports", "roi", "--benchmark"}},
		{name: "system snapshot-scenario", args: []string{"system", "snapshot-scenario", "--kinds", "backlog_item"}},
		{name: "system snapshot-verify", args: []string{"system", "snapshot-verify", "--fields", "id"}},
		{name: "utility scenario-builder", args: []string{"utility", "scenario-builder", "--kinds", "backlog_item"}},
		{name: "inbox ask", args: []string{"inbox", "ask", "--question", "Proceed?", "--action-class", "test", "--option", "yes,no", "--checked", "vet"}},
		{name: "inbox answer", args: []string{"inbox", "answer", "--id", "QST-1", "--answer", "yes", "--seat-scope", "tpm", "--delegated-to", "engineer"}},
		{name: "feed wait register", args: []string{"feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--cleared-by", "operator", "--reason", "wait test"}},
		{name: "agent feed wait register", args: []string{"agent", "feed", "wait", "register", "--agent-id", "tpm", "--kind", "person", "--cleared-by", "operator", "--reason", "wait test"}},
		{name: "auth login scopes", args: []string{"auth", "login", "--provider", "invalid", "--profile", "test-prof", "--scopes", "openid,email"}},
	}

	sliceCommands := sliceFlagCommandPaths(app.NewRootCommand())
	for _, path := range sliceCommands {
		found := false
		for _, tc := range cases {
			joined := strings.Join(tc.args, " ")
			if joined == path || strings.HasPrefix(joined, path+" ") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("command %q registers a stringSlice flag and is not exercised by this regression test", path)
		}
	}

	project := t.TempDir()
	initCmd := testkit.ManagedCommand(t, context.Background(), bin, "system", "init")
	initCmd.Dir = project
	initCmd.Env = append(os.Environ(), "ZQK_PROJECT_ROOT="+project, "HOME="+project)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("initialize temporary project: %v\n%s", err, out)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := testkit.ManagedCommand(t, ctx, bin, tc.args...)
			cmd.Dir = project
			cmd.Env = append(os.Environ(),
				"ZQK_PROJECT_ROOT="+project,
				"ZQK_TEST_ROOT="+project,
				"HOME="+project,
			)
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			_ = cmd.Run()
			text := out.String()
			if strings.Contains(text, "kernel not initialized") {
				t.Fatalf("%s did not reach its command handler:\n%s", strings.Join(tc.args, " "), text)
			}
			if strings.Contains(text, "trying to get stringArray value of flag of type stringSlice") ||
				strings.Contains(text, "trying to get stringSlice value of flag of type stringArray") {
				t.Fatalf("%s failed to read a generated slice flag:\n%s", strings.Join(tc.args, " "), text)
			}
		})
	}
}

func sliceFlagCommandPaths(root *cobra.Command) []string {
	var paths []string
	var walk func(cmd *cobra.Command, prefix []string)
	walk = func(cmd *cobra.Command, prefix []string) {
		path := append(append([]string{}, prefix...), cmd.Name())
		hasSlice := false
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Value != nil && f.Value.Type() == "stringSlice" {
				hasSlice = true
			}
		})
		if hasSlice && cmd.Runnable() {
			paths = append(paths, strings.Join(path[1:], " "))
		}
		for _, child := range cmd.Commands() {
			walk(child, path)
		}
	}
	walk(root, nil)
	return paths
}
