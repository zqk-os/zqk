package sync

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func isolateSyncTest(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
}

func TestNewSyncCmd_Structure(t *testing.T) {
	cmd := NewSyncCmd()
	if cmd.Use != "sync" {
		t.Errorf("unexpected Use: %s", cmd.Use)
	}

	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}

	for _, expected := range []string{"github", "linear", "status"} {
		if !subcommands[expected] {
			t.Errorf("expected subcommand %s to be registered", expected)
		}
	}
}

func TestSyncCmd_DryRunGitHub(t *testing.T) {
	isolateSyncTest(t)
	cmd := NewSyncCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"github", "--repo", "zqk-os/zqk", "--dry-run"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error executing dry-run: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "DRY-RUN") || !strings.Contains(output, "zqk-os/zqk") {
		t.Errorf("expected dry-run output mentioning repo, got: %s", output)
	}
}

func TestSyncCmd_DryRunLinear(t *testing.T) {
	isolateSyncTest(t)
	cmd := NewSyncCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"linear", "--team", "ENG", "--dry-run"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error executing dry-run: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "DRY-RUN") || !strings.Contains(output, "ENG") {
		t.Errorf("expected dry-run output mentioning team, got: %s", output)
	}
}

// Regression (#2702): CLI_SYNC_AND_OBSERVER_AGENT_GUIDE.md must match the actual
// `zqk sync` subcommand surface and must not document removed/non-existent flags.
func TestSyncGuide_MatchesRealCLISurface(t *testing.T) {
	guidePath := filepath.Join("..", "..", "..", "docs", "guides", "CLI_SYNC_AND_OBSERVER_AGENT_GUIDE.md")
	raw, err := fileutil.ReadFile(guidePath)
	if err != nil {
		t.Fatalf("read sync guide: %v", err)
	}
	content := string(raw)

	for _, forbidden := range []string{"--adapter", "--pull-only", "--push-only"} {
		if strings.Contains(content, forbidden) {
			t.Errorf("sync guide must not advertise unsupported flag %q (#2702)", forbidden)
		}
	}
	for _, required := range []string{"zqk sync github", "zqk sync linear", "zqk sync status", "origin_system"} {
		if !strings.Contains(content, required) {
			t.Errorf("sync guide must document %q (#2702)", required)
		}
	}
}
