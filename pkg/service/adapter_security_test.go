package service

import (
	"context"
	"encoding/xml"
	"errors"
	"strings"
	"testing"
)

func TestValidateServiceID_RejectsPathTraversalAndControlChars(t *testing.T) {
	t.Parallel()
	bad := []string{
		"",
		"   ",
		"../evil",
		"a/b",
		`a\b`,
		".hidden",
		"foo..bar",
		"svc\nExecStartPost=/bin/evil",
		"svc\rname",
		"svc\x00name",
	}
	for _, id := range bad {
		if err := ValidateServiceID(id); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("ValidateServiceID(%q) = %v, want ErrInvalidSpec", id, err)
		}
	}
	for _, good := range []string{"com.zqk.scheduler", "zqk-daemon_1"} {
		if err := ValidateServiceID(good); err != nil {
			t.Errorf("ValidateServiceID(%q) unexpected error: %v", good, err)
		}
	}
}

func TestAdapters_RejectTraversalIDOnInstallAndUninstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ld := &LaunchdAdapter{BaseDir: dir, AvailableFunc: func() bool { return false }}
	sd := &SystemdAdapter{UnitDir: dir, UserMode: true, AvailableFunc: func() bool { return false }}

	badSpec := ServiceSpec{ID: "../../escape", Executable: "/usr/bin/true"}
	if err := ld.Install(context.Background(), badSpec); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("LaunchdAdapter.Install traversal = %v, want ErrInvalidSpec", err)
	}
	if err := ld.Uninstall(context.Background(), "../../escape"); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("LaunchdAdapter.Uninstall traversal = %v, want ErrInvalidSpec", err)
	}
	if err := sd.Install(context.Background(), badSpec); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("SystemdAdapter.Install traversal = %v, want ErrInvalidSpec", err)
	}
	if err := sd.Uninstall(context.Background(), "../../escape"); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("SystemdAdapter.Uninstall traversal = %v, want ErrInvalidSpec", err)
	}
}

func TestLaunchdAdapter_PlistContentEscapesXMLAndSortsEnv(t *testing.T) {
	t.Parallel()
	ld := NewLaunchdAdapter()
	spec := ServiceSpec{
		ID:         "com.zqk.test",
		Executable: "/opt/my&app/<bin>",
		Arguments:  []string{"--arg", "</string><key>UserName</key><string>root"},
		WorkingDir: "/tmp/dir&1",
		Environment: map[string]string{
			"Z_KEY": "val&1",
			"A_KEY": "<tag>",
		},
		StandardOutPath:   "/tmp/out&1.log",
		StandardErrorPath: "/tmp/err<2>.log",
	}
	plist := ld.PlistContent(spec)
	if strings.Contains(plist, "<key>UserName</key>") {
		t.Fatalf("XML injection succeeded in plist:\n%s", plist)
	}
	// Must parse cleanly as well-formed XML
	var parsed any
	if err := xml.Unmarshal([]byte(plist), &parsed); err != nil {
		t.Fatalf("escaped plist is not valid XML: %v\n%s", err, plist)
	}
	if strings.Index(plist, "<key>A_KEY</key>") > strings.Index(plist, "<key>Z_KEY</key>") {
		t.Fatalf("expected deterministic sorted EnvironmentVariables in plist:\n%s", plist)
	}
}

func TestSystemdAdapter_UnitContentStripsNewlinesQuotesSpacesAndSortsEnv(t *testing.T) {
	t.Parallel()
	sd := NewSystemdAdapter(true)
	spec := ServiceSpec{
		ID:          "zqk-test",
		DisplayName: "My Service\nUser=root",
		Executable:  "/opt/my tools/zqk",
		Arguments:   []string{"daemon", "--dir", "/srv/my repo\nExecStartPost=/bin/evil"},
		WorkingDir:  "/srv/work\r\nUser=root",
		Environment: map[string]string{
			"Z_KEY": "v\"1\nExecStartPre=/bin/evil",
			"A_KEY": "clean",
		},
		StandardOutPath:   "/var/log/out.log\nGroup=root",
		StandardErrorPath: "/var/log/err.log",
	}
	unit := sd.UnitContent(spec)
	for _, injected := range []string{"\nUser=root", "\nExecStartPost=", "\nExecStartPre=", "\nGroup=root"} {
		if strings.Contains(unit, injected) {
			t.Fatalf("systemd directive injection %q not stripped:\n%s", injected, unit)
		}
	}
	if !strings.Contains(unit, `ExecStart="/opt/my tools/zqk" daemon --dir "/srv/my repoExecStartPost=/bin/evil"`) {
		t.Fatalf("expected quoted ExecStart arguments:\n%s", unit)
	}
	if strings.Index(unit, `Environment="A_KEY=clean"`) > strings.Index(unit, `Environment="Z_KEY=`) {
		t.Fatalf("expected deterministic sorted Environment lines:\n%s", unit)
	}
}
