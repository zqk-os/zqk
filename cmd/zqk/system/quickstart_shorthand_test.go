package system

import (
	"bytes"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestQuickstartCmd_ShortFormatFlag(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())

	for _, tc := range []struct {
		name    string
		args    []string
		wantSub string
	}{
		{
			name:    "short -f yaml",
			args:    []string{"-f", "yaml"},
			wantSub: "title: ZQK Quickstart Guide",
		},
		{
			name:    "short -f json",
			args:    []string{"-f", "json"},
			wantSub: `"title": "ZQK Quickstart Guide"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewQuickstartCmd()
			var out bytes.Buffer
			cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(tc.args)

			if err := cmd.Execute(); err != nil {
				t.Fatalf("quickstart %v failed: %v", tc.args, err)
			}
			if !strings.Contains(out.String(), tc.wantSub) {
				t.Fatalf("expected output containing %q, got:\n%s", tc.wantSub, out.String())
			}
		})
	}
}

func TestCacheAuditCmd_ShortFormatFlagRegistered(t *testing.T) {
	cmd := NewCacheAuditCmd()
	f := cmd.Flags().ShorthandLookup("f")
	if f == nil || f.Name != "format" {
		t.Fatalf("expected -f shorthand bound to --format on cache-audit, got %+v", f)
	}
}
