package agentonboard

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultCursorHooksJSON_FreshInit(t *testing.T) {
	t.Parallel()
	raw := DefaultCursorHooksJSON()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("DefaultCursorHooksJSON invalid json: %v\n%s", err, raw)
	}
	if v, ok := parsed["version"].(float64); !ok || v != 1 {
		t.Fatalf("expected version=1, got %v", parsed["version"])
	}
	hooksMap, ok := parsed["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("expected hooks map: %s", raw)
	}
	preList, _ := hooksMap["preToolUse"].([]any)
	if len(preList) != 3 {
		t.Fatalf("expected 3 preToolUse entries (pre-subagent, pre-edit, pre-command), got %d: %s", len(preList), raw)
	}
	for _, needle := range []string{
		"agent hook pre-subagent --vendor cursor",
		"agent hook pre-edit --vendor cursor",
		"agent hook pre-command --vendor cursor",
		`"matcher": "Task|Subagent|Agent"`,
		`"matcher": "Write|Edit|MultiEdit|StrReplace|NotebookEdit"`,
		`"matcher": "Shell|Bash"`,
	} {
		if !strings.Contains(raw, needle) {
			t.Fatalf("expected %q in DefaultCursorHooksJSON:\n%s", needle, raw)
		}
	}

	// Special shell meta characters in projectRoot must be POSIX single-quoted.
	metaRaw := DefaultCursorHooksJSONForRoot(`/tmp/my "quoted" $repo`)
	var metaParsed map[string]any
	if err := json.Unmarshal([]byte(metaRaw), &metaParsed); err != nil {
		t.Fatalf("DefaultCursorHooksJSONForRoot invalid json: %v", err)
	}
	metaHooks := metaParsed["hooks"].(map[string]any)["preToolUse"].([]any)
	firstCmd := metaHooks[0].(map[string]any)["command"].(string)
	if !strings.Contains(firstCmd, `ROOT='/tmp/my "quoted" $repo'`) {
		t.Fatalf("expected POSIX single-quoted ROOT for special chars, got:\n%s", firstCmd)
	}
}

