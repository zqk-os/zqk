package object

import (
	"bytes"
	stdctx "context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestObjectList_IncludesGlossaryTerm(t *testing.T) {
	t.Parallel()
	if ShouldSkipInternalKind("glossary_term", false) {
		t.Fatal("glossary_term should be a public kind and not skipped in non-elevated object list")
	}
}

func TestNewListCmd_Structure(t *testing.T) {
	cmd := NewListCmd()
	if cmd == nil {
		t.Fatal("expected NewListCmd to return non-nil")
	}
	if cmd.Use == "" {
		t.Error("expected Use to be set")
	}
	hasLs := false
	hasFind := false
	for _, a := range cmd.Aliases {
		if a == "ls" {
			hasLs = true
		}
		if a == "find" {
			hasFind = true
		}
	}
	if !hasLs || !hasFind {
		t.Errorf("expected aliases ls and find, got: %v", cmd.Aliases)
	}
	if cmd.Annotations[AnnotationKindValidate] != KindValidatePositional0Opt {
		t.Errorf("expected KindValidatePositional0Opt annotation")
	}
	f := cmd.Flags().Lookup("kind")
	if f == nil {
		t.Fatal("expected --kind flag to be registered on list command")
	}
	if f.DefValue != "" {
		t.Errorf("expected default value empty, got %q", f.DefValue)
	}
	sf := cmd.Flags().Lookup("status")
	if sf == nil {
		t.Fatal("expected --status flag to be registered on list command")
	}
	if sf.Value.Type() != "stringArray" {
		t.Errorf("expected --status flag type 'stringArray', got %q", sf.Value.Type())
	}
	pf := cmd.Flags().Lookup("plan")
	if pf == nil {
		t.Fatal("expected --plan flag to be registered on list command")
	}
	if pf.Value.Type() != "string" {
		t.Errorf("expected --plan flag type 'string', got %q", pf.Value.Type())
	}
	ef := cmd.Flags().Lookup("epic")
	if ef == nil {
		t.Fatal("expected --epic flag to be registered on list command")
	}
	if ef.Value.Type() != "string" {
		t.Errorf("expected --epic flag type 'string', got %q", ef.Value.Type())
	}
}

func TestInProcess_List_SingleKind_Matrix(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	b1 := plannedBLI("BLI-LST-101", "Alpha Item", map[string]any{objects.FieldKeyPriority: "low"})
	b2 := plannedBLI("BLI-LST-102", "Beta Item", map[string]any{objects.FieldKeyPriority: "high"})
	b3 := plannedBLI("BLI-LST-103", "Gamma Item", map[string]any{objects.FieldKeyPriority: "critical"})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, b1, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, b2, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, b3, objectStatusPlanned)

	verifySingleKindBasicQueries(t, tempDir, provider)
	verifySingleKindProjectionAndLimits(t, tempDir, provider)
}

func verifySingleKindBasicQueries(t *testing.T, tempDir string, provider storage.ObjectStorageProvider) {
	t.Helper()
	out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item")
	if err != nil || !strings.Contains(out, "BLI-LST-101") || !strings.Contains(out, "BLI-LST-102") || !strings.Contains(out, "BLI-LST-103") {
		t.Fatalf("basic list failed: out=%s, err=%v", out, err)
	}

	outFilter, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--filter", "priority=high")
	if err != nil || !strings.Contains(outFilter, "BLI-LST-102") || strings.Contains(outFilter, "BLI-LST-101") {
		t.Fatalf("filter list failed: out=%s, err=%v", outFilter, err)
	}

	outCount, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--count")
	if err != nil || !strings.Contains(outCount, "3") {
		t.Fatalf("count failed: out=%s, err=%v", outCount, err)
	}

	outSort, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--sort-asc")
	if err != nil || !strings.Contains(outSort, "Alpha Item") {
		t.Fatalf("sort failed: out=%s, err=%v", outSort, err)
	}
}

