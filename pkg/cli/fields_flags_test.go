package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestAddFieldsFlags_WithListKinds(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	AddFieldsFlags(cmd, true)
	for _, name := range []string{"list-kinds", "filterable", "sortable", "groupable", "specialized-only", "format"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("flag %q not added", name)
		}
	}
}

func TestAddFieldsFlags_WithoutListKinds(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	AddFieldsFlags(cmd, false)
	if cmd.Flags().Lookup("list-kinds") != nil {
		t.Error("list-kinds should not be added when includeListKinds is false")
	}
	for _, name := range []string{"filterable", "sortable", "groupable", "specialized-only", "format"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("flag %q not added", name)
		}
	}
}

func TestParseFieldsFlags(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	AddFieldsFlags(cmd, true)
	_ = cmd.Flags().Set("filterable", "true")
	_ = cmd.Flags().Set("format", "json")

	opts, err := ParseFieldsFlags(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Filterable {
		t.Error("expected Filterable true")
	}
	if opts.Format != "json" {
		t.Errorf("expected format json, got %q", opts.Format)
	}
	if opts.Sortable || opts.Groupable || opts.SpecializedOnly {
		t.Error("expected other bools false when not set")
	}
}

func TestParseFieldsFlags_DefaultFormat(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	AddFieldsFlags(cmd, false)
	opts, err := ParseFieldsFlags(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Format != "table" {
		t.Errorf("expected default format table, got %q", opts.Format)
	}
}

func TestFieldsHarnessFlagNames(t *testing.T) {
	t.Parallel()

	withList := FieldsHarnessFlagNames(true)
	if len(withList) != 6 || withList[0] != "list-kinds" {
		t.Errorf("expected 6 flags starting with list-kinds, got %v", withList)
	}

	withoutList := FieldsHarnessFlagNames(false)
	if len(withoutList) != 5 || withoutList[0] != "filterable" {
		t.Errorf("expected 5 flags starting with filterable, got %v", withoutList)
	}
}

func TestConfigureKindFieldsCmd(t *testing.T) {
	t.Parallel()

	// Nil command must not panic.
	ConfigureKindFieldsCmd(nil, nil, false, "k", "v")

	hb := DynamicHelpBuilder("List fields", "Detailed description").
		AddExample("All fields", "%s internal object_spec fields").
		ExcludeCommonFlags()

	cmd := &cobra.Command{Use: "fields [flags]"}
	ConfigureKindFieldsCmd(cmd, hb, false, "kind_validate", "parent_kind")

	if cmd.Annotations["kind_validate"] != "parent_kind" {
		t.Errorf("expected annotation kind_validate=parent_kind, got %q", cmd.Annotations["kind_validate"])
	}
	if cmd.Flags().Lookup("list-kinds") != nil {
		t.Error("list-kinds should not be registered when includeListKinds is false")
	}
	for _, name := range []string{"filterable", "sortable", "groupable", "specialized-only", "format"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("flag %q not registered", name)
		}
	}
	if cmd.Short != "List fields" {
		t.Errorf("expected Short to be applied by helpBuilder, got %q", cmd.Short)
	}
	if !strings.Contains(cmd.Long, "Examples:") {
		t.Errorf("expected Long to contain Examples section, got %q", cmd.Long)
	}
	if strings.Contains(cmd.Long, "Flags:") {
		t.Errorf("helpBuilder.ApplyToCommand must run before AddFieldsFlags so auto-discovered Flags are not injected before Examples; got Long=%q", cmd.Long)
	}
}
