// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestPurgePlanner_AdversarialNeverUnlinkMCPAuthMatrix(t *testing.T) {
	t.Parallel()

	home := "/home/agent"
	linux := NewVendorPathCatalog(home, "linux")
	darwin := NewVendorPathCatalog(home, "darwin")

	type caseT struct {
		name  string
		goos  string
		paths []string
	}
	cases := []caseT{
		{"cursor_mcp", "linux", []string{filepath.Join(home, ".cursor", "mcp.json")}},
		{"cursor_auth", "linux", []string{filepath.Join(home, ".cursor", "auth.json")}},
		{"cursor_cli_config", "linux", []string{filepath.Join(home, ".cursor", "cli-config.json")}},
		{"cursor_global_vscdb_linux", "linux", []string{
			filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb"),
		}},
		{"cursor_global_vscdb_darwin", "darwin", []string{
			filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb"),
		}},
		{"claude_credentials", "linux", []string{filepath.Join(home, relClaude, pathCredentialsJSON)}},
		{"claude_json", "linux", []string{filepath.Join(home, relClaudeJSON)}},
		{"claude_settings", "linux", []string{filepath.Join(home, relClaude, pathSettingsJSON)}},
		{"claude_skills_tree", "linux", []string{filepath.Join(home, relClaude, subdirSkills)}},
		{"agy_mcp_config", "linux", []string{filepath.Join(home, relGemini, antigravityRoot, pathMCPConfigJSON)}},
		{"agy_ide_onboarding", "linux", []string{filepath.Join(home, relGemini, antigravityIDERoot, pathOnboardingJSON)}},
		{"agy_cli_installation_id", "linux", []string{filepath.Join(home, relGemini, antigravityCLIRoot, pathInstallationID)}},
		{"agy_config_projects", "linux", []string{filepath.Join(home, relGemini, subdirConfigProjects)}},
		{"mixed_disposable_then_auth", "linux", []string{
			filepath.Join(home, ".cursor", "chats"),
			filepath.Join(home, ".cursor", "auth.json"),
		}},
		{"mixed_mcp_mid_batch", "linux", []string{
			filepath.Join(home, relClaude, subdirFileHistory),
			filepath.Join(home, ".cursor", "mcp.json"),
			filepath.Join(home, relClaude, subdirTodos),
		}},
		{"traversal_to_mcp", "linux", []string{
			filepath.Join(home, ".cursor", "chats", "..", "mcp.json"),
		}},
		{"traversal_to_auth", "linux", []string{
			filepath.Join(home, ".cursor", ".", "auth.json"),
		}},
		{"traversal_to_claude_json", "linux", []string{
			filepath.Join(home, relClaude, subdirProjects, "..", "..", relClaudeJSON),
		}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cat := linux
			if tc.goos == "darwin" {
				cat = darwin
			}
			plan, err := NewPurgePlanner(cat).PlanWipe(tc.paths)
			if err == nil {
				t.Fatalf("expected fail-closed rejection, got plan=%v", plan)
			}
			if plan != nil {
				t.Fatalf("expected nil plan on rejection, got %+v", plan)
			}
			msg := err.Error()
			if !strings.Contains(msg, "never-unlink") && !strings.Contains(msg, "scrub-in-place") {
				t.Fatalf("expected never-unlink (or scrub) in error, got %v", err)
			}
		})
	}
}

