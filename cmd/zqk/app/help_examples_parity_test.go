package app

import (
	"bytes"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// TestHelpExamplesAndCommandTreeParity walks the full Cobra command tree and enforces
// regression invariants for issue #2772:
// (a) no duplicate subcommands under any parent command,
// (b) no unfilled literal %s format verbs in Short/Long/Example,
// (c) no empty command-group sections in root help (including non-admin zqk binary),
// (d) no nonexistent zqk-scenario binary references or broken flags in fixed command examples.
func TestHelpExamplesAndCommandTreeParity(t *testing.T) {
	ensureCommandsRegistered()

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		path := cmd.CommandPath()

		// (a) No duplicate subcommand names under any parent
		seenSubs := make(map[string]bool)
		for _, sub := range cmd.Commands() {
			name := sub.Name()
			if seenSubs[name] {
				t.Errorf("%s: duplicate subcommand %q registered", path, name)
			}
			seenSubs[name] = true
		}

		// (b) No literal %s format verbs in Short, Long, or Example
		for field, text := range map[string]string{
			"Short":   cmd.Short,
			"Long":    cmd.Long,
			"Example": cmd.Example,
		} {
			if strings.Contains(text, "%s") {
				t.Errorf("%s: %s contains unfilled literal %%s placeholder", path, field)
			}
			// (d) No references to nonexistent zqk-scenario binary
			if strings.Contains(text, "zqk-scenario") {
				t.Errorf("%s: %s references nonexistent zqk-scenario binary", path, field)
			}
		}

		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)

	// (c) Verify includeAdminCommands excludes admin group for the standard zqk binary,
	// preventing an empty "Administration:" section in root --help.
	if includeAdminCommands([]string{"/usr/local/bin/zqk"}, false) {
		t.Errorf("includeAdminCommands should be false for non-admin zqk binary")
	}
	if !includeAdminCommands([]string{"/usr/local/bin/zqk-admin"}, false) {
		t.Errorf("includeAdminCommands should be true for zqk-admin binary")
	}
	// Verify every registered group on rootCmd has at least one visible command.
	groupCounts := make(map[string]int)
	for _, sub := range rootCmd.Commands() {
		if sub.GroupID != "" && !sub.Hidden {
			groupCounts[sub.GroupID]++
		}
	}
	for _, g := range rootCmd.Groups() {
		if groupCounts[g.ID] == 0 {
			t.Errorf("root command group %q (%q) has zero commands (empty help section)", g.ID, g.Title)
		}
	}

	// (d) Verify specific fixed command examples and help invariants.
	t.Run("FixedCommandExamples", func(t *testing.T) {
		assertHelp := func(args []string, mustContain []string, mustNotContain []string) {
			t.Helper()
			target, _, err := rootCmd.Find(args)
			if err != nil {
				t.Fatalf("find command %v: %v", args, err)
			}
			var buf bytes.Buffer
			target.SetOut(&buf)
			target.SetErr(&buf)
			_ = target.Help()
			out := buf.String()
			for _, want := range mustContain {
				if !strings.Contains(out, want) {
					t.Errorf("command %v help missing expected text %q", args, want)
				}
			}
			for _, bad := range mustNotContain {
				if strings.Contains(out, bad) {
					t.Errorf("command %v help contains forbidden text %q", args, bad)
				}
			}
		}

		assertHelp([]string{"domain", "discover"}, []string{"zqk domain discover"}, []string{"--scan"})
		assertHelp([]string{"feed", "wake"}, []string{"--await-peer-ack", "--agent-id"}, nil)
		assertHelp([]string{"graph", "query"}, []string{"--language filter", "external graph backend"}, nil)
		assertHelp([]string{"keystore", "create"}, []string{"--account-id"}, nil)
		assertHelp([]string{"matrix"}, []string{"matrix_registry.yaml", "zqk matrix list"}, nil)
		assertHelp([]string{"eval", "run"}, []string{"Prerequisites:"}, []string{"go-hygiene.yaml", "pkg/eval"})
		assertHelp([]string{"eval", "matrix"}, []string{"Prerequisites:"}, []string{"--template ast-hygiene"})
		assertHelp([]string{"convergence", "measure"}, nil, []string{"zqk-scenario", "--persist-session \\\\"})
		assertHelp([]string{"callback", "notify"}, nil, []string{"%s", "(default: true) (default true)"})
		assertHelp([]string{"scheduler", "submit"}, nil, []string{"%s"})
		assertHelp([]string{"scheduler", "issues"}, []string{"issues.json"}, []string{"issues command"})
		assertHelp([]string{"ci", "release-preflight"}, nil, []string{"../zqk-docs", "../zqk-web", "../zqkos-website"})
		assertHelp([]string{"do"}, []string{"zqk do BLI-001"}, []string{"BLI-ERGONOMICS-AUTO-EXEC-001"})
		assertHelp([]string{"job", "list"}, []string{"zqk job list"}, []string{"zqk scheduler list"})
		assertHelp([]string{"agent", "swarm"}, []string{"zqk agent swarm status"}, []string{"zqk swarm status"})
		assertHelp([]string{"agent", "feed"}, []string{"zqk agent feed steer"}, []string{"zqk feed steer"})
		assertHelp([]string{"inspect"}, []string{"zqk inspect"}, []string{"zqk object inspect"})
		assertHelp([]string{"object", "delete"}, []string{"zqk object delete BLI-626"}, []string{"zqk delete BLI-626"})
		assertHelp([]string{"demo"}, []string{"[DEMO / RECORDED SIMULATION]"}, nil)
		assertHelp([]string{"domain"}, []string{"[EXPERIMENTAL]"}, nil)
		assertHelp([]string{"join"}, []string{"<peer-url>"}, nil)
		assertHelp([]string{"mutate"}, []string{"--file", "-f, --format"}, []string{"-f, --file"})
		assertHelp([]string{"validate", "completion"}, []string{"zqk validate completion BLI-123"}, []string{"zqk system verify-completion"})
	})

	// (e) Parity check rule (#2755 / #2773): two visible command paths may share an
	// implementation only when one is a declared alias (clipkg.MarkDeclaredAlias).
	t.Run("NoDuplicateVisibleImplementationsWithoutDeclaredAlias", func(t *testing.T) {
		assertNoDuplicateVisibleImplementations(t, rootCmd)
	})
}

