package object

import (
	stdctx "context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func executeKindFields(t *testing.T, kind string, args ...string) (string, error) {
	t.Helper()
	var buf strings.Builder
	objectCmd := &cobra.Command{Use: "object"}
	kindCmd := NewKindCmdForKind(kind)
	objectCmd.AddCommand(kindCmd)
	objectCmd.SetArgs(append([]string{kind, "fields"}, args...))
	objectCmd.SetOut(&buf)
	objectCmd.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(stdctx.Background(), &buf)
	err := objectCmd.ExecuteContext(ctx)
	return buf.String(), err
}

func TestKindFieldsReleaseCoverage_ListsFieldsForKind(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)

	for _, format := range []string{"table", "json", "yaml"} {
		out, err := executeKindFields(t, "backlog_item", "--format", format)
		if err != nil {
			t.Errorf("kind fields %s: %v\n%s", format, err, out)
			continue
		}
		for _, want := range []string{"title", "status"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s field output missing %q:\n%s", format, want, out)
			}
		}
	}
	for _, flag := range []string{"--filterable", "--sortable", "--groupable", "--specialized-only"} {
		out, err := executeKindFields(t, "backlog_item", flag)
		if err != nil {
			t.Errorf("fields %s: %v\n%s", flag, err, out)
		}
	}

	if _, err := executeKindFields(t, "not_a_real_kind"); err == nil {
		t.Error("unknown kind should fail")
	}

	generic := NewKindCmd()
	root := &cobra.Command{Use: "object"}
	root.AddCommand(generic)
	var genericOut strings.Builder
	root.SetOut(&genericOut)
	root.SetArgs([]string{"<kind>", "requirement", "fields"})
	if err := root.ExecuteContext(pkgctx.WithCommandOutputWriter(stdctx.Background(), &genericOut)); err != nil {
		t.Logf("generic kind fields: %v", err)
	} else if !strings.Contains(genericOut.String(), "title") {
		t.Errorf("generic kind fields output:\n%s", genericOut.String())
	}

	orphan := &cobra.Command{Use: "fields"}
	if err := runKindFields(orphan, nil); err == nil || !strings.Contains(err.Error(), "subcommand of a kind") {
		t.Errorf("orphan fields command error = %v", err)
	}

	parent := &cobra.Command{Use: "kind"}
	child := &cobra.Command{Use: "fields"}
	parent.AddCommand(child)
	if err := runKindFields(child, nil); err == nil || !strings.Contains(err.Error(), "kind is required") {
		t.Errorf("missing kind error = %v", err)
	}

	objectParent := &cobra.Command{Use: "object"}
	pathKind := &cobra.Command{Use: "backlog_item"}
	pathFields := newKindFieldsCmd()
	objectParent.AddCommand(pathKind)
	pathKind.AddCommand(pathFields)
	pathFields.SetContext(pkgctx.WithCommandOutputWriter(stdctx.Background(), &strings.Builder{}))
	if err := runKindFields(pathFields, nil); err != nil {
		t.Errorf("kind resolved from command path: %v", err)
	}

	matches, _ := kindCompletion(child, nil, "backlog")
	found := false
	for _, m := range matches {
		if m == "backlog_item" {
			found = true
		}
		if !strings.HasPrefix(m, "backlog") {
			t.Errorf("completion %q does not match prefix", m)
		}
	}
	if !found {
		t.Errorf("kind completion missing backlog_item: %v", matches)
	}
	if matches, _ := kindCompletion(child, []string{"backlog_item"}, ""); len(matches) != 0 {
		t.Errorf("completion with existing argument = %v", matches)
	}

	kindCmd := &cobra.Command{Use: "backlog_item", Annotations: map[string]string{objects.FieldKeyKind: "backlog_item"}}
	groupCmd := &cobra.Command{Use: "list"}
	kindCmd.AddCommand(groupCmd)
	candidates, _ := completeGroupBy(groupCmd, nil, "")
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			t.Errorf("empty group-by candidate in %v", candidates)
		}
	}
	if candidates, _ := completeGroupBy(&cobra.Command{Use: "list"}, nil, ""); len(candidates) != 0 {
		t.Errorf("group-by completion without kind = %v", candidates)
	}
}
