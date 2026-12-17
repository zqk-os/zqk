package agentonboard

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// forbiddenDirectivePhrases lists case-insensitive phrases that must NEVER appear
// in any generated vendor directive file or agent pack (#1308, #1363).
var forbiddenDirectivePhrases = []string{
	"do not ask the user",
	"never yield",
	"never stop",
	"anti-idleness",
	"autonomous loop discipline",
	"auto-merge",
	"./scripts/install.sh",
	"waiting_for_input",
}

func assertHumanInTheLoopDirective(t *testing.T, label, content string) {
	t.Helper()
	lower := strings.ToLower(content)
	for _, phrase := range forbiddenDirectivePhrases {
		if strings.Contains(lower, phrase) {
			t.Errorf("%s contains forbidden anti-operator phrase %q", label, phrase)
		}
	}
	for _, required := range []string{
		"Operator Control & Permissions",
		"human-in-the-loop",
		"Session Discovery",
		"Kernel Object Authoring",
		"Code Search & Token Conservation",
	} {
		if !strings.Contains(content, required) {
			t.Errorf("%s missing unified human-in-the-loop section/phrase %q", label, required)
		}
	}
}

// TestUnifiedVendorDirectives_NoForbiddenPhrasesAllVendors verifies that every supported
// vendor directive file and agent pack BOOT.md renders from the unified human-in-the-loop
// template with freshness markers and zero forbidden anti-operator phrases (#1363).
func TestUnifiedVendorDirectives_NoForbiddenPhrasesAllVendors(t *testing.T) {
	t.Parallel()

	vendors := KnownVendors()
	if len(vendors) < 10 {
		t.Fatalf("expected at least 10 known vendors, got %d", len(vendors))
	}

	// 1. Verify BootPayloadFor directly for every known vendor + custom fallback vendor.
	for _, v := range append(append([]Vendor(nil), vendors...), Vendor{ID: VendorID("custom_vendor"), DisplayName: "Custom Vendor"}) {
		body := BootPayloadFor(v)
		assertHumanInTheLoopDirective(t, "BootPayloadFor("+string(v.ID)+")", body)
	}

	// 2. Materialize all vendor config files and agent packs to disk and inspect every file.
	root := t.TempDir()
	wr, err := WriteVendorConfigs(root, vendors, false, true)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(all vendors) failed: %v", err)
	}
	if len(wr.Written) == 0 {
		t.Fatalf("expected vendor directive files to be written")
	}

	for _, v := range vendors {
		for _, rel := range v.ConfigRelPaths {
			abs := filepath.Join(root, filepath.FromSlash(rel))
			raw, readErr := fileutil.ReadFile(abs)
			if readErr != nil {
				t.Fatalf("failed to read generated directive %s for vendor %s: %v", rel, v.ID, readErr)
			}
			content := string(raw)
			assertHumanInTheLoopDirective(t, rel+" ("+string(v.ID)+")", content)
			if !strings.Contains(content, "-generated: sha256=") {
				t.Errorf("%s (%s) missing sha256 freshness marker (#1334, #1363)", rel, v.ID)
			}
		}
	}

	packPaths, err := WriteVendorPacks(root, vendors, false, true)
	if err != nil {
		t.Fatalf("WriteVendorPacks(all vendors) failed: %v", err)
	}
	if len(packPaths) != len(vendors) {
		t.Fatalf("expected %d vendor packs written, got %d", len(vendors), len(packPaths))
	}
	for _, rel := range packPaths {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		raw, readErr := fileutil.ReadFile(abs)
		if readErr != nil {
			t.Fatalf("failed to read generated pack %s: %v", rel, readErr)
		}
		content := string(raw)
		assertHumanInTheLoopDirective(t, rel, content)
		if !strings.Contains(content, "-generated: sha256=") {
			t.Errorf("%s missing sha256 freshness marker (#1334, #1363)", rel)
		}
	}
}

// TestUnifiedVendorDirectives_AutoRefreshAllVendors verifies that unmodified stale
// generated directives for non-Claude vendors (e.g. .agents/AGENTS.md, .clinerules)
// auto-refresh cleanly without --force when the template changes (#1334, #1363).
func TestUnifiedVendorDirectives_AutoRefreshAllVendors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	vendors := []Vendor{
		{ID: VendorAgentsMD, DisplayName: "AGENTS.md / .agents", ConfigRelPaths: []string{".agents/AGENTS.md"}},
		{ID: VendorCline, DisplayName: "Cline", ConfigRelPaths: []string{".clinerules"}},
	}

	stale := StampGeneratedDirective("# Old Stale Boot Protocol\nOld unmodified generated body.\n")
	for _, v := range vendors {
		for _, rel := range v.ConfigRelPaths {
			abs := filepath.Join(root, filepath.FromSlash(rel))
			if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
				t.Fatal(err)
			}
			if err := fileutil.WriteSecureFile(abs, []byte(stale)); err != nil {
				t.Fatal(err)
			}
		}
	}

	wr, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("WriteVendorConfigs auto-refresh failed: %v", err)
	}
	if len(wr.Warnings) != 0 {
		t.Fatalf("unexpected warnings on clean auto-refresh: %v", wr.Warnings)
	}
	for _, rel := range []string{".agents/AGENTS.md", ".clinerules"} {
		if !containsStr(wr.Written, rel) {
			t.Errorf("expected unmodified stale %s to be auto-refreshed, got written=%v skipped=%v", rel, wr.Written, wr.Skipped)
		}
		raw, readErr := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if readErr != nil {
			t.Fatal(readErr)
		}
		assertHumanInTheLoopDirective(t, rel, string(raw))
	}
}

// TestBootPayload_PolicyAlignedGitPushAndPRDelegation_GH3027 verifies that BootPayloadFor
// across cursor, claude_code, and roo delegates feature/plan-branch pushes, PR creation, and
// CI-gated merge-queue workflows to active kernel policies while preserving confirmation gates
// for destructive operations and scope changes (GH-3027).
func TestBootPayload_PolicyAlignedGitPushAndPRDelegation_GH3027(t *testing.T) {
	t.Parallel()

	vendors := []Vendor{
		{ID: VendorCursor, DisplayName: "Cursor", ConfigRelPaths: []string{".cursorrules"}},
		{ID: VendorClaudeCode, DisplayName: "Claude Code", ConfigRelPaths: []string{"CLAUDE.md"}},
		{ID: VendorRooCode, DisplayName: "Roo Code", ConfigRelPaths: []string{".roorules"}},
	}

	root := t.TempDir()
	if _, err := WriteVendorConfigs(root, vendors, false, true); err != nil {
		t.Fatalf("WriteVendorConfigs failed: %v", err)
	}

	for _, v := range vendors {
		body := BootPayloadFor(v)
		assertHumanInTheLoopDirective(t, "BootPayloadFor("+string(v.ID)+")", body)
		if strings.Contains(body, "before destructive operations, git pushes, PR merges, or scope changes") {
			t.Errorf("%s still contains legacy blanket push/PR confirmation contradiction", v.ID)
		}
		for _, want := range []string{
			"force-pushes",
			"direct pushes to `main`",
			"active kernel workflow policies",
			"CI-gated merge-queue workflows",
			"no active kernel policy authorizes them",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s directive missing expected policy-aligned phrase %q", v.ID, want)
			}
		}
		for _, rel := range v.ConfigRelPaths {
			raw, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			assertHumanInTheLoopDirective(t, rel, string(raw))
			if !strings.Contains(string(raw), "active kernel workflow policies") {
				t.Errorf("%s on disk missing policy-aligned delegation clause", rel)
			}
		}
	}
}
