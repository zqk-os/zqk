package shellcmd

import "testing"

func TestResolveShell_TrimsWhitespaceComspecAndCaseGoos(t *testing.T) {
	t.Parallel()

	path, flag := ResolveShell("windows", "   \t  ")
	if path != ShellPathWindows || flag != ShellFlagCWindows {
		t.Fatalf("ResolveShell(windows, whitespace) = (%q, %q), want (%q, %q)", path, flag, ShellPathWindows, ShellFlagCWindows)
	}

	path, flag = ResolveShell(" Windows ", `  C:\Windows\System32\cmd.exe  `)
	if path != `C:\Windows\System32\cmd.exe` || flag != ShellFlagCWindows {
		t.Fatalf("ResolveShell(trimmed) = (%q, %q), want (C:\\Windows\\System32\\cmd.exe, %q)", path, flag, ShellFlagCWindows)
	}
}
