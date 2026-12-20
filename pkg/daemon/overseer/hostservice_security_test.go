package overseer

import (
	"encoding/xml"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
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

func TestOverseerServiceSpec_OmitsBareAccountAPIKey(t *testing.T) {
	t.Parallel()
	spec := OverseerServiceSpec("/tmp/zqk-overseer-root", "/tmp/zqk-overseer-root/bin/zqk")
	if got := spec.Environment[zqkenv.APIKey().Name()]; got != "" {
		t.Fatalf("overseer must not inject %s; bare account IDs are rejected fail-closed, got %q", zqkenv.APIKey().Name(), got)
	}
}

func TestDefaultDaemonSpecs_PrivilegedWriterOmitsBareAccountAPIKey(t *testing.T) {
	t.Parallel()
	for _, spec := range DefaultDaemonSpecs() {
		if spec.Name != "privileged-writer" {
			continue
		}
		if got := spec.Env[zqkenv.APIKey().Name()]; got != "" {
			t.Fatalf("privileged-writer must not inject %s; got %q", zqkenv.APIKey().Name(), got)
		}
		return
	}
	t.Fatal("privileged-writer daemon spec missing")
}

func TestLaunchdTemplates_OmitBareAccountAPIKey(t *testing.T) {
	t.Parallel()
	root := findOverseerGoModRoot(t)
	for _, rel := range []string{
		filepath.Join("scripts", "launchd", "com.zqk.overseer.plist"),
		filepath.Join("scripts", "launchd", "com.zqk.privileged-writer.plist"),
	} {
		body, err := fileutil.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if strings.Contains(string(body), zqkenv.APIKey().Name()) {
			t.Fatalf("%s must not pin %s; daemons authenticate via signed credentials", rel, zqkenv.APIKey().Name())
		}
	}
}

func findOverseerGoModRoot(t *testing.T) string {
	t.Helper()
	dir, err := fileutil.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("go.mod not found")
	return ""
}