func verifySingleKindProjectionAndLimits(t *testing.T, tempDir string, provider storage.ObjectStorageProvider) {
	t.Helper()
	outGroup, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--group-by", "status")
	if err != nil || !strings.Contains(outGroup, "planned") {
		t.Fatalf("group-by failed: out=%s, err=%v", outGroup, err)
	}

	outFields, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--fields", "id,title,priority")
	if err != nil || !strings.Contains(outFields, "BLI-LST-101") {
		t.Fatalf("fields projection failed: out=%s, err=%v", outFields, err)
	}

	outYAML, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--format", "yaml")
	if err != nil || !strings.Contains(outYAML, "BLI-LST-101") {
		t.Fatalf("yaml format failed: out=%s, err=%v", outYAML, err)
	}

	outLim, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--limit", "1", "--offset", "1")
	if err != nil || outLim == "" {
		t.Fatalf("limit/offset failed: out=%s, err=%v", outLim, err)
	}

	if _, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--filter", "nonexistent_xyz=123"); err == nil {
		t.Fatal("expected error for invalid filter field")
	}
}

func TestInProcess_List_AllKinds_Matrix(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	// Seed objects of different kinds
	b1 := plannedBLI("BLI-ALL-101", "All Kinds BLI")
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, b1, objectStatusPlanned)

	// 1. List all kinds default (grouped by kind)
	outAll, err := executeObjectCommand(t, tempDir, provider, "list")
	if err != nil {
		t.Fatalf("list all kinds failed: %v", err)
	}
	if !strings.Contains(outAll, "BLI-ALL-101") && !strings.Contains(outAll, "backlog_item") {
		t.Errorf("expected backlog_item in all kinds output, got:\n%s", outAll)
	}

	// 2. List all kinds with --all-kinds flag
	outFlag, err := executeObjectCommand(t, tempDir, provider, "list", "--all-kinds")
	if err != nil {
		t.Fatalf("list --all-kinds failed: %v", err)
	}
	if !strings.Contains(outFlag, "backlog_item") {
		t.Errorf("expected backlog_item in --all-kinds output, got:\n%s", outFlag)
	}

	// 3. List all kinds grouped by field (status)
	outStatusGroup, err := executeObjectCommand(t, tempDir, provider, "list", "--group-by", "status")
	if err != nil {
		t.Fatalf("list all kinds with --group-by status failed: %v", err)
	}
	if !strings.Contains(outStatusGroup, "planned") && !strings.Contains(outStatusGroup, "validated") {
		t.Errorf("expected group status in output, got:\n%s", outStatusGroup)
	}

	// 4. List all kinds count
	outCount, err := executeObjectCommand(t, tempDir, provider, "list", "--count")
	if err != nil {
		t.Fatalf("list all kinds --count failed: %v", err)
	}
	if outCount == "" {
		t.Error("expected non-empty count output")
	}

	// 5. List with --internal (elevated mode requires enterprise license)
	_, errInternal := executeObjectCommand(t, tempDir, provider, "list", "--internal")
	if errInternal == nil || !strings.Contains(errInternal.Error(), "elevated object access (--internal) denied") {
		t.Errorf("expected license check error for --internal, got: %v", errInternal)
	}
}

func TestList_UnitHelpers(t *testing.T) {
	// 1. applyQuietProfileFilters without quiet profile (no-op)
	cmdNonQuiet := &cobra.Command{}
	filtersNonQuiet := map[string]any{"title": "Test"}
	applyQuietProfileFilters(cmdNonQuiet, filtersNonQuiet)
	if _, ok := filtersNonQuiet[objects.FieldKeyStatus]; ok {
		t.Error("expected status filter not to be added for non-quiet profile")
	}

	// 2. groupObjectsByField
	objs := []map[string]any{
		{"id": "1", "status": "planned"},
		{"id": "2", "status": "planned"},
		{"id": "3", "status": "complete"},
		{"id": "4"}, // missing status -> (none)
	}
	grouped := groupObjectsByField(objs, "status")
	if len(grouped["planned"]) != 2 {
		t.Errorf("expected 2 planned objects, got: %d", len(grouped["planned"]))
	}
	if len(grouped["complete"]) != 1 {
		t.Errorf("expected 1 complete object, got: %d", len(grouped["complete"]))
	}
	if len(grouped["(none)"]) != 1 {
		t.Errorf("expected 1 (none) object, got: %d", len(grouped["(none)"]))
	}

	// 3. applyGroupLimits
	limited := applyGroupLimits(grouped, 1, 0)
	for groupKey, groupObjs := range limited {
		if len(groupObjs) > 1 {
			t.Errorf("group %s has %d objects, want at most 1", groupKey, len(groupObjs))
		}
	}

	// 4. buildGroupedResult
	res := buildGroupedResult(grouped, objs)
	if res == nil || len(res.Groups) != len(grouped) {
		t.Fatalf("unexpected buildGroupedResult: %v", res)
	}
	if res.Meta["total_count"] != 4 {
		t.Errorf("expected total_count 4, got: %v", res.Meta["total_count"])
	}

	// 5. calculateEffectiveLimitFromContext
	storageCtx := &storage.StorageContext{MaxPageSize: 20}
	if lim := calculateEffectiveLimitFromContext(5, storageCtx); lim != 5 {
		t.Errorf("expected 5 when flag limit is set, got: %d", lim)
	}
	if lim := calculateEffectiveLimitFromContext(0, storageCtx); lim != 0 {
		t.Errorf("expected 0 when flag limit is 0, got: %d", lim)
	}

	// 6. ShouldSkipInternalKind
	if !ShouldSkipInternalKind("audit_event", false) {
		t.Error("expected audit_event to be skipped in non-elevated mode")
	}
	if ShouldSkipInternalKind("audit_event", true) {
		t.Error("expected audit_event not to be skipped in elevated mode")
	}
	if ShouldSkipInternalKind("backlog_item", false) {
		t.Error("expected backlog_item never to be skipped")
	}
}

