package agent

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsLoopbackEndpoint(t *testing.T) {
	cases := map[string]bool{
		"http://localhost:11434":      true,
		"http://127.0.0.1:11434":      true,
		"http://[::1]:11434":          true,
		"http://10.0.0.5:11434":       false,
		"http://ollama.internal:8080": false,
		"http://[::1":                 false,
	}
	for endpoint, want := range cases {
		if got := isLoopbackEndpoint(endpoint); got != want {
			t.Errorf("isLoopbackEndpoint(%q) = %t, want %t", endpoint, got, want)
		}
	}
}

// installFakeOllama puts an `ollama` file with the given content first on PATH.
func installFakeOllama(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	if err := fileutil.WriteExecutableFile(filepath.Join(dir, "ollama"), []byte(content)); err != nil {
		t.Fatalf("install fake ollama: %v", err)
	}
	t.Setenv("PATH", dir)
}

func TestStartOllamaServe_FailsClosed(t *testing.T) {
	cases := []struct {
		name     string
		ollama   string
		endpoint string
		root     func(t *testing.T) string
		want     string
	}{
		{"not installed", "", "http://127.0.0.1:11434", func(t *testing.T) string { return t.TempDir() }, "not installed"},
		{"invalid endpoint", "#!/bin/sh\nexit 0\n", "http://[::1", func(t *testing.T) string { return t.TempDir() }, "invalid endpoint"},
		{"log dir blocked", "#!/bin/sh\nexit 0\n", "http://127.0.0.1:11434", launchRootWithFileAt(paths.ProjectDataDir), "create"},
		{"log file is a directory", "#!/bin/sh\nexit 0\n", "http://127.0.0.1:11434", launchRootWithDirAt(paths.ProjectDataDir, paths.LogsDir, "agent-launch", "ollama-serve.log"), "open"},
		{"binary cannot execute", "not an executable format", "http://127.0.0.1:11434", func(t *testing.T) string { return t.TempDir() }, "serve"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ollama == "" {
				t.Setenv("PATH", t.TempDir())
			} else {
				installFakeOllama(t, tc.ollama)
			}
			err := startOllamaServe(tc.root(t), tc.endpoint)
			if err == nil || !strings.Contains(err.Error(), "--start-server") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("startOllamaServe err = %v, want --start-server failure mentioning %q", err, tc.want)
			}
		})
	}
}

func TestStartOllamaServe_StartsInstalledBinaryAndLogs(t *testing.T) {
	installFakeOllama(t, "#!/bin/sh\nexit 0\n")
	root := t.TempDir()
	if err := startOllamaServe(root, "http://127.0.0.1:11434"); err != nil {
		t.Fatalf("startOllamaServe: %v", err)
	}
	logPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "agent-launch", "ollama-serve.log")
	if _, err := fileutil.Stat(logPath); err != nil {
		t.Fatalf("serve log not created: %v", err)
	}
}

func launchRootWithFileAt(rel ...string) func(t *testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		if err := fileutil.WriteSecureFile(filepath.Join(append([]string{root}, rel...)...), []byte("blocker\n")); err != nil {
			t.Fatalf("seed blocker: %v", err)
		}
		return root
	}
}

func launchRootWithDirAt(rel ...string) func(t *testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(append([]string{root}, rel...)...)); err != nil {
			t.Fatalf("seed directory: %v", err)
		}
		return root
	}
}

func TestAgentLaunch_StartServerFailuresFailClosed(t *testing.T) {
	fx := newLaunchFixture(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	startErr := errors.New("ollama refused to start")

	launchStartOllamaServer = func(string, string) error { return startErr }
	if _, out, err := fx.launch(t, "--endpoint", dead.URL, "--start-server", "--dry-run"); !errors.Is(err, startErr) {
		t.Fatalf("starter failure err = %v, want the starter error\n%s", err, out)
	}

	starts := 0
	launchStartOllamaServer = func(string, string) error { starts++; return nil }
	_, out, err := fx.launch(t, "--endpoint", dead.URL, "--start-server", "--dry-run", "--probe-timeout", "1s")
	if err == nil || !strings.Contains(err.Error(), "did not become healthy") {
		t.Fatalf("never-healthy err = %v, want probe-timeout failure\n%s", err, out)
	}
	if starts != 1 {
		t.Fatalf("starter invoked %d times, want 1", starts)
	}
	if fx.profileExists("oss-ollama") {
		t.Fatal("a failed --start-server launch must not seat the model")
	}
}
