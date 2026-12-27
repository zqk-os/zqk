package system

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemCoercion_AllTypesAndEdgeCases(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)

	// resolveSpecFieldType across string, []any, map[string]any, map[any]any, unknown
	if resolveSpecFieldType(map[string]any{objects.FieldKeyType: "string"}) != "string" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: []any{"integer"}}) != "integer" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: map[string]any{objects.FieldKeyType: "boolean"}}) != "boolean" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: map[string]any{objects.FieldKeyName: "date"}}) != "date" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: map[any]any{objects.FieldKeyType: "float"}}) != "float" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: map[any]any{objects.FieldKeyName: "map"}}) != "map" ||
		resolveSpecFieldType(map[string]any{objects.FieldKeyType: 99}) != "" {
		t.Fatal("unexpected resolveSpecFieldType behavior")
	}

	// coerceType nil handling & scalar coercions
	if coerceType("f", "x", map[string]any{}, logger) != nil {
		t.Fatal("expected nil for empty field type")
	}
	if m, ok := coerceType("m", nil, map[string]any{objects.FieldKeyType: "object"}, logger).(map[string]any); !ok || len(m) != 0 {
		t.Fatalf("expected empty map for nil object field, got %#v", m)
	}
	if coerceType("s", nil, map[string]any{objects.FieldKeyType: "string"}, logger) != nil {
		t.Fatal("expected nil for nil string field")
	}

	strVal := "hello"
	var nilStr *string
	if coerceToString(&strVal) == nil || coerceToString(nilStr) != nil || *coerceToString(int64(7)) != "7" || *coerceToString(float32(1.5)) != "1.5" || *coerceToString(true) != "true" {
		t.Fatal("unexpected coerceToString behavior")
	}
	if *coerceToInt(int32(3)) != 3 || *coerceToInt(int64(4)) != 4 || *coerceToInt(float64(5)) != 5 || *coerceToInt(float32(6)) != 6 || *coerceToInt("42") != 42 || coerceToInt("nope") != nil {
		t.Fatal("unexpected coerceToInt behavior")
	}
	if *coerceToFloat(float32(1.5)) != 1.5 || *coerceToFloat(2) != 2 || *coerceToFloat(int64(3)) != 3 || *coerceToFloat("2.5") != 2.5 || coerceToFloat("nope") != nil {
		t.Fatal("unexpected coerceToFloat behavior")
	}
	if !*coerceToBool(true) || !*coerceToBool("yes") || *coerceToBool("no") || !*coerceToBool(1) || *coerceToBool(0) || coerceToBool("maybe") != nil {
		t.Fatal("unexpected coerceToBool behavior")
	}

	// coerceType dispatch across int, float, bool, datetime, date, string
	if coerceType("n", "12", map[string]any{objects.FieldKeyType: "integer"}, logger) != 12 {
		t.Fatal("expected integer coercion")
	}
	if coerceType("f", "3.5", map[string]any{objects.FieldKeyType: "number"}, logger) != 3.5 {
		t.Fatal("expected float coercion")
	}
	if coerceType("b", "true", map[string]any{objects.FieldKeyType: "boolean"}, logger) != true {
		t.Fatal("expected bool coercion")
	}
	if got := coerceType("dt", "2026-07-29 00:03:00+00:00", map[string]any{objects.FieldKeyType: "datetime"}, logger); got != "2026-07-29T00:03:00Z" {
		t.Fatalf("unexpected datetime coercion: %#v", got)
	}
	if got := coerceType("d", "2026/07/29", map[string]any{objects.FieldKeyType: "date"}, logger); got != "2026-07-29" {
		t.Fatalf("unexpected date coercion: %#v", got)
	}
	if coerceToDate("2026-07-29Tbad", logger) == nil || coerceToDateTime("2026-07-29T99:99:99", logger) == nil {
		t.Fatal("expected fallback ISO-like date/datetime coercion")
	}
	if parseAndFormatDateTime("   ", logger) != nil || parseAndFormatDate("bad", logger) != nil {
		t.Fatal("expected nil for invalid date/datetime")
	}
}