func TestObjectList_KindFlagSymmetry(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	b1 := plannedBLI("BLI-KND-001", "Kind Symmetry Item", map[string]any{objects.FieldKeyPriority: "medium"})
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, b1, objectStatusPlanned)

	// 1. Positional only: zqk object list backlog_item
	outPos, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item")
	if err != nil || !strings.Contains(outPos, "BLI-KND-001") {
		t.Fatalf("positional list failed: err=%v, out=%s", err, outPos)
	}

	// 2. Flag only: zqk object list --kind backlog_item
	outFlag, err := executeObjectCommand(t, tempDir, provider, "list", "--kind", "backlog_item")
	if err != nil || !strings.Contains(outFlag, "BLI-KND-001") {
		t.Fatalf("flag list failed: err=%v, out=%s", err, outFlag)
	}

	// 3. Matching both (identical): zqk object list backlog_item --kind backlog_item
	outBoth, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--kind", "backlog_item")
	if err != nil || !strings.Contains(outBoth, "BLI-KND-001") {
		t.Fatalf("matching both list failed: err=%v, out=%s", err, outBoth)
	}

	// 4. Matching both (synonym alias + canonical): zqk object list bli --kind backlog_item
	outSynonym, err := executeObjectCommand(t, tempDir, provider, "list", "bli", "--kind", "backlog_item")
	if err != nil || !strings.Contains(outSynonym, "BLI-KND-001") {
		t.Fatalf("matching synonym list failed: err=%v, out=%s", err, outSynonym)
	}

	// 5. Mismatching contradiction: zqk object list backlog_item --kind requirement
	_, errMismatch := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--kind", "requirement")
	if errMismatch == nil {
		t.Fatal("expected error for contradicting positional and --kind flag, got nil")
	}
	if !strings.Contains(errMismatch.Error(), "contradicts") {
		t.Fatalf("expected error mentioning contradicts, got: %v", errMismatch)
	}

	// 6. Invalid kind in flag: zqk object list --kind nonexistent_kind_xyz
	_, errInvalidFlag := executeObjectCommand(t, tempDir, provider, "list", "--kind", "nonexistent_kind_xyz")
	if errInvalidFlag == nil {
		t.Fatal("expected error for invalid kind flag, got nil")
	}
	if !strings.Contains(errInvalidFlag.Error(), "unknown kind") && !strings.Contains(errInvalidFlag.Error(), "invalid kind") {
		t.Fatalf("expected unknown/invalid kind error, got: %v", errInvalidFlag)
	}

	// 7. Invalid kind in positional: zqk object list nonexistent_kind_xyz
	_, errInvalidPos := executeObjectCommand(t, tempDir, provider, "list", "nonexistent_kind_xyz")
	if errInvalidPos == nil {
		t.Fatal("expected error for invalid positional kind, got nil")
	}
	if !strings.Contains(errInvalidPos.Error(), "unknown kind") && !strings.Contains(errInvalidPos.Error(), "invalid kind") {
		t.Fatalf("expected unknown/invalid kind error, got: %v", errInvalidPos)
	}

	// 8. Neither provided: zqk object list (default lists all kinds)
	outAll, errAll := executeObjectCommand(t, tempDir, provider, "list")
	if errAll != nil || !strings.Contains(outAll, "BLI-KND-001") {
		t.Fatalf("default list all kinds failed: err=%v, out=%s", errAll, outAll)
	}
}

func TestParseStatusFilterValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  []string
		want []string
	}{
		{name: "nil", raw: nil, want: nil},
		{name: "empty", raw: []string{"", " , , "}, want: nil},
		{name: "single", raw: []string{"originated"}, want: []string{"originated"}},
		{name: "csv", raw: []string{"originated,in_progress"}, want: []string{"originated", "in_progress"}},
		{name: "csv_whitespace_and_empties", raw: []string{" originated , , in_progress , "}, want: []string{"originated", "in_progress"}},
		{name: "repeated", raw: []string{"originated", "in_progress"}, want: []string{"originated", "in_progress"}},
		{name: "mixed_dedupe", raw: []string{"originated,planned", "planned,in_progress"}, want: []string{"originated", "planned", "in_progress"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parseStatusFilterValues(tc.raw)
			if len(got) != len(tc.want) {
				t.Fatalf("parseStatusFilterValues(%v) = %v, want %v", tc.raw, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("index %d: got %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestInProcess_List_StatusFlag(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	ctx := stdctx.Background()
	bOrigHigh := plannedBLI("BLI-STS-101", "Originated High", map[string]any{
		objects.FieldKeyStatus:   "originated",
		objects.FieldKeyPriority: "high",
	})
	bOrigLow := plannedBLI("BLI-STS-102", "Originated Low", map[string]any{
		objects.FieldKeyStatus:   "originated",
		objects.FieldKeyPriority: "low",
	})
	bInProgHigh := plannedBLI("BLI-STS-103", "InProgress High", map[string]any{
		objects.FieldKeyStatus:   objectStatusInProgress,
		objects.FieldKeyPriority: "high",
	})
	bPlanned := plannedBLI("BLI-STS-104", "Planned Item", map[string]any{
		objects.FieldKeyStatus:   objectStatusPlanned,
		objects.FieldKeyPriority: "high",
	})
	bComplete := completeBLI("BLI-STS-105", "Complete Item")

	storage.CreateCASVisible(t, provider, ctx, secCtx, bOrigHigh, "originated")
	storage.CreateCASVisible(t, provider, ctx, secCtx, bOrigLow, "originated")
	storage.CreateCASVisible(t, provider, ctx, secCtx, bInProgHigh, objectStatusInProgress)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bPlanned, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bComplete, objectStatusComplete)

	t.Run("single_status", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--status", "originated")
		if err != nil {
			t.Fatalf("single --status failed: %v", err)
		}
		if !strings.Contains(out, "BLI-STS-101") || !strings.Contains(out, "BLI-STS-102") {
			t.Errorf("expected originated items in output, got:\n%s", out)
		}
		if strings.Contains(out, "BLI-STS-103") || strings.Contains(out, "BLI-STS-104") || strings.Contains(out, "BLI-STS-105") {
			t.Errorf("unexpected non-originated item in output:\n%s", out)
		}
	})

	t.Run("csv_multi_status", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--status", " originated , , in_progress ")
		if err != nil {
			t.Fatalf("CSV --status failed: %v", err)
		}
		for _, id := range []string{"BLI-STS-101", "BLI-STS-102", "BLI-STS-103"} {
			if !strings.Contains(out, id) {
				t.Errorf("expected %s in CSV --status output, got:\n%s", id, out)
			}
		}
		if strings.Contains(out, "BLI-STS-104") || strings.Contains(out, "BLI-STS-105") {
			t.Errorf("unexpected planned/complete item in CSV --status output:\n%s", out)
		}
	})

	t.Run("repeated_status_flag", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--status", "originated", "--status", "in_progress")
		if err != nil {
			t.Fatalf("repeated --status failed: %v", err)
		}
		for _, id := range []string{"BLI-STS-101", "BLI-STS-102", "BLI-STS-103"} {
			if !strings.Contains(out, id) {
				t.Errorf("expected %s in repeated --status output, got:\n%s", id, out)
			}
		}
		if strings.Contains(out, "BLI-STS-104") || strings.Contains(out, "BLI-STS-105") {
			t.Errorf("unexpected planned/complete item in repeated --status output:\n%s", out)
		}
	})

	t.Run("combined_status_filter_and_count", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item",
			"--status", "originated,in_progress",
			"--filter", "priority=high",
			"--fields", "id,status,priority",
			"--format", "json",
		)
		if err != nil {
			t.Fatalf("combined --status + --filter + --fields + --format json failed: %v", err)
		}
		if !strings.Contains(out, "BLI-STS-101") || !strings.Contains(out, "BLI-STS-103") {
			t.Errorf("expected BLI-STS-101 and BLI-STS-103, got:\n%s", out)
		}
		if strings.Contains(out, "BLI-STS-102") || strings.Contains(out, "BLI-STS-104") {
			t.Errorf("unexpected item in combined filtered output:\n%s", out)
		}

		outCount, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item",
			"--status", "originated,in_progress",
			"--filter", "priority=high",
			"--count",
		)
		if err != nil {
			t.Fatalf("combined --status + --filter + --count failed: %v", err)
		}
		if !strings.Contains(outCount, "2") {
			t.Errorf("expected count 2, got:\n%s", outCount)
		}
	})

	t.Run("unknown_status_returns_zero", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--status", "nonexistent_status_xyz")
		if err != nil {
			t.Fatalf("unknown --status should not error, got: %v", err)
		}
		for _, id := range []string{"BLI-STS-101", "BLI-STS-102", "BLI-STS-103", "BLI-STS-104", "BLI-STS-105"} {
			if strings.Contains(out, id) {
				t.Errorf("expected 0 results for unknown status, found %s in:\n%s", id, out)
			}
		}

		outCount, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--status", "nonexistent_status_xyz", "--count")
		if err != nil {
			t.Fatalf("unknown --status --count should not error, got: %v", err)
		}
		if !strings.Contains(outCount, "0") {
			t.Errorf("expected count 0 for unknown status, got:\n%s", outCount)
		}
	})
}

