package nodesovereignty

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundaryPinAdapter struct {
	vendor   string
	isGlobal bool
	pin      string
	global   string
}

func (s boundaryPinAdapter) Vendor() string                     { return s.vendor }
func (s boundaryPinAdapter) IsGlobalConfig(string, string) bool { return s.isGlobal }
func (s boundaryPinAdapter) ReadPin(string) string              { return s.pin }
func (s boundaryPinAdapter) GlobalConfigPath() string           { return s.global }

func TestRecordHopAndHasRecentHop_Boundaries(t *testing.T) {
	fromRoot := t.TempDir()
	toRoot := t.TempDir()

	var notifiedRoot, notifiedActor, notifiedMsg string
	origNotifier := FeedNotifier
	SetFeedNotifier(func(projectRoot, actor, message string) {
		notifiedRoot = projectRoot
		notifiedActor = actor
		notifiedMsg = message
	})
	t.Cleanup(func() { SetFeedNotifier(origNotifier) })

	if err := RecordHop(fromRoot, toRoot, "", ""); err != nil {
		t.Fatalf("RecordHop error: %v", err)
	}
	if notifiedRoot != filepath.Clean(toRoot) || notifiedActor != "cli" || !strings.Contains(notifiedMsg, "explicit_use") {
		t.Fatalf("unexpected FeedNotifier call: root=%q actor=%q msg=%q", notifiedRoot, notifiedActor, notifiedMsg)
	}
	if !HasRecentHop(toRoot, 0) {
		t.Fatal("expected HasRecentHop(maxAge=0) to return true for fresh hop")
	}

	// Corrupt JSON -> false.
	hopPath := hopStatePath(toRoot)
	if err := fileutil.WriteFile(hopPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatal("expected false for corrupt hop JSON")
	}

	// Mismatched ToRoot -> false.
	if err := fileutil.WriteFile(hopPath, []byte(`{"to_root":"/other/root","at":"2026-12-06T00:00:00Z"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatal("expected false for mismatched to_root")
	}

	// Invalid timestamp -> false.
	if err := fileutil.WriteFile(hopPath, []byte(`{"to_root":"`+filepath.ToSlash(filepath.Clean(toRoot))+`","at":"not-rfc3339"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatal("expected false for invalid timestamp")
	}
}

func TestRefuseCrossRootMutate_AllCases(t *testing.T) {
	sessRoot := t.TempDir()
	otherRoot := t.TempDir()

	// Empty env -> nil.
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil with empty env, got %v", err)
	}

	// Matching env -> nil.
	t.Setenv(zqkenv.ProjectRoot().Name(), sessRoot)
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil with matching env, got %v", err)
	}

	// Mismatched env without hop -> error.
	t.Setenv(zqkenv.ProjectRoot().Name(), otherRoot)
	if err := RefuseCrossRootMutate(sessRoot); err == nil {
		t.Fatal("expected error for cross-root mismatch without hop")
	}

	// With recent hop -> nil.
	if err := RecordHop(otherRoot, sessRoot, "test_hop", "tester"); err != nil {
		t.Fatalf("RecordHop: %v", err)
	}
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil after recording recent hop, got %v", err)
	}
}

func TestRefuseGlobalMCPPinRewrite_AdapterAndGuards(t *testing.T) {
	seated := t.TempDir()
	other := t.TempDir()

	// IsGlobalMCPConfig edge cases.
	if IsGlobalMCPConfig(seated, "   ") || IsGlobalMCPConfig(seated, ".") {
		t.Fatal("blank/dot config path must not be global")
	}
	if !IsGlobalMCPConfig(seated, "/global/mcp.json", boundaryPinAdapter{vendor: "stub", isGlobal: true}) {
		t.Fatal("expected adapter delegation to return true")
	}

	// Non-global adapter -> nil.
	if err := RefuseGlobalMCPPinRewrite(other, "/tmp/local.json", boundaryPinAdapter{vendor: "s", isGlobal: false, pin: seated}); err != nil {
		t.Fatalf("expected nil for non-global config, got %v", err)
	}

	// Global adapter with empty projectRoot -> error.
	globalAdapter := boundaryPinAdapter{vendor: "s", isGlobal: true, pin: seated}
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "")
	if err := RefuseGlobalMCPPinRewrite("  ", "/global/mcp.json", globalAdapter); err == nil {
		t.Fatal("expected error when projectRoot is empty")
	}

	// Matching pin -> nil.
	if err := RefuseGlobalMCPPinRewrite(seated, "/global/mcp.json", globalAdapter); err != nil {
		t.Fatalf("expected nil when pin matches projectRoot, got %v", err)
	}

	// Mismatched pin without hop -> error.
	if err := RefuseGlobalMCPPinRewrite(other, "/global/mcp.json", globalAdapter); err == nil {
		t.Fatal("expected error when pin mismatches projectRoot without hop")
	}

	// Opt-in env override -> nil.
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "1")
	if err := RefuseGlobalMCPPinRewrite(other, "/global/mcp.json", globalAdapter); err != nil {
		t.Fatalf("expected nil with AllowGlobalMCPPinRewrite=1, got %v", err)
	}
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "")

	// Recent hop allows rewrite -> nil.
	if err := RecordHop(seated, other, "hop", "tester"); err != nil {
		t.Fatalf("RecordHop: %v", err)
	}
	if err := RefuseGlobalMCPPinRewrite(other, "/global/mcp.json", globalAdapter); err != nil {
		t.Fatalf("expected nil after recent hop, got %v", err)
	}
}
