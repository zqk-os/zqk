package object

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestObjectCommandAliases(t *testing.T) {
	t.Parallel()
	objectCmd := NewObjectCmd()

	expectAliases := map[string][]string{
		"get":    {"show", "view"},
		"list":   {"ls", "find"},
		"create": {"add"},
		"update": {"edit"},
		"delete": {"rm", "remove"},
	}
	for use, want := range expectAliases {
		var cmd *cobra.Command
		for _, c := range objectCmd.Commands() {
			if strings.Split(c.Use, " ")[0] == use {
				cmd = c
				break
			}
		}
		if cmd == nil {
			t.Errorf("command %q not found", use)
			continue
		}
		if len(cmd.Aliases) != len(want) {
			t.Errorf("command %q: aliases = %v, want %v", use, cmd.Aliases, want)
			continue
		}
		seen := make(map[string]bool)
		for _, a := range cmd.Aliases {
			seen[a] = true
		}
		for _, a := range want {
			if !seen[a] {
				t.Errorf("command %q: missing alias %q, have %v", use, a, cmd.Aliases)
			}
		}
	}
}

func TestObjectCommandAliases_NoShadowedCollisions(t *testing.T) {
	t.Parallel()

	objectCmd := NewObjectCmd()
	names := make(map[string]string)
	for _, sub := range objectCmd.Commands() {
		name := sub.Name()
		if prev, exists := names[name]; exists {
			t.Errorf("duplicate command name %q under object (collides with %q)", name, prev)
		}
		names[name] = name
	}

	aliasOwners := make(map[string]string)
	for _, sub := range objectCmd.Commands() {
		for _, alias := range sub.Aliases {
			if owner, exists := names[alias]; exists {
				t.Errorf("alias %q on %q collides with sibling command %q under object", alias, sub.Name(), owner)
			}
			if prev, exists := aliasOwners[alias]; exists {
				t.Errorf("alias %q on %q collides with alias on %q under object", alias, sub.Name(), prev)
			}
			aliasOwners[alias] = sub.Name()
		}
	}

	pplanCmd := NewPPlanCmd()
	for _, alias := range pplanCmd.Aliases {
		if alias == "plan" {
			t.Errorf("pplan command must not declare shadowed alias %q (collides with root 'plan' command)", alias)
		}
	}

	auditor := qa.NewASTAuditor()
	for _, file := range []string{"create.go", "pplan.go", "alias_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("failed to audit %s: %v", file, err)
		}
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}
