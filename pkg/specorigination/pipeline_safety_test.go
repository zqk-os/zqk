// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package specorigination

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStages_RejectTypedNilState(t *testing.T) {
	t.Parallel()
	var typedNil *State
	pctx := &pipeline.Context{Outcome: make(map[string]any)}

	stages := []struct {
		name string
		fn   func(*pipeline.Context, any) (any, error)
	}{
		{"normalize", stageNormalize},
		{"decide", stageDecide},
		{"commit", stageCommit},
		{"cross_membrane", stageCrossMembrane},
		{"materialize_indexes", stageMaterializeIndexes},
		{"trigger", stageTrigger},
		{"finalize", stageFinalize},
	}
	for _, st := range stages {
		if _, err := st.fn(pctx, typedNil); err == nil {
			t.Errorf("stage %s: expected error for typed-nil *State, got nil", st.name)
		}
	}
}

func TestLoadYAMLConfigDoc_EmptyFileInitializesMap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.yaml")
	if err := fileutil.WriteFile(path, []byte("# comment-only YAML\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	doc, err := loadYAMLConfigDoc(path)
	if err != nil {
		t.Fatalf("loadYAMLConfigDoc failed: %v", err)
	}
	if doc.doc == nil {
		t.Fatalf("expected non-nil doc map for empty YAML")
	}

	// Mutating and atomically writing back must not panic.
	mutateKindMappings(doc.doc, "widget", "widgets")
	if err := writeYAMLConfigDoc(path, doc); err != nil {
		t.Fatalf("writeYAMLConfigDoc failed: %v", err)
	}
}
