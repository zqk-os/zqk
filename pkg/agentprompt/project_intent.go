package agentprompt

import (
	"context"
	"fmt"
	"sort"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	projectIntentMaxPerKind  = 3
	projectIntentSummaryRune = 240
)

// LoadProjectIntentSection renders the active vision and mission objects as a compact
// "## Project Intent" block so delegated workers see why the project exists, not only
// which process mandates apply. Returns "" when storage is unavailable or nothing is active.
func LoadProjectIntentSection(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) string {
	if sp == nil {
		return ""
	}
	var lines []string
	for _, src := range []struct {
		kind  string
		label string
		text  func(map[string]any) string
	}{
		{kind: objects.KindVision, label: "Vision", text: visionIntentText},
		{kind: objects.KindMission, label: "Mission", text: missionIntentText},
	} {
		for _, obj := range listActiveIntentObjects(ctx, sp, secCtx, src.kind) {
			id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
			title := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle))
			if id == "" || title == "" {
				continue
			}
			line := fmt.Sprintf("- %s `%s`: %s", src.label, id, title)
			if detail := compactIntentText(src.text(obj)); detail != "" && detail != title {
				line += " — " + detail
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "## Project Intent\n" + strings.Join(lines, "\n") + "\n"
}

func listActiveIntentObjects(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, kind string) []map[string]any {
	result, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{
		Kind:    kind,
		Filters: map[string]any{objects.FieldKeyStatus: objects.ObjectStatusActive},
	})
	if err != nil || result == nil {
		return nil
	}
	active := make([]map[string]any, 0, len(result.Objects))
	for _, obj := range result.Objects {
		if objects.GetString(obj, objects.FieldKeyStatus) == objects.ObjectStatusActive {
			active = append(active, obj)
		}
	}
	sort.SliceStable(active, func(i, j int) bool {
		return objects.GetString(active[i], objects.FieldKeyID) < objects.GetString(active[j], objects.FieldKeyID)
	})
	if len(active) > projectIntentMaxPerKind {
		active = active[:projectIntentMaxPerKind]
	}
	return active
}

func visionIntentText(obj map[string]any) string {
	if narrative := objects.GetString(obj, objects.FieldKeyNarrative); strings.TrimSpace(narrative) != "" {
		return narrative
	}
	return objects.GetString(obj, objects.FieldKeyDescription)
}

func missionIntentText(obj map[string]any) string {
	if stmt := objects.GetString(obj, objects.FieldKeyMissionStatement); strings.TrimSpace(stmt) != "" {
		return stmt
	}
	return objects.GetString(obj, objects.FieldKeyDescription)
}

func compactIntentText(raw string) string {
	collapsed := strings.Join(strings.Fields(raw), " ")
	if runes := []rune(collapsed); len(runes) > projectIntentSummaryRune {
		return strings.TrimSpace(string(runes[:projectIntentSummaryRune])) + "..."
	}
	return collapsed
}
