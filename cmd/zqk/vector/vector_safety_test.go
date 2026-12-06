package vector

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunVectorSteer_RejectsBlankTargetAndNonFiniteValues(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())

	cases := []struct {
		name string
		arg  string
		want string
	}{
		{"whitespace_only", "   ", "steering directive required"},
		{"empty_target_eq", "=0.5", "missing target vector"},
		{"empty_target_colon", ":0.5", "missing target vector"},
		{"nan_weight", "security=NaN", "must be a finite number"},
		{"pos_inf_delta", "security=+Inf", "must be a finite number"},
		{"neg_inf_delta", "security=-Inf", "must be a finite number"},
		{"inf_weight", "security:Inf", "must be a finite number"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewSteerCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{tc.arg})
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("expected error for %q, got nil", tc.arg)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %q", tc.want, err.Error())
			}
		})
	}
}

func TestWriteVectorStructured_SupportsYmlAlias(t *testing.T) {
	cmd := NewListCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	handled, err := writeVectorStructured(cmd, "YML", map[string]string{"status": "ok"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatal("expected yml alias to be handled")
	}
	if !strings.Contains(out.String(), "status: ok") {
		t.Fatalf("unexpected yaml output: %q", out.String())
	}
}
