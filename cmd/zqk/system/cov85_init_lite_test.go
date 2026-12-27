package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/configsync"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestCov85Init_InstallLiteComplianceHooks_TargetsAndErrors(t *testing.T) {
	root := t.TempDir()
	cov85InitMkdir(t, filepath.Join(root, ".agent"))
	written, skipped, err := installLiteComplianceHooks(root, false)
	if err != nil || len(written) != 2 || len(skipped) != 0 {
		t.Fatalf("first install = (%v, %v, %v), want both .agents and .agent hooks written", written, skipped, err)
	}
	written, skipped, err = installLiteComplianceHooks(root, false)
	if err != nil || len(written) != 0 || len(skipped) != 2 {
		t.Fatalf("second install = (%v, %v, %v), want both hooks kept", written, skipped, err)
	}

	blocked := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(blocked, ".agents"), "not a directory")
	if _, _, err := installLiteComplianceHooks(blocked, false); err == nil || !strings.Contains(err.Error(), "failed creating hook directory") {
		t.Fatalf("install under file .agents = %v, want hook directory error", err)
	}

	dirTarget := t.TempDir()
	cov85InitMkdir(t, filepath.Join(dirTarget, ".agents", "hooks.json"))
	if _, _, err := installLiteComplianceHooks(dirTarget, true); err == nil || !strings.Contains(err.Error(), "failed writing hook file") {
		t.Fatalf("forced install over hooks.json directory = %v, want write error", err)
	}
}

func TestCov85Init_EnsureLiteProjectConfig_Errors(t *testing.T) {
	root := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(root, paths.ConfigDir), "not a directory")
	if _, err := ensureLiteProjectConfig(root, false); err == nil || !strings.Contains(err.Error(), "failed creating config directory") {
		t.Fatalf("ensureLiteProjectConfig with file config dir = %v, want mkdir error", err)
	}

	dirCfg := t.TempDir()
	cov85InitMkdir(t, filepath.Join(dirCfg, paths.ConfigDir, paths.ZqkConfigFileName))
	if _, err := ensureLiteProjectConfig(dirCfg, true); err == nil || !strings.Contains(err.Error(), "failed writing lite config") {
		t.Fatalf("ensureLiteProjectConfig over config directory = %v, want write error", err)
	}
}

func TestCov85Init_RunLiteInit_Failures(t *testing.T) {
	cases := []struct {
		name      string
		useCwd    bool
		force     bool
		withHooks bool
		blocker   string
		mkdir     bool
		wantErr   string
	}{
		{name: "cwd root with data file", useCwd: true, blocker: paths.ProjectDataDir, wantErr: "failed creating lite workspace directories"},
		{name: "nested child root", blocker: filepath.Join("child", paths.ProjectDataDir), mkdir: true, wantErr: "cannot initialize lite workspace"},
		{name: "config file", blocker: paths.ConfigDir, wantErr: "failed configuring lite profile"},
		{name: "gitignore directory", blocker: ".gitignore", mkdir: true, wantErr: "failed updating .gitignore"},
		{name: "hooks blocked", force: true, withHooks: true, blocker: filepath.Join(".agents", "hooks.json"), mkdir: true, wantErr: "failed installing zgrep compliance hooks"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := cov85InitUnboundRoots(t)
			blocker := filepath.Join(dir, tc.blocker)
			if tc.mkdir {
				cov85InitMkdir(t, blocker)
			} else {
				cov85InitWriteFile(t, blocker, "blocks a directory")
			}
			rootArg := dir
			if tc.useCwd {
				rootArg = ""
			}
			cmd := &cobra.Command{}
			cmd.SetOut(&bytes.Buffer{})
			err := runLiteInit(cmd, rootArg, tc.force, false, tc.withHooks)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runLiteInit = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCov85Init_EnsureCommandTimeoutsConfig_Branches(t *testing.T) {
	cov85InitUnboundRoots(t)
	logger := cov85InitLogger()

	blocked := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(blocked, paths.ConfigDir), "not a directory")
	if err := EnsureCommandTimeoutsConfig(blocked, false, logger); err == nil {
		t.Fatal("EnsureCommandTimeoutsConfig with file config dir succeeded, want error")
	}

	root := t.TempDir()
	target := filepath.Join(root, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
	cov85InitWriteFile(t, target, "custom: true\n")
	if err := EnsureCommandTimeoutsConfig(root, false, logger); err != nil {
		t.Fatalf("EnsureCommandTimeoutsConfig without force: %v", err)
	}
	if got := cov85InitReadFile(t, target); got != "custom: true\n" {
		t.Fatalf("existing timeouts were rewritten without force: %q", got)
	}
	if err := EnsureCommandTimeoutsConfig(root, true, logger); err != nil {
		t.Fatalf("EnsureCommandTimeoutsConfig with force: %v", err)
	}
	if got := cov85InitReadFile(t, target); !strings.Contains(got, "pattern:") {
		t.Fatalf("forced timeouts content = %q, want shipped rules", got)
	}

	dirTarget := t.TempDir()
	cov85InitMkdir(t, filepath.Join(dirTarget, paths.ConfigDir, paths.CommandTimeoutsConfigFile))
	if err := EnsureCommandTimeoutsConfig(dirTarget, true, logger); err == nil {
		t.Fatal("EnsureCommandTimeoutsConfig over a directory succeeded, want write error")
	}
}

func TestCov85Init_RunInitGutCheck_NilContextReportsMissingConfigs(t *testing.T) {
	var ctx context.Context
	findings, err := RunInitGutCheck(ctx, t.TempDir(), buildScratchInitRootCommand())
	if err != nil {
		t.Fatalf("RunInitGutCheck: %v", err)
	}
	if !configsync.HasErrors(findings) {
		t.Fatalf("RunInitGutCheck on empty project findings = %+v, want missing-config errors", findings)
	}
}