func TestWave2SystemCoercion_ObjectJSONYAMLAndIntegrityHelpers(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)

	// coerceToObject across nil, map, empty/sentinel strings, single/double quoted, nested JSON, YAML, invalid
	if coerceToObject(nil, logger) != nil || coerceToObject(123, logger) != nil {
		t.Fatal("expected nil for nil/non-map coerceToObject")
	}
	if m := coerceToObject(map[string]any{"k": 1}, logger); m["k"] != 1 {
		t.Fatal("expected map passthrough")
	}
	for _, emptyLit := range []string{"", "{}", "null", "'none'", `"<nil>"`, "map[]"} {
		if m := coerceToObject(emptyLit, logger); m == nil || len(m) != 0 {
			t.Fatalf("expected empty map for %q, got %#v", emptyLit, m)
		}
	}
	if m := coerceToObject(`{"create": 1}`, logger); m["create"] != float64(1) {
		t.Fatalf("expected direct JSON decode, got %#v", m)
	}
	if m := coerceToObject(`"{\"create\":2}"`, logger); m["create"] != float64(2) {
		t.Fatalf("expected double-encoded JSON decode, got %#v", m)
	}
	if m := coerceToObject("a: 1\nb: two\n", logger); m["b"] != "two" {
		t.Fatalf("expected YAML object decode, got %#v", m)
	}
	if coerceToObject("[unclosed", logger) != nil {
		t.Fatal("expected nil for unparseable object string")
	}
	if strutil.TruncateRunesWithSuffix("abcdef", 3) == "" {
		t.Fatal("expected non-empty truncateForLog")
	}
}

func TestWave2SystemIntegrityAndStatusHelpers_Boundary(t *testing.T) {
	// check_impl_integrity helpers + status_helpers pure functions
	validHash := strings.Repeat("a", 64)
	if wave5ExtractCASFilenameHash(validHash+".yaml") != validHash ||
		wave5ExtractCASFilenameHash("short.yaml") != "" ||
		wave5ExtractCASFilenameHash("notyaml.txt") != "" ||
		wave5ExtractCASFilenameHash(strings.Repeat("z", 64)+".yaml") != "" {
		t.Fatal("unexpected wave5ExtractCASFilenameHash behavior")
	}
	if wave5ResolveIntegrityObjectID(&parser.ParsedObject{ID: "GOAL-1"}, nil) != "GOAL-1" ||
		wave5ResolveIntegrityObjectID(nil, []byte("id: GOAL-2\nkind: goal\n")) != "GOAL-2" {
		t.Fatal("unexpected wave5ResolveIntegrityObjectID behavior")
	}

	// checkIntegrity on temp project with HashRegistry mismatch + missing hash + unreadable file
	root := t.TempDir()
	cliCtx := cli.ContextForProjectRoot(root)
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindGoal))
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	gPath := filepath.Join(kindDir, "GOAL-1.yaml")
	if err := fileutil.WriteFile(gPath, []byte("id: GOAL-1\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write goal: %v", err)
	}
	cmd := &cobra.Command{Use: "check"}
	reg := storage.NewHashRegistry(context.Background(), objects.KindGoal, kindDir)
	reg.SetHash("GOAL-1.yaml", strings.Repeat("0", 64))
	if err := reg.Save(); err != nil {
		t.Fatalf("save hash registry: %v", err)
	}
	if iss, fixed := checkIntegrity(cliCtx, cmd, nil, gPath, objects.KindGoal); len(iss) != 1 || iss[0].Tier != 1 || len(fixed) != 0 {
		t.Fatalf("expected Tier 1 hash mismatch, got %+v fixed=%v", iss, fixed)
	}
	if iss, fixed := checkIntegrity(cliCtx, cmd, nil, filepath.Join(kindDir, "missing.yaml"), objects.KindGoal); len(iss) != 1 || iss[0].Tier != 1 || len(fixed) != 0 {
		t.Fatalf("expected Tier 1 read failure, got %+v fixed=%v", iss, fixed)
	}

	// status_helpers: getProjectRoot, getProjectName, determineProjectStatus, getSystemHealthData uninit, getSystemHealthDataMCPFast
	if gotRoot, err := getProjectRoot(cliCtx); err != nil || gotRoot == "" {
		t.Fatalf("getProjectRoot: %q %v", gotRoot, err)
	}
	if getProjectName(root) == "" {
		t.Fatal("expected non-empty getProjectName")
	}
	if st, msg := determineProjectStatus(root); st != projectStatusInitialized || msg == "" {
		t.Fatalf("expected initialized status, got %q %q", st, msg)
	}
	if st, msg := determineProjectStatus(t.TempDir()); st != projectStatusIncomplete || msg == "" {
		t.Fatalf("expected incomplete status, got %q %q", st, msg)
	}
	if hd := getSystemHealthData(t.TempDir()); hd[objects.FieldKeyStatus] != "uninitialized" {
		t.Fatalf("expected uninitialized health data, got %v", hd)
	}
	if hd := getSystemHealthDataMCPFast(root); hd["mcp_fast"] != true {
		t.Fatalf("expected mcp_fast health data, got %v", hd)
	}
}
