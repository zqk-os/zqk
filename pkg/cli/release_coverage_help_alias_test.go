package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestReleaseCoverageRewriteSubcommandHelpPath(t *testing.T) {
	parent := &cobra.Command{
		Use:     "scheduler",
		Long:    "Run zqk scheduler status and see `zqk scheduler list`. zqk schedulerx stays unchanged.",
		Example: "  zqk scheduler show\n  \"zqk scheduler\"",
	}
	child := &cobra.Command{
		Use:     "status",
		Long:    "Details: (zqk scheduler status), zqk scheduler status.",
		Example: "zqk scheduler status --format json",
	}
	grandchild := &cobra.Command{
		Use:  "detail",
		Long: "Nested zqk scheduler detail",
	}
	child.AddCommand(grandchild)
	parent.AddCommand(child)

	RewriteSubcommandHelpPath(parent, "scheduler", "job")

	if parent.Long != "Run zqk job status and see `zqk job list`. zqk schedulerx stays unchanged." {
		t.Errorf("parent long = %q", parent.Long)
	}
	if parent.Example != "  zqk job show\n  \"zqk job\"" {
		t.Errorf("parent example = %q", parent.Example)
	}
	if child.Long != "Details: (zqk job status), zqk job status." {
		t.Errorf("child long = %q", child.Long)
	}
	if child.Example != "zqk job status --format json" {
		t.Errorf("child example = %q", child.Example)
	}
	if grandchild.Long != "Nested zqk job detail" {
		t.Errorf("grandchild long = %q", grandchild.Long)
	}

	unchanged := &cobra.Command{Use: "feed", Long: "zqk feed tail", Example: "zqk feed watch"}
	RewriteSubcommandHelpPath(nil, "feed", "agent feed")
	RewriteSubcommandHelpPath(unchanged, "", "agent feed")
	RewriteSubcommandHelpPath(unchanged, "feed", "")
	RewriteSubcommandHelpPath(unchanged, "feed", "feed")
	if unchanged.Long != "zqk feed tail" || unchanged.Example != "zqk feed watch" {
		t.Errorf("invalid rewrite arguments changed help: long=%q example=%q", unchanged.Long, unchanged.Example)
	}

	prefixed := replaceCommandPrefix("xzqk scheduler and zqk scheduler", "zqk scheduler", "zqk job")
	if prefixed != "xzqk scheduler and zqk job" {
		t.Errorf("prefix replacement ignored the leading boundary: %q", prefixed)
	}
	if got := replaceCommandPrefix("plain text", "zqk scheduler", "zqk job"); got != "plain text" {
		t.Errorf("text without prefix changed: %q", got)
	}

	for _, ch := range []byte{' ', '\t', '\n', '\r', '"', '\'', '`', '(', ')', ',', ';'} {
		if !isCommandBoundaryChar(ch) {
			t.Errorf("%q should be a command boundary", ch)
		}
	}
	if isCommandBoundaryChar('x') {
		t.Error("letter x should not be a command boundary")
	}
	_ = paths.CLICommandNameDefault
}

func TestReleaseCoverageDeclaredAliases(t *testing.T) {
	if DeclaredAliasTarget(nil) != "" {
		t.Error("nil command should have no alias target")
	}
	DeclareAliasOf(nil, "object inspect")
	MarkDeclaredAlias(nil, "object inspect")

	cmd := &cobra.Command{Use: "inspect"}
	if DeclaredAliasTarget(cmd) != "" {
		t.Errorf("command without annotations reported alias %q", DeclaredAliasTarget(cmd))
	}
	DeclareAliasOf(cmd, "object inspect")
	if cmd.Hidden {
		t.Error("DeclareAliasOf should leave the command visible")
	}
	if got := DeclaredAliasTarget(cmd); got != "object inspect" {
		t.Errorf("alias target = %q, want object inspect", got)
	}

	hidden := &cobra.Command{Use: "jobs"}
	MarkDeclaredAlias(hidden, "scheduler")
	if !hidden.Hidden {
		t.Error("MarkDeclaredAlias should hide the alias")
	}
	if got := DeclaredAliasTarget(hidden); got != "scheduler" {
		t.Errorf("hidden alias target = %q, want scheduler", got)
	}

	root := &cobra.Command{Use: "root"}
	group := &cobra.Command{Use: "group"}
	leaf := &cobra.Command{Use: "leaf"}
	root.AddCommand(group)
	group.AddCommand(leaf)
	if HasDeclaredAliasAncestor(leaf) {
		t.Error("leaf without alias ancestors reported an alias")
	}
	if HasDeclaredAliasAncestor(nil) {
		t.Error("nil command reported an alias ancestor")
	}
	DeclareAliasOf(group, "canonical group")
	if !HasDeclaredAliasAncestor(leaf) {
		t.Error("leaf should inherit the declared alias of its parent")
	}
	if !HasDeclaredAliasAncestor(hidden) {
		t.Error("declared alias command should report itself")
	}
}
