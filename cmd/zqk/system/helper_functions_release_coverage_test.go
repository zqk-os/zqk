package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func writeHelperFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
}

func outputCommand(t *testing.T) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "test"}
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	return cmd, &buf
}

func TestHashRegistryHelpers_DetectCASFilesAndExtractIDs(t *testing.T) {
	dir := t.TempDir()
	hash := strings.Repeat("a", 64)
	if !isCASFile(hash + ".yaml") {
		t.Error("64 hex characters plus .yaml should be a CAS file")
	}
	for _, name := range []string{"BLI-001.yaml", strings.Repeat("z", 64) + ".yaml", hash + ".json"} {
		if isCASFile(name) {
			t.Errorf("%q should not be a CAS file", name)
		}
	}

	content := "id: BLI-HASH-001\nkind: backlog_item\n"
	casPath := filepath.Join(dir, hash+".yaml")
	writeHelperFixture(t, casPath, content)
	id, err := extractObjectIDFromYAMLFile(casPath)
	if err != nil || id != "BLI-HASH-001" {
		t.Errorf("extractObjectIDFromYAMLFile = %q, %v", id, err)
	}
	mismatch, actual, err := checkCASHashMismatch(casPath)
	if err != nil || !mismatch || actual != storage.CalculateSHA256Hash([]byte(content)) {
		t.Errorf("checkCASHashMismatch = mismatch %v hash %q err %v", mismatch, actual, err)
	}

	matching := filepath.Join(dir, storage.CalculateSHA256Hash([]byte(content))+".yaml")
	writeHelperFixture(t, matching, content)
	if mismatch, _, err := checkCASHashMismatch(matching); err != nil || mismatch {
		t.Errorf("matching CAS file reported mismatch=%v err=%v", mismatch, err)
	}
	plain := filepath.Join(dir, "BLI-HASH-001.yaml")
	writeHelperFixture(t, plain, content)
	if mismatch, actual, err := checkCASHashMismatch(plain); err != nil || mismatch || actual != "" {
		t.Errorf("non-CAS file mismatch=%v hash=%q err=%v", mismatch, actual, err)
	}
	if _, _, err := checkCASHashMismatch(filepath.Join(dir, strings.Repeat("b", 64)+".yaml")); err == nil {
		t.Error("missing CAS file should return an error")
	}

	noID := filepath.Join(dir, "noid.yaml")
	writeHelperFixture(t, noID, "kind: backlog_item\n")
	if _, err := extractObjectIDFromYAMLFile(noID); err == nil || !strings.Contains(err.Error(), "object ID not found") {
		t.Errorf("missing ID error = %v", err)
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	writeHelperFixture(t, invalid, "id: [unterminated\n")
	if _, err := extractObjectIDFromYAMLFile(invalid); err == nil {
		t.Error("invalid YAML should fail")
	}
	if _, err := extractObjectIDFromYAMLFile(filepath.Join(dir, "absent.yaml")); err == nil {
		t.Error("missing file should fail")
	}

	updateCtx := initializeHashRegistryUpdateContext(nil, dir, []string{"backlog_item"})
	if updateCtx.ProjectRoot != dir || updateCtx.KindToFiles == nil {
		t.Errorf("hash registry context = %+v", updateCtx)
	}
	if !shouldProcessEntry(updateCtx, &ObjectIDCacheEntry{Kind: "backlog_item"}) {
		t.Error("affected kind should be processed")
	}
	if shouldProcessEntry(updateCtx, &ObjectIDCacheEntry{Kind: "goal"}) {
		t.Error("unaffected kind should be skipped")
	}
	if !shouldProcessEntry(&HashRegistryUpdateContext{}, &ObjectIDCacheEntry{Kind: "goal"}) {
		t.Error("all kinds should be processed when no affected kinds are set")
	}

	info, err := fileutil.Stat(plain)
	if err != nil {
		t.Fatal(err)
	}
	if isFileModified(&ObjectIDCacheEntry{FilePath: plain, MTime: info.ModTime()}) {
		t.Error("unchanged file should not be modified")
	}
	if !isFileModified(&ObjectIDCacheEntry{FilePath: plain, MTime: info.ModTime().Add(-time.Hour)}) {
		t.Error("file newer than cached time should be modified")
	}
	if isFileModified(&ObjectIDCacheEntry{FilePath: filepath.Join(dir, "gone.yaml")}) {
		t.Error("missing file should not be modified")
	}

	if got := updateHashRegistryForKind(&HashRegistryUpdateContext{ProjectRoot: dir}, "kind_without_directory_xyz", nil); got != 0 {
		t.Errorf("unknown kind updated %d files", got)
	}

	registry := storage.NewHashRegistry(pkgctx.NewSystemContext(), "backlog_item", dir)
	if !updateFileHash(registry, plain) {
		t.Error("updateFileHash should record an existing file")
	}
	if updateFileHash(registry, filepath.Join(dir, "absent.yaml")) {
		t.Error("updateFileHash should skip a missing file")
	}
}

func TestSnapshotScenarioFieldHelpers_SelectSnapableFields(t *testing.T) {
	if checkObjectHasSnapableTrait(nil) {
		t.Error("nil spec should not be snapable")
	}
	if !checkObjectHasSnapableTrait(&objects.Spec{Traits: []string{"auditable", "snapable"}}) {
		t.Error("spec with snapable trait should be snapable")
	}
	if checkObjectHasSnapableTrait(&objects.Spec{Traits: []string{"auditable"}}) {
		t.Error("spec without snapable trait should not be snapable")
	}
	for _, key := range []string{"id", "kind", "created_at", "updated_at", "created_by", "updated_by", "schema_version", "status", objects.FieldKeyOriginProject, objects.FieldKeyOriginSystem} {
		if !isSnapshotMetadataField(key) {
			t.Errorf("%s should be snapshot metadata", key)
		}
	}
	if isSnapshotMetadataField("title") {
		t.Error("title should not be snapshot metadata")
	}
	if checkFieldHasSnapableTrait(map[string]any{"type": "string"}) {
		t.Error("field without traits should not be snapable")
	}
	if !checkFieldHasSnapableTrait(map[string]any{"type": "string", "traits": []any{"snapable"}}) {
		t.Error("field with snapable trait should be snapable")
	}

	logger := logging.GetLoggerFromProfile("system")
	if got, excluded := applyFieldHandlersToValue("value", nil, nil, "title", logger); got != "value" || excluded {
		t.Errorf("no handlers = %v, excluded=%v", got, excluded)
	}
	exclude := &objects.SnapableFieldConfig{DataHandlers: map[string]*objects.SnapableFieldHandler{"exclude": {Handler: "exclude"}}}
	if _, excluded := applyFieldHandlersToValue("secret", exclude, map[string]any{}, "secret", logger); !excluded {
		t.Errorf("exclude handler excluded=%v", excluded)
	}
	unknown := &objects.SnapableFieldConfig{DataHandlers: map[string]*objects.SnapableFieldHandler{"unknown": {Handler: "handler_that_does_not_exist"}}}
	if got, excluded := applyFieldHandlersToValue("keep", unknown, map[string]any{}, "title", logger); got != "keep" || excluded {
		t.Errorf("unknown handler = %v, excluded=%v", got, excluded)
	}

	spec := &objects.Spec{ResolvedFields: map[string]any{
		"title":    map[string]any{"type": "string", "traits": []any{"snapable"}},
		"internal": map[string]any{"type": "string"},
		"odd":      "not a map",
	}}
	if got, include, _ := processField("extra", "x", spec, logger); got != "x" || !include {
		t.Errorf("field outside spec = %v include=%v", got, include)
	}
	if got, include, _ := processField("odd", "x", spec, logger); got != "x" || !include {
		t.Errorf("non-map field definition = %v include=%v", got, include)
	}
	if got, include, _ := processField("internal", "x", spec, logger); got != nil || include {
		t.Errorf("non-snapable field = %v include=%v", got, include)
	}
	if got, include, _ := processField("title", "Snapshot title", spec, logger); got != "Snapshot title" || !include {
		t.Errorf("snapable field = %v include=%v", got, include)
	}
}

func TestInitSnapshotHelpers_ValidateFilesAndProjectRoots(t *testing.T) {
	dir := t.TempDir()
	if err := validateSnapshotFile(filepath.Join(dir, "missing.snap")); err == nil || !strings.Contains(err.Error(), "snapshot file not found") {
		t.Errorf("missing snapshot error = %v", err)
	}
	snap := filepath.Join(dir, "present.snap")
	writeHelperFixture(t, snap, "snapshot")
	if err := validateSnapshotFile(snap); err != nil {
		t.Errorf("existing snapshot error = %v", err)
	}

	scenarioSnapshot := filepath.Join(dir, "project", "test-scenarios", "case", "snapshot.snap")
	if got := findOriginalProjectRootFromSnapshotPath(scenarioSnapshot); got != filepath.Join(dir, "project") {
		t.Errorf("scenario snapshot root = %q", got)
	}

	if verifyProjectRoot(dir) {
		t.Error("empty directory should not be a project root")
	}
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if !verifyProjectRoot(dir) {
		t.Error("directory with process data should be a project root")
	}

	obj := map[string]any{"title": "x"}
	ensureObjectFields(obj, "BLI-1", "backlog_item")
	if obj["id"] != "BLI-1" || obj["kind"] != "backlog_item" {
		t.Errorf("ensureObjectFields = %#v", obj)
	}
	existing := map[string]any{"id": "BLI-2", "kind": "goal"}
	ensureObjectFields(existing, "BLI-1", "backlog_item")
	if existing["id"] != "BLI-2" || existing["kind"] != "goal" {
		t.Errorf("existing fields changed: %#v", existing)
	}

	logger := logging.GetLoggerFromProfile("system")
	if err := handleWipeMode(dir, false, false, logger); err != nil {
		t.Errorf("wipe disabled error = %v", err)
	}
	if err := handleWipeMode(dir, true, false, logger); err == nil || !strings.Contains(err.Error(), "requires --force") {
		t.Errorf("wipe without force error = %v", err)
	}
	if err := handleWipeMode(dir, true, true, logger); err != nil {
		t.Errorf("wipe with force error = %v", err)
	}
	if err := handleWipeMode(t.TempDir(), true, false, logger); err != nil {
		t.Errorf("wipe without process directory error = %v", err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), dir)
	restore := unsetTestRoot()
	if got := zqkenv.TestRoot().Get(); got != "" {
		t.Errorf("test root after unset = %q", got)
	}
	restore()
	if got := zqkenv.TestRoot().Get(); got != dir {
		t.Errorf("test root after restore = %q, want %q", got, dir)
	}
	t.Setenv(zqkenv.TestRoot().Name(), "")
	unsetTestRoot()()

	fileObj := filepath.Join(dir, "objects", "BLI-FILE-001.yaml")
	writeHelperFixture(t, fileObj, "id: BLI-FILE-001\nkind: backlog_item\ntitle: From file\n")
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(dir); err != nil {
			t.Logf("strip isolated root: %v", err)
		}
	})
	store, err := storage.NewFileObjectStorageForTest(dir)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Shutdown(context.Background()) })
	secCtx := pkgctx.NewSystemSecurityContext()
	got, err := readObjectFromOriginalProject(context.Background(), store, secCtx, "BLI-FILE-001", filepath.Join("objects", "BLI-FILE-001.yaml"), dir, logger)
	if err != nil || got["title"] != "From file" {
		t.Errorf("read from relative file path = %#v, %v", got, err)
	}
	got, err = readObjectFromOriginalProject(context.Background(), store, secCtx, "BLI-FILE-001", fileObj, dir, logger)
	if err != nil || got["id"] != "BLI-FILE-001" {
		t.Errorf("read from absolute file path = %#v, %v", got, err)
	}
	if _, err := readObjectFromOriginalProject(context.Background(), store, secCtx, "BLI-NONE", "", dir, logger); err == nil || !strings.Contains(err.Error(), "object not found") {
		t.Errorf("missing object without path error = %v", err)
	}
	if _, err := readObjectFromOriginalProject(context.Background(), store, secCtx, "BLI-NONE", "objects/missing.yaml", dir, logger); err == nil {
		t.Error("missing file path should fail")
	}
	badYAML := filepath.Join(dir, "objects", "bad.yaml")
	writeHelperFixture(t, badYAML, "id: [unterminated\n")
	if _, err := readObjectFromOriginalProject(context.Background(), store, secCtx, "BLI-NONE", badYAML, dir, logger); err == nil {
		t.Error("invalid YAML should fail")
	}

	if _, err := convertJSONSnapshotToObjects(&CheckSnapshot{}, logger); err == nil || !strings.Contains(err.Error(), "missing project_root") {
		t.Errorf("snapshot without project root error = %v", err)
	}

	objectsOut, err := convertCompressedSnapshotToObjects([]map[string]any{
		{"object_id": "BLI-FILE-001", objects.FieldKeyObjectKind: "backlog_item", objects.FieldKeyFilePath: fileObj},
		{"object_id": "", objects.FieldKeyObjectKind: "backlog_item"},
		{"object_id": "BLI-GONE", objects.FieldKeyObjectKind: "backlog_item"},
	}, dir, logger)
	if err != nil {
		t.Fatalf("convert compressed snapshot: %v", err)
	}
	if len(objectsOut) != 1 || objectsOut[0]["id"] != "BLI-FILE-001" || objectsOut[0]["kind"] != "backlog_item" {
		t.Errorf("converted snapshot objects = %#v", objectsOut)
	}
}

