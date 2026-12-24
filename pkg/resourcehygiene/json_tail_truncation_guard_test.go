// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package resourcehygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type systemCheckSnapshotFixture struct {
	SchemaVersion string                       `json:"schema_version"`
	GeneratedAt   string                       `json:"generated_at"`
	Status        string                       `json:"status"`
	Checks        []systemCheckEntryFixture    `json:"checks"`
	Metadata      map[string]map[string]string `json:"metadata"`
}

type systemCheckEntryFixture struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func buildNestedSystemCheckJSON(t *testing.T, minBytes int) []byte {
	t.Helper()

	doc := systemCheckSnapshotFixture{
		SchemaVersion: "v1",
		GeneratedAt:   "2026-12-24T16:00:00Z",
		Status:        "healthy",
		Metadata: map[string]map[string]string{
			"guard": {
				"plan":   "PRI-1798128028537095000-7c86343e",
				"policy": "fail_closed_json_tail_truncation",
			},
		},
	}

	padding := strings.Repeat("diagnostic-payload-segment-", 16)
	for i := 0; ; i++ {
		doc.Checks = append(doc.Checks, systemCheckEntryFixture{
			ID:      fmt.Sprintf("CHK-%05d", i),
			Status:  "pass",
			Message: fmt.Sprintf("check %d %s", i, padding),
		})
		if i%64 == 0 && i > 0 {
			encoded, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				t.Fatalf("marshal system-check fixture: %v", err)
			}
			if len(encoded) >= minBytes {
				return encoded
			}
		}
	}
}

func assertFileReferencesIdent(t *testing.T, filename, identName string) {
	t.Helper()

	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, filename, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", filename, err)
	}
	found := false
	ast.Inspect(parsed, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, isIdent := call.Fun.(*ast.Ident); isIdent && ident.Name == identName {
			found = true
			return false
		}
		return true
	})
	if !found {
		t.Fatalf("expected %s to call %s", filename, identName)
	}
}

func TestJSONTailTruncationGuard_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	excluded := []string{
		"system-check.json",
		"SYSTEM-CHECK.JSON",
		"report.Json",
		"daemon.pid",
		"steward.lock",
	}
	for _, name := range excluded {
		if isTailTruncatableLogFile(name) {
			t.Errorf("isTailTruncatableLogFile(%q) = true, want false", name)
		}
	}

	included := []string{
		"app.log",
		"events.jsonl",
		"trace.txt",
		"job.stdout",
		"job.stderr",
		"worker.stdio",
		"run.out",
		"run.err",
	}
	for _, name := range included {
		if !isTailTruncatableLogFile(name) {
			t.Errorf("isTailTruncatableLogFile(%q) = false, want true", name)
		}
	}

	assertFileReferencesIdent(t, "file_budgets.go", "isTailTruncatableLogFile")
	assertFileReferencesIdent(t, "reaper.go", "isTailTruncatableLogFile")
}

type jsonGuardFixtureSet struct {
	root         string
	systemCheck  string
	appLog       string
	eventsJSONL  string
	staleReport  string
	jsonOrig     []byte
	appLogOrig   []byte
	eventsOrig   []byte
	staleOrig    []byte
	maxFileBytes int64
	retentionAge time.Duration
}

