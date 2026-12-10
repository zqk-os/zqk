package kindpack

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestKindPackInstall_NilAndEmptyArgsGuards(t *testing.T) {
	t.Parallel()

	cmd := newInstallCmd()
	if err := cmd.RunE(nil, []string{"pack.tar.gz"}); err == nil {
		t.Fatal("expected error for nil command")
	}
	if err := cmd.RunE(&cobra.Command{}, nil); err == nil {
		t.Fatal("expected error for empty args")
	}
	if err := cmd.RunE(&cobra.Command{}, []string{"   "}); err == nil {
		t.Fatal("expected error for blank pack path")
	}
}
