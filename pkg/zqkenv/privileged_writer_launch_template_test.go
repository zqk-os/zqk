package zqkenv_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPrivilegedWriterLaunchAgentTemplatePinsDaemonEnv(t *testing.T) {
	t.Parallel()
	root := findGoModRoot(t)
	plist := filepath.Join(root, "scripts", "launchd", "com.zqk.privileged-writer.plist")
	data, err := fileutil.ReadFile(plist)
	if err != nil {
		t.Fatalf("read launchd template: %v", err)
	}
	body := string(data)
	key := "<key>" + zqkenv.IsDaemon().Name() + "</key>"
	idx := strings.Index(body, key)
	if idx < 0 {
		t.Fatalf("template must include EnvironmentVariables key %s", zqkenv.IsDaemon().Name())
	}
	window := body[idx:]
	if len(window) > 160 {
		window = window[:160]
	}
	if !strings.Contains(window, "<string>"+"1"+"</string>") {
		t.Fatalf("template must set %s to %s immediately after the key", zqkenv.IsDaemon().Name(), "1")
	}
	if !strings.Contains(body, "<string>"+zqkenv.PrivilegedWriterCLIGroup+"</string>") ||
		!strings.Contains(body, "<string>"+zqkenv.PrivilegedWriterCLIVerb+"</string>") {
		t.Fatal("template ProgramArguments must include object daemon")
	}
}

func findGoModRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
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
