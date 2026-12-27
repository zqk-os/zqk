package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDoctorHelpersReleaseCoverage_ResolveHostsAndConfigPaths(t *testing.T) {
	root := t.TempDir()
	if got := resolveDoctorHost(root, "cursor"); got != nodesovereignty.HostCursor {
		t.Errorf("explicit cursor host = %q", got)
	}
	if got := doctorConfigPathForHost(root, nodesovereignty.HostClaudeCode); got != filepath.Join(root, ".mcp.json") {
		t.Errorf("claude config path = %q", got)
	}
	paths := map[string]string{
		nodesovereignty.HostCursor: filepath.Join(root, ".cursor", "mcp.json"),
		"ide":                      filepath.Join(root, ".ide", "mcp.json"),
		"cline":                    filepath.Join(root, ".cline", "mcp_settings.json"),
		"roo_code":                 filepath.Join(root, ".roo", "mcp.json"),
		"other":                    filepath.Join(root, ".mcp.json"),
	}
	for host, want := range paths {
		if got := doctorConfigPathForHost(root, host); got != want {
			t.Errorf("config path for %s = %q, want %q", host, got, want)
		}
	}
	names := map[string]string{
		nodesovereignty.HostClaudeCode:  "claude-code",
		nodesovereignty.HostCursor:      "cursor",
		nodesovereignty.HostAntigravity: "antigravity",
		"other":                         "mcp-doctor",
	}
	for host, want := range names {
		if got := doctorClientNameForHost(host); got != want {
			t.Errorf("client name for %s = %q, want %q", host, got, want)
		}
	}

	if err := fileutil.MkdirAll(filepath.Join(root, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, ".cursor", "mcp.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := resolveDoctorHost(root, ""); got == "" {
		t.Error("detected host should not be empty")
	}
}

func TestDoctorHelpersReleaseCoverage_BinaryDetectionAndProbeDiagnostics(t *testing.T) {
	root := t.TempDir()
	if isExecutableFile(filepath.Join(root, "missing")) || isExecutableFile(root) {
		t.Error("missing files and directories are not executable files")
	}
	bin := filepath.Join(root, "bin", "zqk-doctor-test-binary")
	if err := fileutil.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !isExecutableFile(bin) {
		t.Error("file with execute permission should be executable")
	}
	if got, ok := resolvePortableMCPBinary(root, "zqk-doctor-test-binary"); !ok || got != bin {
		t.Errorf("portable binary = %q, %v", got, ok)
	}
	if got, ok := resolvePortableMCPBinary(root, "zqk-binary-that-does-not-exist-anywhere"); ok || got != "" {
		t.Errorf("missing binary = %q, %v", got, ok)
	}
	plain := filepath.Join(root, "plain.txt")
	if err := fileutil.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isExecutableFile(plain) {
		t.Error("file without execute permission should not be executable")
	}

	buf := &lockedDoctorBuffer{}
	if n, err := buf.Write([]byte("hello ")); err != nil || n != 6 {
		t.Errorf("buffer write = %d, %v", n, err)
	}
	_, _ = buf.Write([]byte("doctor"))
	if buf.String() != "hello doctor" {
		t.Errorf("buffer = %q", buf.String())
	}

	cases := []struct {
		err     error
		skipped bool
		want    string
	}{
		{context.DeadlineExceeded, true, "skipped: parent deadline exceeded"},
		{context.DeadlineExceeded, false, "parent deadline exceeded during probe"},
		{context.Canceled, true, "skipped: parent context canceled"},
		{context.Canceled, false, "parent context canceled during probe"},
	}
	for _, tc := range cases {
		if got := parentCancelProbeError(tc.err, tc.skipped); got != tc.want {
			t.Errorf("cancel error = %q, want %q", got, tc.want)
		}
	}

	writeErr := errors.New("broken pipe")
	if err := resolveDoctorProbeError(writeErr, doctorProbeReadResult{}); err == nil || !strings.Contains(err.Error(), "write pipelined requests: broken pipe") {
		t.Errorf("write error = %v", err)
	}
	readErr := errors.New("stdout pollution")
	if err := resolveDoctorProbeError(writeErr, doctorProbeReadResult{hasDiagnostic: true, err: readErr}); !errors.Is(err, readErr) {
		t.Errorf("diagnostic error = %v", err)
	}
	if err := resolveDoctorProbeError(nil, doctorProbeReadResult{err: readErr}); !errors.Is(err, readErr) {
		t.Errorf("read error = %v", err)
	}

	if err := classifyMalformedStdioLine([]byte(`{"jsonrpc":"2.0"} {"jsonrpc":"2.0"}`)); err == nil || !strings.Contains(err.Error(), "interleaved JSON-RPC frames") {
		t.Errorf("interleaved frames = %v", err)
	}
	if err := classifyMalformedStdioLine([]byte("Server starting\n")); err == nil || !strings.Contains(err.Error(), "non-JSON stdout pollution: Server starting") {
		t.Errorf("pollution = %v", err)
	}

	if got := doctorLineTruncation.Apply("a\nb", 0); got != "" {
		t.Errorf("zero length truncation = %q", got)
	}
	if got := doctorLineTruncation.Apply("a\nb", 10); got != "a b" {
		t.Errorf("newline replacement = %q", got)
	}
	if got := doctorLineTruncation.Apply("abcdef", 3); got != "abc..." {
		t.Errorf("truncation = %q", got)
	}
}

func TestDoctorHelpersReleaseCoverage_SnapshotGlobalConfigsAndAuditPins(t *testing.T) {
	home := t.TempDir()
	targets := collectGlobalConfigSnapshotTargets(home)
	if targets["Antigravity (Global)"] != filepath.Join(home, ".gemini", "antigravity", "mcp_config.json") {
		t.Errorf("antigravity target = %q", targets["Antigravity (Global)"])
	}
	if targets["Windsurf (Global)"] != filepath.Join(home, ".codeium", "windsurf", "mcp_config.json") {
		t.Errorf("windsurf target = %q", targets["Windsurf (Global)"])
	}
	_ = collectGlobalConfigSnapshotTargets("")

	configPath := filepath.Join(home, "config.json")
	content := []byte(`{"mcpServers":{}}`)
	if err := fileutil.WriteStandardFile(configPath, content); err != nil {
		t.Fatal(err)
	}
	snap := snapshotGlobalConfigs(map[string]string{
		"present": configPath,
		"missing": filepath.Join(home, "missing.json"),
		"dir":     home,
	})
	sum := sha256.Sum256(content)
	if !snap["present"].Exists || snap["present"].Size != int64(len(content)) || snap["present"].SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("present snapshot = %+v", snap["present"])
	}
	if snap["missing"].Exists || snap["dir"].Exists {
		t.Errorf("missing or directory snapshot reported as existing: %+v", snap)
	}

	project := t.TempDir()
	audit := runDoctorCrossRootAudit(project, home)
	for _, pin := range audit.HostGlobalPins {
		if pin.Scope != "global" {
			t.Errorf("global pin scope = %q", pin.Scope)
		}
	}
}
