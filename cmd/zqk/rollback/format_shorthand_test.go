package rollback

import (
	"bytes"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestRollbackCmd_ShortFormatFlagRegistered(t *testing.T) {
	cmd := NewRollbackCmd()
	f := cmd.PersistentFlags().Lookup("format")
	if f == nil {
		t.Fatal("expected persistent --format flag on rollback command")
	}
	if f.Shorthand != "f" {
		t.Fatalf("expected shorthand 'f' on rollback --format flag, got %q", f.Shorthand)
	}
}

func TestRollbackListCmd_ShortFormatFlag(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	for _, tc := range []string{"yaml", "json"} {
		t.Run("short_-f_"+tc, func(t *testing.T) {
			cmd := NewRollbackCmd()
			var out bytes.Buffer
			cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"list", "-f", tc})

			if err := cmd.Execute(); err != nil {
				t.Fatalf("rollback list -f %s failed: %v\nout=%s", tc, err, out.String())
			}
		})
	}
}
