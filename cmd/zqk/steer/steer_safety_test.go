package steer

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunSteer_RejectsBlankIntentAndSupportsYmlAlias(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())

	cmd := NewSteerCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"   "})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "cannot be blank") {
		t.Fatalf("expected blank intent error, got: %v", err)
	}

	out.Reset()
	handled, err := writeSteerStructured(cmd, "YML", map[string]string{"mode": "test"})
	if err != nil || !handled {
		t.Fatalf("expected yml alias to succeed, handled=%v err=%v", handled, err)
	}
	if !strings.Contains(out.String(), "mode: test") {
		t.Fatalf("unexpected yaml output: %q", out.String())
	}
}
