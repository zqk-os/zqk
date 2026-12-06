package shellcmd

import (
	"slices"
	"testing"
)

func TestResolveShell_TrimsWhitespaceComspec(t *testing.T) {
	t.Parallel()

	path, flag := ResolveShell("windows", "   \t ")
	if path != ShellPathWindows || flag != ShellFlagCWindows {
		t.Fatalf("expected fallback (%q, %q) for whitespace COMSPEC, got (%q, %q)", ShellPathWindows, ShellFlagCWindows, path, flag)
	}

	path, flag = ResolveShell("windows", `  C:\Windows\System32\cmd.exe  `)
	if path != `C:\Windows\System32\cmd.exe` || flag != ShellFlagCWindows {
		t.Fatalf("expected trimmed COMSPEC, got (%q, %q)", path, flag)
	}
}

func TestNeedsShellAndArgv_CarriageReturn(t *testing.T) {
	t.Parallel()

	cmd := "echo hi\recho bye"
	if !NeedsShell(cmd) {
		t.Fatalf("expected NeedsShell(%q) == true", cmd)
	}
	want := []string{ShellPath, ShellFlagC, cmd}
	if got := Argv(cmd); !slices.Equal(got, want) {
		t.Fatalf("Argv(%q) = %#v, want %#v", cmd, got, want)
	}
}
