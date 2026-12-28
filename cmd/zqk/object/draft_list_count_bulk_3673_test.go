package object

import (
	"encoding/json"
	"strings"
	"testing"

	stdctx "context"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func TestObjectListCountBulkCreate_DraftPlaneVisible_Issue3673(t *testing.T) {
	projectRoot, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()
	draftID := "GOAL-1777000000000000000-cli3673a"
	if err := provider.Create(stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            draftID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Draft goal",
		objects.FieldKeyDescription:   "A sufficiently detailed description.",
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedAt:     zqktime.NowLayoutUTC(zqktime.LayoutObjectDateTimeZ),
		objects.FieldKeyCreatedBy:     "ACC-SYSTEM",
	}); err != nil {
		t.Fatalf("create draft goal: %v", err)
	}

	got, err := executeObjectCommand(t, projectRoot, provider, "get", draftID, "--format", "json")
	if err != nil {
		t.Fatalf("object get: %v\n%s", err, got)
	}
	if !strings.Contains(got, draftID) {
		t.Fatalf("get must return draft id, got: %s", got)
	}

	listed, err := executeObjectCommandWithFormat(t, projectRoot, provider, cli.FormatJSON, "list", "goal", "--allow-degraded")
	if err != nil {
		t.Fatalf("object list: %v\n%s", err, listed)
	}
	if !strings.Contains(listed, draftID) {
		t.Fatalf("list must include draft-plane id %s, got: %s", draftID, listed)
	}
	if !jsonObjectMarkedDraft(t, listed, draftID) {
		t.Fatalf("list JSON must mark %s as a draft, got: %s", draftID, listed)
	}

	counted, err := executeObjectCommandWithFormat(t, projectRoot, provider, cli.FormatJSON, "count", "goal", "--allow-degraded")
	if err != nil {
		t.Fatalf("object count: %v\n%s", err, counted)
	}
	if jsonCountValue(t, counted) < 1 {
		t.Fatalf("count must include draft-plane objects, got: %s", counted)
	}

	bulkFile := writeBulkCreateFile(t, projectRoot, "goals.yaml",
		"- title: Bulk draft goal\n  description: A sufficiently detailed description for bulk create.\n")
	bulkOut, err := executeObjectCommandWithFormat(t, projectRoot, provider, cli.FormatJSON, "bulk", "create", "goal", "--file", bulkFile)
	if err != nil {
		t.Fatalf("bulk create: %v\n%s", err, bulkOut)
	}
	if !strings.Contains(strings.ToLower(bulkOut), "draft") {
		t.Fatalf("bulk create must say when output is a draft, got: %s", bulkOut)
	}
}

func jsonObjectMarkedDraft(t *testing.T, raw, id string) bool {
	t.Helper()
	payload := extractJSONObject(t, raw)
	for _, item := range koi.GetSlice(payload, "objects") {
		obj := koi.GetMap(map[string]any{"item": item}, "item")
		if obj == nil {
			continue
		}
		if koi.ID(obj) != id {
			continue
		}
		return listedObjectMarkedDraft(obj)
	}
	return false
}

func jsonCountValue(t *testing.T, raw string) int {
	t.Helper()
	payload := extractJSONObject(t, raw)
	if n := koi.GetIntOr(payload, "count", -1); n >= 0 {
		return n
	}
	meta := koi.GetMap(payload, "meta")
	if meta == nil {
		return 0
	}
	return koi.GetIntOr(meta, "total_count", 0)
}

func extractJSONObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		t.Fatalf("no JSON object in output: %s", raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw[start:end+1]), &payload); err != nil {
		t.Fatalf("parse JSON: %v\n%s", err, raw)
	}
	return payload
}
