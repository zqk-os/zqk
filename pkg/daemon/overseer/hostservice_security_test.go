package overseer

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestGenerateLaunchdPlist_EscapesXMLSpecialChars(t *testing.T) {
	t.Parallel()
	root := "/srv/team&ops/repo<1>"
	exe := "/opt/bin</string><key>UserName</key><string>root"
	plist := GenerateLaunchdPlist(root, exe)
	if strings.Contains(plist, "<key>UserName</key>") {
		t.Fatalf("XML injection succeeded in overseer plist:\n%s", plist)
	}
	var parsed any
	if err := xml.Unmarshal([]byte(plist), &parsed); err != nil {
		t.Fatalf("overseer plist is not valid XML: %v\n%s", err, plist)
	}
}

func TestGenerateSystemdService_StripsNewlinesAndQuotesSpaces(t *testing.T) {
	t.Parallel()
	root := "/srv/my repo\nExecStartPost=/bin/evil"
	exe := "/opt/my tools/zqk"
	unit := GenerateSystemdService(root, exe)
	if strings.Contains(unit, "\nExecStartPost=") {
		t.Fatalf("newline directive injection not stripped:\n%s", unit)
	}
	if !strings.Contains(unit, `ExecStart="/opt/my tools/zqk" daemon run`) {
		t.Fatalf("expected quoted ExecStart for binary with spaces:\n%s", unit)
	}
	if !strings.Contains(unit, `Environment="ZQK_PROJECT_ROOT=/srv/my repoExecStartPost=/bin/evil"`) {
		t.Fatalf("expected quoted Environment for root with spaces:\n%s", unit)
	}
}