func setupJSONGuardFixtures(t *testing.T) jsonGuardFixtureSet {
	t.Helper()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	now := time.Now().UTC()
	agedTime := now.Add(-72 * time.Hour)

	const maxFileBytes int64 = 4 * 1024
	jsonOrig := buildNestedSystemCheckJSON(t, 12*1024)
	appLogOrig := buildActiveLogLines("app", 150, 96)
	eventsOrig := buildActiveJSONLLines("events", 150, 96)
	staleOrig := []byte("{\n  \"stale\": true\n}\n")

	f := jsonGuardFixtureSet{
		root:         root,
		systemCheck:  filepath.Join(logsDir, "system-check.json"),
		appLog:       filepath.Join(logsDir, "app.log"),
		eventsJSONL:  filepath.Join(logsDir, "events.jsonl"),
		staleReport:  filepath.Join(logsDir, "stale-report.json"),
		jsonOrig:     jsonOrig,
		appLogOrig:   appLogOrig,
		eventsOrig:   eventsOrig,
		staleOrig:    staleOrig,
		maxFileBytes: maxFileBytes,
		retentionAge: 48 * time.Hour,
	}

	writeTimedFixture(t, f.systemCheck, f.jsonOrig, now)
	writeTimedFixture(t, f.appLog, f.appLogOrig, now)
	writeTimedFixture(t, f.eventsJSONL, f.eventsOrig, now)
	writeTimedFixture(t, f.staleReport, f.staleOrig, agedTime)

	return f
}

func assertUnchangedBytes(t *testing.T, path string, want []byte) {
	t.Helper()

	got, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s was unexpectedly modified (got %d bytes, want %d bytes)", path, len(got), len(want))
	}
}

func assertTruncatedLog(t *testing.T, path string, origLen int) {
	t.Helper()

	got, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read truncated %s: %v", path, err)
	}
	if len(got) == 0 || len(got) >= origLen {
		t.Fatalf("expected %s to be truncated from %d bytes, got %d bytes", path, origLen, len(got))
	}
}

func assertValidSystemCheckPreserved(t *testing.T, path string, want []byte) {
	t.Helper()

	assertUnchangedBytes(t, path, want)
	got, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !json.Valid(got) {
		t.Fatalf("expected %s to remain valid JSON", path)
	}
	var decoded systemCheckSnapshotFixture
	if unmarshalErr := json.Unmarshal(got, &decoded); unmarshalErr != nil {
		t.Fatalf("unmarshal %s: %v", path, unmarshalErr)
	}
	if decoded.SchemaVersion != "v1" || decoded.Status != "healthy" || len(decoded.Checks) == 0 {
		t.Fatalf("unexpected decoded system-check snapshot: %+v", decoded)
	}
}

func assertFixturesUntouchedAfterDryRun(t *testing.T, f jsonGuardFixtureSet) {
	t.Helper()
	assertValidSystemCheckPreserved(t, f.systemCheck, f.jsonOrig)
	assertUnchangedBytes(t, f.appLog, f.appLogOrig)
	assertUnchangedBytes(t, f.eventsJSONL, f.eventsOrig)
	assertUnchangedBytes(t, f.staleReport, f.staleOrig)
}

func assertFixturesEnforcedAfterLiveRun(t *testing.T, f jsonGuardFixtureSet, opName string) {
	t.Helper()
	assertValidSystemCheckPreserved(t, f.systemCheck, f.jsonOrig)
	assertTruncatedLog(t, f.appLog, len(f.appLogOrig))
	assertTruncatedLog(t, f.eventsJSONL, len(f.eventsOrig))
	if fileutil.Exists(f.staleReport) {
		t.Fatalf("expected aged stale-report.json to be pruned by %s", opName)
	}
}

