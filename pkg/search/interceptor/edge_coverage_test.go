package interceptor

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInterceptor_DefaultAndNilReceiverEdges(t *testing.T) {
	var nilIn *PipelineInterceptor
	if _, err := nilIn.Intercept(context.Background(), InterceptRequest{CommandLine: "grep foo ."}); err == nil {
		t.Fatal("expected error from nil PipelineInterceptor.Intercept")
	}

	def := NewDefaultInterceptor()
	if def == nil {
		t.Fatal("expected non-nil NewDefaultInterceptor")
	}
	res, err := def.Intercept(context.Background(), InterceptRequest{
		CommandLine: "grep -rn foo pkg/",
		ProjectRoot: t.TempDir(),
	})
	if err != nil || res == nil {
		t.Fatalf("DefaultInterceptor.Intercept failed: res=%v err=%v", res, err)
	}

	res2, err := Intercept(context.Background(), InterceptRequest{
		CommandLine: "grep -rn bar pkg/",
		ProjectRoot: t.TempDir(),
	})
	if err != nil || res2 == nil {
		t.Fatalf("package Intercept failed: res=%v err=%v", res2, err)
	}
}

func TestParseShortFlagCluster_AllFlagForms(t *testing.T) {
	// Attached values: -y, -w, -F, -ePATTERN, -fjson, -C3, -m5, -tgo
	var p1 ParsedSearchCommand
	parseShortFlagCluster("-ywFehello", []string{"-ywFehello"}, 0, 1, &p1)
	if !p1.IgnoreCase || !p1.WordRegexp || !p1.Regex || p1.Pattern != "hello" {
		t.Fatalf("unexpected p1: %+v", p1)
	}

	var p2 ParsedSearchCommand
	parseShortFlagCluster("-fjson", []string{"-fjson"}, 0, 1, &p2)
	if p2.Format != "json" {
		t.Fatalf("expected attached format json, got %q", p2.Format)
	}

	var p3 ParsedSearchCommand
	idx := parseShortFlagCluster("-f", []string{"-f", "yaml"}, 0, 2, &p3)
	if idx != 1 || p3.Format != "yaml" {
		t.Fatalf("expected separate format yaml, got idx=%d format=%q", idx, p3.Format)
	}

	var p4 ParsedSearchCommand
	parseShortFlagCluster("-C4", []string{"-C4"}, 0, 1, &p4)
	if p4.ContextLines != 4 {
		t.Fatalf("expected ContextLines=4, got %d", p4.ContextLines)
	}

	var p5 ParsedSearchCommand
	idx = parseShortFlagCluster("-C", []string{"-C", "2"}, 0, 2, &p5)
	if idx != 1 || p5.ContextLines != 2 {
		t.Fatalf("expected ContextLines=2, got idx=%d c=%d", idx, p5.ContextLines)
	}

	var p6 ParsedSearchCommand
	parseShortFlagCluster("-m7", []string{"-m7"}, 0, 1, &p6)
	if p6.MaxCount != 7 {
		t.Fatalf("expected MaxCount=7, got %d", p6.MaxCount)
	}

	var p7 ParsedSearchCommand
	idx = parseShortFlagCluster("-m", []string{"-m", "9"}, 0, 2, &p7)
	if idx != 1 || p7.MaxCount != 9 {
		t.Fatalf("expected MaxCount=9, got idx=%d m=%d", idx, p7.MaxCount)
	}

	var p8 ParsedSearchCommand
	parseShortFlagCluster("-tgo", []string{"-tgo"}, 0, 1, &p8)
	if p8.TypeExtension != "go" {
		t.Fatalf("expected TypeExtension=go, got %q", p8.TypeExtension)
	}

	var p9 ParsedSearchCommand
	idx = parseShortFlagCluster("-t", []string{"-t", "md"}, 0, 2, &p9)
	if idx != 1 || p9.TypeExtension != "md" {
		t.Fatalf("expected TypeExtension=md, got idx=%d t=%q", idx, p9.TypeExtension)
	}

	var p10 ParsedSearchCommand
	parseShortFlagCluster("-z", []string{"-z"}, 0, 1, &p10)
	if !p10.HasUnsupportedFlags || p10.UnsupportedFlag != "z" {
		t.Fatalf("expected unsupported flag z, got %+v", p10)
	}
}

func TestIsExternalPath_TildeEnvAndRelativeEdges(t *testing.T) {
	root := t.TempDir()
	otherHome := t.TempDir()

	if isExternalPath("", root, root, nil) {
		t.Fatal("empty target should not be external")
	}
	if isExternalPath(".", root, root, nil) {
		t.Fatal("dot target should not be external")
	}
	if !isExternalPath("~", root, root, map[string]string{"HOME": otherHome}) {
		t.Fatal("~ pointing outside root should be external")
	}
	if !isExternalPath("~/sub", root, root, map[string]string{"HOME": otherHome}) {
		t.Fatal("~/sub pointing outside root should be external")
	}
	if isExternalPath("pkg/foo", "", root, nil) {
		t.Fatal("relative child with empty cwd should be internal")
	}
	if !isExternalPath("../outside", root, root, nil) {
		t.Fatal("parent escape should be external")
	}
	if isExternalPath(filepath.Join(root, "pkg"), root, root, nil) {
		t.Fatal("absolute child inside root should be internal")
	}
}
