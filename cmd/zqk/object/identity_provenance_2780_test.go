package object

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInProcess_CreateAndGetJSON_PopulatesProvenance_GH2780(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	const expectedSessionID = "ZQK-999"
	t.Setenv("ZQK_SESSION_ID", expectedSessionID)

	// Also persist session file so both env and file fallback paths are exercised.
	sessionFile := paths.SessionStatePath(tempDir)
	if err := fileutil.MkdirAll(paths.ResolvePath(tempDir, paths.ProjectDataDir+"/"+paths.StateDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := fileutil.WriteFile(sessionFile, []byte(expectedSessionID+"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write session file: %v", err)
	}

	reqFile := tempDir + "/tmp-req-2780.yaml"
	reqYAML := "kind: requirement\nschema_version: \"2.0.0\"\nid: REQ-PROV-2780\ntitle: Provenance test requirement\ndescription: Verify newly created objects carry provenance\n"
	if err := fileutil.WriteFile(reqFile, []byte(reqYAML), paths.FilePerm600); err != nil {
		t.Fatalf("write requirement yaml: %v", err)
	}

	if _, err := executeObjectCommand(t, tempDir, provider, "create", "requirement", "--file", reqFile); err != nil {
		t.Fatalf("object create failed: %v", err)
	}

	out, err := executeObjectCommand(t, tempDir, provider, "get", "REQ-PROV-2780", "--format", "json")
	if err != nil {
		t.Fatalf("object get -f json failed: %v", err)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal get json output: %v\nraw:\n%s", err, out)
	}

	provRaw, ok := payload["provenance"]
	if !ok {
		t.Fatalf("expected provenance block in get -f json output, got keys: %v", payload)
	}
	prov, ok := provRaw.(map[string]any)
	if !ok {
		t.Fatalf("expected provenance to be an object, got %T: %#v", provRaw, provRaw)
	}
	if actor, _ := prov["actor"].(string); strings.TrimSpace(actor) == "" {
		t.Errorf("expected provenance.actor to be non-empty, got: %#v", prov)
	}
	if sid, _ := prov["session_id"].(string); sid != expectedSessionID {
		t.Errorf("expected provenance.session_id = %q, got %q (full provenance: %#v)", expectedSessionID, sid, prov)
	}
	if ts, _ := prov["created_at"].(string); strings.TrimSpace(ts) == "" {
		t.Errorf("expected provenance.created_at to be non-empty, got: %#v", prov)
	}
}

func TestInProcess_Template_SpecializedTypedReferenceFields_GH2780(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	cases := []struct {
		kind       string
		wantFields []string
	}{
		{
			kind:       "requirement",
			wantFields: []string{"criteria_refs:"},
		},
		{
			kind:       "test_case",
			wantFields: []string{"criteria_refs:", "requirement_refs:"},
		},
		{
			kind:       "zqk_session",
			wantFields: []string{"agent_id:", "persona_ref:", "parent_session_ref:", "model_id:"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			out, err := executeObjectCommand(t, tempDir, provider, "template", tc.kind)
			if err != nil {
				t.Fatalf("template %s failed: %v", tc.kind, err)
			}
			for _, field := range tc.wantFields {
				if !strings.Contains(out, field) {
					t.Errorf("expected template %s to emit %q, got:\n%s", tc.kind, field, out)
				}
			}
		})
	}
}
