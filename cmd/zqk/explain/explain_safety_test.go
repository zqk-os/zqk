package explain

import (
	"bytes"
	"strings"
	"testing"
)

func TestExplainCmd_RejectsUnsupportedFormat(t *testing.T) {
	t.Parallel()

	cmd := NewExplainCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--format", "bogus"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unsupported --format") {
		t.Fatalf("expected unsupported --format error, got %v", err)
	}
}
