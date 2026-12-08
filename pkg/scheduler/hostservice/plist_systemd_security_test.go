package hostservice

import (
	"encoding/xml"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestDarwinAdapter_InstallEscapesPlistXML(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/opt/a&b/<dir>")
	root := filepath.Join(home, "team&ops", "repo<1>")
	e := Entry{
		UnitLabel: "com.zqk.sched.test",
		AbsRoot:   root,
		BinaryRef: "/opt/bin</string><key>UserName</key><string>root",
	}
	if err := (DarwinAdapter{}).Install(e); err != nil {
		t.Fatalf("DarwinAdapter.Install failed: %v", err)
	}
	raw, err := fileutil.ReadFile(filepath.Join(home, "Library", "LaunchAgents", e.UnitLabel+".plist"))
	if err != nil {
		t.Fatalf("read plist: %v", err)
	}
	plist := string(raw)
	if strings.Contains(plist, "<key>UserName</key>") {
		t.Fatalf("XML injection succeeded in scheduler plist:\n%s", plist)
	}
	var parsed any
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("escaped scheduler plist is not valid XML: %v\n%s", err, plist)
	}
}

func TestLinuxAdapter_InstallStripsNewlinesAndQuotesSpaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	e := Entry{
		UnitLabel: "zqk-sched-test",
		AbsRoot:   "/srv/my repo\nExecStartPost=/bin/evil",
		BinaryRef: "/opt/my tools/zqk",
	}
	if err := (LinuxAdapter{}).Install(e); err != nil {
		t.Fatalf("LinuxAdapter.Install failed: %v", err)
	}
	raw, err := fileutil.ReadFile(filepath.Join(home, ".config", "systemd", "user", e.UnitLabel+".service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(raw)
	if strings.Contains(unit, "\nExecStartPost=") {
		t.Fatalf("newline directive injection not stripped:\n%s", unit)
	}
	if !strings.Contains(unit, `ExecStart="/opt/my tools/zqk" scheduler start --foreground`) {
		t.Fatalf("expected quoted ExecStart for binary with spaces:\n%s", unit)
	}
	wantEnv := `Environment="` + zqkenv.ProjectRoot().Name() + `=/srv/my repoExecStartPost=/bin/evil"`
	if !strings.Contains(unit, wantEnv) {
		t.Fatalf("expected quoted Environment %s in:\n%s", wantEnv, unit)
	}
}