func TestJSONTailTruncationGuard_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	t.Run("sweep_file_budgets_dry_run_and_live", func(t *testing.T) {
		t.Parallel()
		f := setupJSONGuardFixtures(t)
		policies := []FileBudgetPolicy{{
			Directory:    paths.LogsDir,
			MaxBytes:     defaultDirBudget16MB,
			MaxFileBytes: f.maxFileBytes,
			MaxAge:       f.retentionAge,
			Policy:       "rotate_and_prune",
		}}

		drySummary, err := SweepFileBudgets(f.root, policies, true)
		if err != nil {
			t.Fatalf("dry-run SweepFileBudgets: %v", err)
		}
		if dryTel := drySummary.Directories[paths.LogsDir]; dryTel.FilesReclaimed != 3 || dryTel.BytesReclaimed <= 0 {
			t.Fatalf("expected 3 reclaimed entries (app.log, events.jsonl, stale-report.json) in dry-run, got %+v", dryTel)
		}
		assertFixturesUntouchedAfterDryRun(t, f)

		liveSummary, err := SweepFileBudgets(f.root, policies, false)
		if err != nil {
			t.Fatalf("live SweepFileBudgets: %v", err)
		}
		if liveTel := liveSummary.Directories[paths.LogsDir]; liveTel.FilesReclaimed != 3 || liveTel.BytesReclaimed <= 0 {
			t.Fatalf("expected 3 reclaimed entries in live SweepFileBudgets, got %+v", liveTel)
		}
		assertFixturesEnforcedAfterLiveRun(t, f, "SweepFileBudgets")
	})

	t.Run("enforce_log_retention_dry_run_and_live", func(t *testing.T) {
		t.Parallel()
		f := setupJSONGuardFixtures(t)

		dryCount, dryReclaimed, _, err := EnforceLogRetention(f.root, f.retentionAge, f.maxFileBytes, true)
		if err != nil {
			t.Fatalf("dry-run EnforceLogRetention: %v", err)
		}
		if dryCount != 3 || dryReclaimed <= 0 {
			t.Fatalf("expected 3 reclaimed entries in dry-run EnforceLogRetention, got count=%d reclaimed=%d", dryCount, dryReclaimed)
		}
		assertFixturesUntouchedAfterDryRun(t, f)

		liveCount, liveReclaimed, _, err := EnforceLogRetention(f.root, f.retentionAge, f.maxFileBytes, false)
		if err != nil {
			t.Fatalf("live EnforceLogRetention: %v", err)
		}
		if liveCount != 3 || liveReclaimed <= 0 {
			t.Fatalf("expected 3 reclaimed entries in live EnforceLogRetention, got count=%d reclaimed=%d", liveCount, liveReclaimed)
		}
		assertFixturesEnforcedAfterLiveRun(t, f, "EnforceLogRetention")
	})
}

func TestJSONTailTruncationGuard_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	systemCheckPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json")

	const minAdversarialBytes = 2*1024*1024 + 128*1024 // > 2.1 MiB, exceeds defaultLogMaxFileSize (2 MiB)
	origPayload := buildNestedSystemCheckJSON(t, minAdversarialBytes)
	if int64(len(origPayload)) <= defaultLogMaxFileSize {
		t.Fatalf("fixture size %d must exceed defaultLogMaxFileSize %d", len(origPayload), defaultLogMaxFileSize)
	}
	if !json.Valid(origPayload) {
		t.Fatalf("generated adversarial fixture is not valid JSON")
	}

	writeTimedFixture(t, systemCheckPath, origPayload, time.Now().UTC())

	summary, err := SweepFileBudgets(root, DefaultFileBudgets(), false)
	if err != nil {
		t.Fatalf("SweepFileBudgets: %v", err)
	}
	if logsTel := summary.Directories[paths.LogsDir]; logsTel.FilesReclaimed != 0 || logsTel.BytesReclaimed != 0 {
		t.Fatalf("expected 0 files reclaimed for fresh oversized system-check.json in SweepFileBudgets, got %+v", logsTel)
	}
	assertValidSystemCheckPreserved(t, systemCheckPath, origPayload)

	reapedCount, reclaimedBytes, reapedPaths, err := EnforceLogRetention(root, 48*time.Hour, defaultLogMaxFileSize, false)
	if err != nil {
		t.Fatalf("EnforceLogRetention: %v", err)
	}
	if reapedCount != 0 || reclaimedBytes != 0 || len(reapedPaths) != 0 {
		t.Fatalf("expected 0 files touched for fresh oversized system-check.json in EnforceLogRetention, got count=%d bytes=%d paths=%v",
			reapedCount, reclaimedBytes, reapedPaths)
	}
	assertValidSystemCheckPreserved(t, systemCheckPath, origPayload)
}
