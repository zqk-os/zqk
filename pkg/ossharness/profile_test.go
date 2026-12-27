package ossharness

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfileRoundTripOmitsSecrets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	in := Profile{
		SeatID:     "oss-ollama",
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		AccountID:  "ACC-AGENT-OSS-OLLAMA",
		Provider:   ProviderOllama,
		Endpoint:   "http://127.0.0.1:11434",
		APIBaseURL: "http://127.0.0.1:11434/v1",
		Model:      "qwen2.5-coder:7b",
		APIKeyEnv:  "MY_GATEWAY_KEY",
		MCPCommand: "zqk mcp serve",
		Vendor:     "ollama",
	}
	path, err := WriteProfile(root, in)
	if err != nil {
		t.Fatalf("WriteProfile: %v", err)
	}
	if want := filepath.Join(root, ".zqk", "state", "agent_harness", "oss-ollama.json"); path != want {
		t.Fatalf("profile path %q, want %q", path, want)
	}
	info, err := fileutil.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("profile mode %v is group/world readable", perm)
	}
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "api_key\"") {
		t.Fatalf("profile persists an api_key field: %s", raw)
	}
	out, err := ReadProfile(root, "oss-ollama")
	if err != nil {
		t.Fatalf("ReadProfile: %v", err)
	}
	if out.Model != in.Model || out.APIKeyEnv != "MY_GATEWAY_KEY" || out.Schema != ProfileSchema || out.UpdatedAt == "" {
		t.Fatalf("round trip mismatch: %+v", out)
	}
}

func TestProfileRejectsBadSeat(t *testing.T) {
	t.Parallel()
	if _, err := WriteProfile(t.TempDir(), Profile{SeatID: "../escape"}); !errors.Is(err, ErrInvalidSeat) {
		t.Fatalf("WriteProfile bad seat err = %v", err)
	}
	if _, err := ReadProfile(t.TempDir(), "oss-missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadProfile missing err = %v, want not-exist", err)
	}
}