func isEffectivelyVisible(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if cur.Hidden {
			return false
		}
	}
	return true
}

func isGenericWrapperFunc(name string) bool {
	return strings.Contains(name, "pkg/cliapp.") ||
		strings.Contains(name, "BindAsyncProgress") ||
		strings.Contains(name, "WithProcessor") ||
		strings.Contains(name, "NewCommandSpecBuilder")
}

func commandImplSignature(cmd *cobra.Command) string {
	var ptr uintptr
	if cmd.RunE != nil {
		ptr = reflect.ValueOf(cmd.RunE).Pointer()
	} else if cmd.Run != nil {
		ptr = reflect.ValueOf(cmd.Run).Pointer()
	}
	if ptr == 0 {
		return ""
	}
	fn := runtime.FuncForPC(ptr)
	if fn == nil {
		return ""
	}
	name := fn.Name()
	if isGenericWrapperFunc(name) {
		return ""
	}
	return name
}

func visibleSubcommandSignature(cmd *cobra.Command) string {
	var subs []string
	for _, sub := range cmd.Commands() {
		if !sub.Hidden && sub.Name() != "help" && sub.Name() != "completion" {
			subs = append(subs, sub.Name()+":"+strings.TrimSpace(sub.Short))
		}
	}
	if len(subs) < 2 {
		return ""
	}
	sort.Strings(subs)
	return strings.Join(subs, "|")
}

func assertNoDuplicateVisibleImplementations(t *testing.T, root *cobra.Command) {
	t.Helper()

	// Track visible leaf implementations by function symbol name.
	leafImpls := make(map[string][]string)
	// Track visible parent command groups by their visible subcommand signature.
	groupSigs := make(map[string][]string)

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd != root && !isEffectivelyVisible(cmd) {
			return
		}
		if cmd != root && !clipkg.HasDeclaredAliasAncestor(cmd) {
			path := cmd.CommandPath()
			if sig := commandImplSignature(cmd); sig != "" {
				// Allow a parent command's default RunE to delegate to one of its own direct subcommands
				// (e.g. `zqk agent usage` defaulting to `zqk agent usage report`).
				delegatesToOwnChild := false
				for _, sub := range cmd.Commands() {
					if commandImplSignature(sub) == sig {
						delegatesToOwnChild = true
						break
					}
				}
				if !delegatesToOwnChild {
					leafImpls[sig] = append(leafImpls[sig], path)
				}
			}
			if gsig := visibleSubcommandSignature(cmd); gsig != "" {
				groupSigs[gsig] = append(groupSigs[gsig], path)
			}
		}
		for _, sub := range cmd.Commands() {
			if sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			walk(sub)
		}
	}
	walk(root)

	for impl, paths := range leafImpls {
		if len(paths) > 1 {
			t.Errorf("visible commands %v share implementation %q without one being a declared alias (use clipkg.MarkDeclaredAlias or remove duplicate)", paths, impl)
		}
	}
	for _, paths := range groupSigs {
		if len(paths) > 1 {
			t.Errorf("visible command groups %v share identical subcommand trees without one being a declared alias (use clipkg.MarkDeclaredAlias or remove duplicate)", paths)
		}
	}
}
