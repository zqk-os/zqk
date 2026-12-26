package eval_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateTemplate_BoundaryRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		tmpl    *eval.EvalTemplate
		wantErr string
	}{
		{
			name:    "nil_template",
			tmpl:    nil,
			wantErr: "eval template cannot be nil",
		},
		{
			name:    "invalid_kind",
			tmpl:    &eval.EvalTemplate{Kind: "wrong_kind", TemplateID: "EVAL-1", Title: "T"},
			wantErr: "invalid kind",
		},
		{
			name: "invalid_rubric_item",
			tmpl: &eval.EvalTemplate{
				TemplateID:  "EVAL-2",
				Title:       "Bad Rubric",
				RubricItems: []eval.RubricItem{{ID: "", CheckType: eval.CheckTypeTextPresent}},
			},
			wantErr: "rubric_items[0]",
		},
		{
			name: "blank_dimension_name",
			tmpl: &eval.EvalTemplate{
				TemplateID: "EVAL-3",
				Title:      "Blank Dim",
				Dimensions: map[string]eval.DimensionSpec{"   ": {Weight: 1.0, Threshold: 3.0}},
			},
			wantErr: "dimension name cannot be blank",
		},
		{
			name: "negative_dimension_weight",
			tmpl: &eval.EvalTemplate{
				TemplateID: "EVAL-4",
				Title:      "Neg Weight",
				Dimensions: map[string]eval.DimensionSpec{"D1": {Weight: -0.2, Threshold: 3.0}},
			},
			wantErr: "must be in range [0.0, 1.0]",
		},
		{
			name: "weight_over_one",
			tmpl: &eval.EvalTemplate{
				TemplateID: "EVAL-5",
				Title:      "Over Weight",
				Dimensions: map[string]eval.DimensionSpec{"D1": {Weight: 1.2, Threshold: 3.0}},
			},
			wantErr: "must be in range [0.0, 1.0]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := eval.ValidateTemplate(tc.tmpl)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateTemplate(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestLoadTemplate_ValidationFailureFromYAML(t *testing.T) {
	t.Parallel()

	invalidPath := filepath.Join(t.TempDir(), "invalid_template.yaml")
	yamlDoc := "schema_version: 1\nkind: wrong_kind\ntemplate_id: EVAL-BAD\ntitle: Invalid Kind\n"
	if err := fileutil.WriteFile(invalidPath, []byte(yamlDoc), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid template: %v", err)
	}

	tmpl, err := eval.LoadTemplate(invalidPath)
	if err == nil || tmpl != nil {
		t.Fatalf("expected validation failure and nil template, got tmpl=%v err=%v", tmpl, err)
	}
	if !strings.Contains(err.Error(), "invalid eval template") {
		t.Fatalf("unexpected error: %v", err)
	}
}