func TestPurgePlanner_AdversarialUnknownAndNilFailClosed(t *testing.T) {
	t.Parallel()

	home := "/home/agent"
	cat := NewVendorPathCatalog(home, "linux")

	if plan, err := NewPurgePlanner(cat).PlanWipe([]string{filepath.Join(home, "..", "..", "etc", "passwd")}); err == nil || plan != nil {
		t.Fatalf("escape path must fail closed, plan=%v err=%v", plan, err)
	}
	if plan, err := NewPurgePlanner(cat).PlanWipe([]string{filepath.Join(home, ".cursor")}); err == nil || plan != nil {
		t.Fatalf("uncatalogued vendor root must fail closed, plan=%v err=%v", plan, err)
	}
	if plan, err := NewPurgePlanner(cat).PlanWipe([]string{""}); err == nil || plan != nil {
		t.Fatalf("empty path must fail closed, plan=%v err=%v", plan, err)
	}
	if plan, err := (*PurgePlanner)(nil).PlanWipe([]string{filepath.Join(home, ".cursor", "chats")}); err == nil || plan != nil {
		t.Fatalf("nil planner must fail closed, plan=%v err=%v", plan, err)
	}
	if plan, err := NewPurgePlanner(nil).PlanWipe([]string{filepath.Join(home, ".cursor", "chats")}); err == nil || plan != nil {
		t.Fatalf("nil catalog must fail closed, plan=%v err=%v", plan, err)
	}
}

func TestAtomicPurgeChildrenFailClosed_PreservesMCPAuthWithoutCallerPreserve(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cursorDir := filepath.Join(root, ".cursor")
	mustMkdir(t, filepath.Join(cursorDir, "chats", "ws1"))
	mustWrite(t, filepath.Join(cursorDir, "chats", "ws1", "store.db"), []byte("chat"))
	mustWrite(t, filepath.Join(cursorDir, "mcp.json"), []byte(`{"mcpServers":{}}`))
	mustWrite(t, filepath.Join(cursorDir, "auth.json"), []byte(`{"token":"secret"}`))
	mustWrite(t, filepath.Join(cursorDir, "cli-config.json"), []byte(`{}`))
	mustWrite(t, filepath.Join(cursorDir, "ephemeral.log"), []byte("wipe-me"))

	cat := NewVendorPathCatalog(root, "linux")
	if err := AtomicPurgeChildrenFailClosed(context.Background(), cursorDir, cat, nil, 0); err != nil {
		t.Fatalf("AtomicPurgeChildrenFailClosed: %v", err)
	}

	assertExists(t, filepath.Join(cursorDir, "mcp.json"))
	assertExists(t, filepath.Join(cursorDir, "auth.json"))
	assertExists(t, filepath.Join(cursorDir, "cli-config.json"))
	assertMissing(t, filepath.Join(cursorDir, "chats"))
	assertMissing(t, filepath.Join(cursorDir, "ephemeral.log"))
}

func TestAtomicPurgeChildrenFailClosed_RejectsPurgeInsideNeverUnlinkDir(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	skills := filepath.Join(root, relClaude, subdirSkills)
	mustWrite(t, filepath.Join(skills, "kept.md"), []byte("keep"))

	cat := NewVendorPathCatalog(root, "linux")
	err := AtomicPurgeChildrenFailClosed(context.Background(), skills, cat, nil, 0)
	if err == nil {
		t.Fatal("expected refusal to purge inside never-unlink directory")
	}
	if !strings.Contains(err.Error(), "never-unlink") && !strings.Contains(err.Error(), "protected") {
		t.Fatalf("expected protected/never-unlink error, got %v", err)
	}
	assertExists(t, filepath.Join(skills, "kept.md"))
}

func TestAtomicPurgeChildrenFailClosed_NilCatalogFailsClosed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "mcp.json"), []byte(`{}`))
	if err := AtomicPurgeChildrenFailClosed(context.Background(), dir, nil, nil, 0); err == nil {
		t.Fatal("nil catalog must fail closed")
	}
	assertExists(t, filepath.Join(dir, "mcp.json"))
}

func TestNeverUnlinkChildNames_CursorMCPAuth(t *testing.T) {
	t.Parallel()

	home := "/Users/tester"
	cat := NewVendorPathCatalog(home, "darwin")
	names := NeverUnlinkChildNames(cat, filepath.Join(home, ".cursor"))
	for _, want := range []string{"mcp.json", "auth.json", "cli-config.json"} {
		if !names[want] {
			t.Fatalf("expected preserve name %q, got %#v", want, names)
		}
	}
}