func TestApplySortDescFlag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		args        []string
		wantSortAsc bool
		wantErr     bool
	}{
		{
			name:        "default_ascending",
			args:        nil,
			wantSortAsc: true,
		},
		{
			name:        "sort_desc_sets_descending",
			args:        []string{"--sort-desc"},
			wantSortAsc: false,
		},
		{
			name:        "sort_desc_false_keeps_ascending",
			args:        []string{"--sort-desc=false"},
			wantSortAsc: true,
		},
		{
			name:        "sort_asc_false_and_sort_desc_true_agree",
			args:        []string{"--sort-asc=false", "--sort-desc"},
			wantSortAsc: false,
		},
		{
			name:        "sort_asc_true_and_sort_desc_false_agree",
			args:        []string{"--sort-asc=true", "--sort-desc=false"},
			wantSortAsc: true,
		},
		{
			name:    "conflict_explicit_sort_asc_true_and_sort_desc_true",
			args:    []string{"--sort-asc=true", "--sort-desc=true"},
			wantErr: true,
		},
		{
			name:    "conflict_explicit_sort_asc_and_sort_desc",
			args:    []string{"--sort-asc", "--sort-desc"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := NewListCmd()
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatalf("ParseFlags(%v) failed: %v", tc.args, err)
			}
			flags, err := clitool.ParseQueryFlags(cmd, nil, ParseFilterString)
			if err != nil {
				t.Fatalf("ParseQueryFlags failed: %v", err)
			}
			err = applySortDescFlag(cmd, flags)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected conflict error for args %v, got nil", tc.args)
				}
				if !strings.Contains(err.Error(), "conflicting sort flags") {
					t.Errorf("expected error mentioning conflicting sort flags, got: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for args %v: %v", tc.args, err)
			}
			if flags.SortAsc != tc.wantSortAsc {
				t.Errorf("args %v: got SortAsc=%v, want %v", tc.args, flags.SortAsc, tc.wantSortAsc)
			}
		})
	}
}

