package mcpkeepalive

import (
	"encoding/xml"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingPlistBuffer struct{}

func (failingPlistBuffer) Write([]byte) (int, error) {
	return 0, errors.New("injected buffer write failure")
}

func (failingPlistBuffer) String() string {
	return ""
}

func TestEscapePlistTextInto_HandlesWriterErrorExplicitly(t *testing.T) {
	t.Parallel()
	got := escapePlistTextInto(failingPlistBuffer{}, `a&b<c>"d"'e'`)
	want := `a&amp;b&lt;c&gt;&#34;d&#34;&#39;e&#39;`
	if got != want {
		t.Fatalf("escapePlistTextInto fallback = %q, want %q", got, want)
	}
}

func TestLaunchAgentTemplate_EscapesXMLCharacters(t *testing.T) {
	t.Parallel()
	tpl := LaunchAgentTemplate{
		Label:       `com.zqk.mcp<&>"'`,
		ProjectRoot: `/tmp/a&b/<repo>`,
		TCPAddr:     `127.0.0.1:7100&x`,
		Home:        `/Users/o'neil&co`,
	}
	body := tpl.Render()

	if strings.Contains(body, "<repo>") {
		t.Fatalf("expected <repo> to be XML-escaped in plist:\n%s", body)
	}
	if !strings.Contains(body, "&amp;") || !strings.Contains(body, "&lt;repo&gt;") {
		t.Fatalf("expected XML entities in rendered plist:\n%s", body)
	}

	// Verify the rendered plist is well-formed XML.
	dec := xml.NewDecoder(strings.NewReader(body))
	for {
		_, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("rendered plist is not valid XML: %v\n%s", err, body)
		}
	}
}

func TestKeepAlive_FilePermissionsAndNilClockAndCorruptRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ka := &KeepAlive{
		root: root,
		port: "7199",
		path: filepath.Join(root, ".zqk", "mcp", "daemon-7199.keepalive"),
		// clock intentionally nil to verify fallback to time.Now
	}

	if err := ka.Write(); err != nil {
		t.Fatalf("Write with nil clock: %v", err)
	}
	if !ka.IsFresh(time.Minute) {
		t.Fatal("expected IsFresh with nil clock to succeed")
	}

	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(ka.Path())
		if err != nil {
			t.Fatalf("Stat keepalive: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected keepalive mode 0600, got %#o", got)
		}
	}

	// Corrupt payload should fail Read and return false from IsFresh.
	if err := fileutil.WriteFile(ka.Path(), []byte("not-a-timestamp"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := ka.Read(); err == nil {
		t.Fatal("expected Read to fail on corrupt timestamp")
	}
	if ka.IsFresh(time.Minute) {
		t.Fatal("expected IsFresh to return false on corrupt timestamp")
	}
}