func TestGitAnalyzeHelpers_FormatCommitOutput(t *testing.T) {
	commit := &git.Commit{
		ShortHash:       "abc1234",
		Author:          "Dev",
		AuthorEmail:     "dev@example.com",
		Date:            time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC),
		Subject:         "Implement coverage [BLI-1]",
		BacklogItemRefs: []string{"BLI-1"},
		MilestoneRefs:   []string{"MIL-1"},
		GoalRefs:        []string{"GOAL-1"},
		FilesChanged:    []git.FileChange{{}, {}},
		LinesAdded:      12,
		LinesRemoved:    3,
	}
	var details bytes.Buffer
	writeCommitDetails(&details, commit)
	for _, want := range []string{
		"Commit: abc1234",
		"Author: Dev <dev@example.com>",
		"Date: 2026-12-20 10:30:00",
		"Message: Implement coverage [BLI-1]",
		"Backlog Items: [BLI-1]",
		"Milestones: [MIL-1]",
		"Goals: [GOAL-1]",
		"Files: 2 changed, +12 -3 lines",
	} {
		if !strings.Contains(details.String(), want) {
			t.Errorf("commit details missing %q:\n%s", want, details.String())
		}
	}

	cmd, buf := outputCommand(t)
	if err := outputCommitsTable(cmd, []*git.Commit{commit}); err != nil {
		t.Fatalf("table output: %v", err)
	}
	if !strings.Contains(buf.String(), "Analyzed 1 commits:") || !strings.Contains(buf.String(), "Commit: abc1234") {
		t.Errorf("table output = %q", buf.String())
	}

	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().StringP("format", "f", "", "")
	child := &cobra.Command{Use: "analyze"}
	root.AddCommand(child)
	jsonBuf := &bytes.Buffer{}
	child.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), jsonBuf))
	if err := root.PersistentFlags().Set("format", "json"); err != nil {
		t.Fatal(err)
	}
	if err := outputCommitsStructured(child, []*git.Commit{commit}); err != nil {
		t.Fatalf("structured output: %v", err)
	}
	var parsed map[string][]map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("structured output is not JSON: %v\n%s", err, jsonBuf.String())
	}
	if len(parsed["commits"]) != 1 || parsed["commits"][0]["ShortHash"] != "abc1234" {
		t.Errorf("structured commits = %#v", parsed)
	}
	repo, err := findGitRepository()
	if err != nil {
		t.Fatalf("findGitRepository: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(repo, ".git")); err != nil {
		t.Errorf("found repository %q has no .git: %v", repo, err)
	}
}
