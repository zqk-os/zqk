package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestDestinationCacheKey_sameFilePathDedupesLogicalNames(t *testing.T) {
	root := "/project"
	p1 := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "components", "foo-events.json")
	p2 := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "components", "bar", "..", "foo-events.json")

	a := &pkgctx.LogDestination{FilePath: p1, Name: "component_foo"}
	b := &pkgctx.LogDestination{FilePath: p2, Name: "component_bar"}

	ka := destinationCacheKey("component_foo", a)
	kb := destinationCacheKey("component_bar", b)
	if ka != kb {
		t.Fatalf("expected same cache key for same normalized path: %q vs %q (paths %q %q)", ka, kb, p1, p2)
	}
}

func TestDedupeWriter(t *testing.T) {
	dcl := &decisionContextLogger{
		destCache:   make(map[string]*destination),
		projectRoot: "/project",
	}

	path := "/project/test.log"
	destConfig := &pkgctx.LogDestination{FilePath: path, Name: "test", Formatter: "json"}

	// Ensure destCache is initialized as in getOrCreateDestination
	dcl.destCache = make(map[string]*destination)

	d1 := dcl.getOrCreateDestination("test1", destConfig)
	d2 := dcl.getOrCreateDestination("test2", destConfig)

	if d1 != d2 {
		t.Fatal("expected same destination object")
	}
}

func TestDestinationCacheKey_nonFileUsesLogicalName(t *testing.T) {
	d := &pkgctx.LogDestination{Writer: "stdout", Formatter: "text"}
	k := destinationCacheKey("stdout", d)
	if k != "stdout" {
		t.Fatalf("got %q want stdout", k)
	}
}

func TestDecisionContextLogger_CloneIsolationContextAndSanitization(t *testing.T) {
	t.Parallel()

	type opKey struct{}
	parentOpCtx := context.WithValue(pkgctx.NewSystemContext(), opKey{}, "parent-op")
	ctxA := context.WithValue(pkgctx.NewSystemContext(), opKey{}, "op-A")
	ctxB := context.WithValue(pkgctx.NewSystemContext(), opKey{}, "op-B")

	var buf bytes.Buffer
	captureFmt := &contextCaptureFormatter{}
	router := NewLogRouter()
	router.AddDestination("json", &buf, DebugLevel, NewJSONFormatter(pkgctx.NewSystemContext()))
	router.AddDestination("capture", &bytes.Buffer{}, DebugLevel, captureFmt)

	parentDC := &pkgctx.LoggingDecisionContext{
		OperationCtx: parentOpCtx,
		LoggingCtx:   pkgctx.NewLoggingContext(pkgctx.ProfileSystem),
		Component:    "comp_parent",
		Operation:    "op_parent",
		TraceEnabled: true,
	}

	root := &decisionContextLogger{
		router:      router,
		decisionCtx: parentDC,
		loggingCtx:  parentDC.LoggingCtx,
		projectRoot: t.TempDir(),
		destCache:   make(map[string]*destination),
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Fatalf("root.Close: %v", err)
		}
	}()

	secretTok := "synthetic-dcl-secret-555"
	base := root.WithFields(String("scope", "root"))
	childA := base.WithContext(ctxA).WithFields(
		String("branch", "A"),
		String("token", secretTok),
	).WithObjectRef("goal", "G-A")
	childB := base.WithContext(ctxB).WithFields(
		String("branch", "B"),
	).WithObjectRef("requirement", "R-B")

	// Parent decisionCtx.OperationCtx must NOT have been mutated by child clones.
	if got := parentDC.OperationCtx.Value(opKey{}); got != "parent-op" {
		t.Fatalf("parent decisionCtx.OperationCtx mutated: got %v, want parent-op", got)
	}

	base.Info("root_event")
	childA.Error("child_a\r\nforged Bearer "+secretTok, errors.New("fail\ntoken="+secretTok))
	childB.Info("child_b_event")

	if len(captureFmt.captured) != 3 {
		t.Fatalf("expected 3 captured entries, got %d", len(captureFmt.captured))
	}
	if got := captureFmt.captured[0].Context.Value(opKey{}); got != "parent-op" {
		t.Fatalf("expected root entry context parent-op, got %v", got)
	}
	if got := captureFmt.captured[1].Context.Value(opKey{}); got != "op-A" {
		t.Fatalf("expected childA entry context op-A, got %v", got)
	}
	if got := captureFmt.captured[2].Context.Value(opKey{}); got != "op-B" {
		t.Fatalf("expected childB entry context op-B, got %v", got)
	}

	if _, leaked := captureFmt.captured[0].Fields["branch"]; leaked {
		t.Fatalf("child field leaked to parent: %+v", captureFmt.captured[0].Fields)
	}
	if _, leaked := captureFmt.captured[0].Fields[objectFieldKeyObjectRef]; leaked {
		t.Fatalf("child object_ref leaked to parent: %+v", captureFmt.captured[0].Fields)
	}

	raw := buf.String()
	if strings.Contains(raw, secretTok) {
		t.Fatalf("secret leaked in decisionContextLogger JSON output: %s", raw)
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSONL lines, got %d: %s", len(lines), raw)
	}
	var entryA map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &entryA); err != nil {
		t.Fatalf("unmarshal entryA: %v", err)
	}
	if entryA["scope"] != "root" || entryA["branch"] != "A" {
		t.Fatalf("missing cloned fields in entryA: %+v", entryA)
	}
	if entryA["token"] != maskedSecretValue {
		t.Fatalf("expected masked token field, got %v", entryA["token"])
	}
	refA, ok := entryA[objectFieldKeyObjectRef].(map[string]any)
	if !ok || refA[objectFieldKeyKind] != "goal" || refA[objectFieldKeyID] != "G-A" {
		t.Fatalf("unexpected object_ref in entryA: %+v", entryA[objectFieldKeyObjectRef])
	}

	// Verify file destination created by childA is tracked in root.destCache and closed by root.Close().
	childAFile := filepath.Join(root.projectRoot, paths.ProjectDataDir, paths.LogsDir, "components", "comp_parent-events.json")
	if !fileutil.Exists(childAFile) {
		t.Fatalf("expected component log file at %s", childAFile)
	}
	if len(root.destCache) == 0 {
		t.Fatal("expected root.destCache to hold destination opened by child clone")
	}
}