func executeKindObjectCommand(t *testing.T, projectRoot string, provider storage.ObjectStorageProvider, kind string, args ...string) (string, error) {
	t.Helper()
	rootCmd := clitool.NewCommandBuilder("zqk").Build()
	if rootCmd.PersistentFlags().Lookup("format") == nil {
		rootCmd.PersistentFlags().String("format", "table", "Output format")
	}
	objectCmd := NewObjectCmd()
	RegisterKindCommandsForKinds(objectCmd, []string{kind})
	rootCmd.AddCommand(objectCmd)

	fullArgs := append([]string{"object", kind}, args...)
	rootCmd.SetArgs(fullArgs)

	var buf bytes.Buffer
	testCtx := setTestCLIContext(t, rootCmd, projectRoot, provider)
	testCtx = pkgctx.WithCommandOutputWriter(testCtx, &buf)

	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	rootCmd.SetContext(testCtx)

	var propagate func(c *cobra.Command)
	propagate = func(c *cobra.Command) {
		c.SetContext(testCtx)
		c.SetOut(&buf)
		c.SetErr(&buf)
		for _, child := range c.Commands() {
			propagate(child)
		}
	}
	propagate(rootCmd)

	err := rootCmd.ExecuteContext(testCtx)
	return buf.String(), err
}

func TestInProcess_List_SortDescFlag(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	ctx := stdctx.Background()
	bAlpha := plannedBLI("BLI-SRT-101", "Alpha Item")
	bMiddle := plannedBLI("BLI-SRT-102", "Middle Item")
	bZeta := plannedBLI("BLI-SRT-103", "Zeta Item")

	storage.CreateCASVisible(t, provider, ctx, secCtx, bMiddle, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bZeta, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bAlpha, objectStatusPlanned)

	assertDescOrder := func(t *testing.T, out string) {
		t.Helper()
		idxZeta := strings.Index(out, "BLI-SRT-103")
		idxMiddle := strings.Index(out, "BLI-SRT-102")
		idxAlpha := strings.Index(out, "BLI-SRT-101")
		if idxZeta < 0 || idxMiddle < 0 || idxAlpha < 0 {
			t.Fatalf("expected all 3 items in output, got:\n%s", out)
		}
		if !(idxZeta < idxMiddle && idxMiddle < idxAlpha) {
			t.Errorf("expected descending order (Zeta < Middle < Alpha), got positions zeta=%d middle=%d alpha=%d\noutput:\n%s", idxZeta, idxMiddle, idxAlpha, out)
		}
	}

	t.Run("default_sort_ascending", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--format", "json")
		if err != nil {
			t.Fatalf("default ascending sort failed: %v", err)
		}
		idxAlpha := strings.Index(out, "BLI-SRT-101")
		idxMiddle := strings.Index(out, "BLI-SRT-102")
		idxZeta := strings.Index(out, "BLI-SRT-103")
		if idxAlpha < 0 || idxMiddle < 0 || idxZeta < 0 {
			t.Fatalf("expected all 3 items in output, got:\n%s", out)
		}
		if !(idxAlpha < idxMiddle && idxMiddle < idxZeta) {
			t.Errorf("expected ascending order (Alpha < Middle < Zeta), got positions alpha=%d middle=%d zeta=%d\noutput:\n%s", idxAlpha, idxMiddle, idxZeta, out)
		}
	})

	t.Run("object_list_sort_desc", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--sort-desc", "--format", "json")
		if err != nil {
			t.Fatalf("object list --sort-desc failed: %v", err)
		}
		assertDescOrder(t, out)
	})

	t.Run("object_list_sort_desc_with_limit", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--sort-desc", "--limit", "2", "--format", "json")
		if err != nil {
			t.Fatalf("object list --sort-desc --limit 2 failed: %v", err)
		}
		if !strings.Contains(out, "BLI-SRT-103") || !strings.Contains(out, "BLI-SRT-102") {
			t.Errorf("expected top 2 descending items (Zeta, Middle) in output, got:\n%s", out)
		}
		if strings.Contains(out, "BLI-SRT-101") {
			t.Errorf("did not expect Alpha in --sort-desc --limit 2 output, got:\n%s", out)
		}
	})

	t.Run("kind_list_sort_desc", func(t *testing.T) {
		out, err := executeKindObjectCommand(t, tempDir, provider, "backlog_item", "list", "--sort-by", "title", "--sort-desc", "--format", "json")
		if err != nil {
			t.Fatalf("object <kind> list --sort-desc failed: %v", err)
		}
		assertDescOrder(t, out)
	})

	t.Run("conflict_sort_asc_true_and_sort_desc", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--sort-asc=true", "--sort-desc")
		if err == nil {
			t.Fatal("expected error when both --sort-asc=true and --sort-desc are specified, got nil")
		}
		if !strings.Contains(err.Error(), "conflicting sort flags") {
			t.Errorf("expected conflicting sort flags error, got: %v", err)
		}
	})

	t.Run("sort_asc_false_and_sort_desc_allowed", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--sort-by", "title", "--sort-asc=false", "--sort-desc", "--format", "json")
		if err != nil {
			t.Fatalf("expected --sort-asc=false --sort-desc to succeed, got: %v", err)
		}
		assertDescOrder(t, out)
	})
}