func TestWriteVendorConfigs_CursorHooksJSONMergePreservesStopAndCustomEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hooksPath := filepath.Join(root, ".cursor", "hooks.json")
	if err := fileutil.EnsureDir(filepath.Dir(hooksPath)); err != nil {
		t.Fatal(err)
	}

	// Existing operator .cursor/hooks.json with cap-continuation.sh stop hook,
	// a custom preToolUse entry, an outdated managed pre-subagent entry, and a custom top-level key.
	initial := `{
  "version": 1,
  "operator_note": "keep-me",
  "hooks": {
    "preToolUse": [
      {
        "matcher": "CustomTool",
        "command": ".cursor/hooks/custom-guard.sh"
      },
      {
        "matcher": "Task",
        "command": "./bin/zqk agent hook pre-subagent --vendor cursor"
      }
    ],
    "stop": [
      {
        "command": ".cursor/hooks/cap-continuation.sh"
      }
    ]
  }
}
`
	if err := fileutil.WriteSecureFile(hooksPath, []byte(initial)); err != nil {
		t.Fatal(err)
	}

	vendors := []Vendor{{
		ID:             VendorCursor,
		DisplayName:    "Cursor",
		ConfigRelPaths: []string{".cursorrules"},
	}}

	// 1. Dry-run reports .cursor/hooks.json without modifying disk.
	wrDry, err := WriteVendorConfigs(root, vendors, true, false)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(dryRun=true) failed: %v", err)
	}
	if !containsStr(wrDry.Written, ".cursor/hooks.json") {
		t.Fatalf("expected .cursor/hooks.json in dryRun Written, got %v", wrDry.Written)
	}
	afterDry, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterDry) != initial {
		t.Fatalf("dryRun modified .cursor/hooks.json on disk")
	}

	// 2. Real run without --force: upgrades managed pre-subagent, adds pre-edit + pre-command,
	// preserves custom preToolUse, stop -> cap-continuation.sh, and operator_note.
	wr1, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(force=false) failed: %v", err)
	}
	if !containsStr(wr1.Written, ".cursor/hooks.json") {
		t.Fatalf("expected .cursor/hooks.json in Written, got written=%v skipped=%v", wr1.Written, wr1.Skipped)
	}

	verifyMerged := func(label string) {
		t.Helper()
		raw, rerr := fileutil.ReadFile(hooksPath)
		if rerr != nil {
			t.Fatalf("%s: read .cursor/hooks.json: %v", label, rerr)
		}
		var parsed map[string]any
		if uerr := json.Unmarshal(raw, &parsed); uerr != nil {
			t.Fatalf("%s: invalid json: %v\n%s", label, uerr, string(raw))
		}
		if parsed["operator_note"] != "keep-me" {
			t.Fatalf("%s: operator_note clobbered: %v", label, parsed["operator_note"])
		}
		hooksMap, _ := parsed["hooks"].(map[string]any)
		preList, _ := hooksMap["preToolUse"].([]any)
		if len(preList) != 4 {
			t.Fatalf("%s: expected 4 preToolUse entries (custom + pre-subagent + pre-edit + pre-command), got %d: %s", label, len(preList), string(raw))
		}
		stopList, _ := hooksMap["stop"].([]any)
		if len(stopList) != 1 {
			t.Fatalf("%s: expected 1 stop entry preserved, got %d: %s", label, len(stopList), string(raw))
		}
		for _, needle := range []string{
			".cursor/hooks/custom-guard.sh",
			".cursor/hooks/cap-continuation.sh",
			"agent hook pre-subagent --vendor cursor",
			"agent hook pre-edit --vendor cursor",
			"agent hook pre-command --vendor cursor",
			"CURSOR_PROJECT_DIR",
		} {
			if !strings.Contains(string(raw), needle) {
				t.Fatalf("%s: missing %q in merged .cursor/hooks.json:\n%s", label, needle, string(raw))
			}
		}
	}
	verifyMerged("after first merge")

	// 3. Second run without --force: idempotent, reported as Skipped.
	wr2, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("second WriteVendorConfigs failed: %v", err)
	}
	if !containsStr(wr2.Skipped, ".cursor/hooks.json") {
		t.Fatalf("expected .cursor/hooks.json in Skipped on idempotent re-run, got written=%v skipped=%v", wr2.Written, wr2.Skipped)
	}
	verifyMerged("after idempotent re-run")

	// 4. With --force: still preserves operator stop & custom preToolUse entries.
	_, err = WriteVendorConfigs(root, vendors, false, true)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(force=true) failed: %v", err)
	}
	verifyMerged("after --force")
}

func TestWriteVendorConfigs_CursorHooksJSONMalformedErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hooksPath := filepath.Join(root, ".cursor", "hooks.json")
	if err := fileutil.EnsureDir(filepath.Dir(hooksPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(hooksPath, []byte("{not valid json")); err != nil {
		t.Fatal(err)
	}
	vendors := []Vendor{{ID: VendorCursor, DisplayName: "Cursor", ConfigRelPaths: []string{".cursorrules"}}}
	if _, err := WriteVendorConfigs(root, vendors, false, false); err == nil {
		t.Fatalf("expected error on malformed .cursor/hooks.json")
	}
}

func TestDetectVendors_CursorAndBootPayload(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(root, ".cursor")); err != nil {
		t.Fatal(err)
	}
	detected := DetectVendors(root)
	var foundCursor bool
	for _, d := range detected {
		if d.ID == VendorCursor {
			foundCursor = true
		}
	}
	if !foundCursor {
		t.Fatalf("expected VendorCursor detected from .cursor/, got %+v", detected)
	}
	payload := BootPayloadFor(Vendor{ID: VendorCursor, DisplayName: "Cursor"})
	if !strings.Contains(payload, "## Vendor: Cursor") || !strings.Contains(payload, ".cursor/hooks.json") {
		t.Fatalf("unexpected Cursor boot payload:\n%s", payload)
	}
}