func seedListPlanFixture(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, planID, title string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:          planID,
		objects.FieldKeyKind:        objects.KindPriorityPlan,
		objects.FieldKeyTitle:       title,
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyActiveOrder: 1,
	}, objects.ObjectStatusActive)
}

func TestInProcess_List_PlanFlag(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	ctx := stdctx.Background()
	planA := "PRI-LIST-PLAN-A"
	planB := "PRI-LIST-PLAN-B"
	seedListPlanFixture(t, provider, secCtx, planA, "List Plan A")
	seedListPlanFixture(t, provider, secCtx, planB, "List Plan B")

	bliA1 := plannedBLI("BLI-PLAN-A1", "Plan A Item 1", map[string]any{
		objects.FieldKeyPriorityPlanRef: planA,
	})
	bliA2 := plannedBLI("BLI-PLAN-A2", "Plan A Item 2", map[string]any{
		objects.FieldKeyPriorityPlanRef: planA,
	})
	bliB1 := plannedBLI("BLI-PLAN-B1", "Plan B Item 1", map[string]any{
		objects.FieldKeyPriorityPlanRef: planB,
	})
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliA1, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliA2, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliB1, objectStatusPlanned)

	t.Run("filters_by_priority_plan_ref", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--plan", planA)
		if err != nil {
			t.Fatalf("--plan filter failed: %v", err)
		}
		if !strings.Contains(out, "BLI-PLAN-A1") || !strings.Contains(out, "BLI-PLAN-A2") {
			t.Errorf("expected plan A items in output, got:\n%s", out)
		}
		if strings.Contains(out, "BLI-PLAN-B1") {
			t.Errorf("did not expect plan B item in --plan %s output:\n%s", planA, out)
		}
	})

	t.Run("json_table_parity", func(t *testing.T) {
		outJSON, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--plan", planA, "--format", "json", "--fields", "id")
		if err != nil {
			t.Fatalf("--plan json failed: %v", err)
		}
		outTable, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--plan", planA, "--format", "table", "--fields", "id")
		if err != nil {
			t.Fatalf("--plan table failed: %v", err)
		}
		for _, id := range []string{"BLI-PLAN-A1", "BLI-PLAN-A2"} {
			if !strings.Contains(outJSON, id) {
				t.Errorf("json missing %s:\n%s", id, outJSON)
			}
			if !strings.Contains(outTable, id) {
				t.Errorf("table missing %s:\n%s", id, outTable)
			}
		}
		if strings.Contains(outJSON, "BLI-PLAN-B1") || strings.Contains(outTable, "BLI-PLAN-B1") {
			t.Errorf("unexpected plan B item in json/table parity output\njson:\n%s\ntable:\n%s", outJSON, outTable)
		}
	})

	t.Run("unknown_plan_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--plan", "PRI-DOES-NOT-EXIST-999")
		if err == nil {
			t.Fatal("expected error for unknown --plan ID, got nil")
		}
		msg := err.Error()
		if !strings.Contains(msg, "unknown --plan") && !strings.Contains(msg, "not found") {
			t.Errorf("expected clear unknown-plan error, got: %v", err)
		}
	})

	t.Run("malformed_plan_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--plan", "BLI-NOT-A-PLAN")
		if err == nil {
			t.Fatal("expected error for malformed --plan ID, got nil")
		}
		if !strings.Contains(err.Error(), "invalid --plan") {
			t.Errorf("expected invalid --plan error, got: %v", err)
		}
	})
}
