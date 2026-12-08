package vds

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestApplyIndependentVerifyYes_PartialSurgicalFallbackUpdatesAllTargetChunks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "chunks.yaml")

	// C1 has an explicit independent_verify line (matched during surgical pass),
	// while C2 omits the field (forces fallback to full YAML rewrite).
	// Previously surgicalSetIndependentVerifyYes deleted C1 from the caller's toSet map,
	// causing the fallback rewrite to silently drop C1!
	raw := `schema: zqk_vds_chunks_v1
chunks:
  - chunk_id: C1
    stage: implement
    claim: first chunk
    independent_verify: no
  - chunk_id: C2
    stage: implement
    claim: second chunk
`
	if err := fileutil.WriteFile(path, []byte(raw), paths.FilePerm600); err != nil {
		t.Fatalf("write chunks: %v", err)
	}

	updated, err := ApplyIndependentVerifyYes(path, []string{"C1", "C2"})
	if err != nil {
		t.Fatalf("ApplyIndependentVerifyYes: %v", err)
	}
	if updated != 2 {
		t.Fatalf("updated = %d, want 2", updated)
	}

	got, err := LoadChunks(path)
	if err != nil {
		t.Fatalf("LoadChunks: %v", err)
	}
	for _, c := range got {
		if c.IndependentVerify != "yes" {
			t.Errorf("chunk %s IndependentVerify = %q, want \"yes\"", c.ChunkID, c.IndependentVerify)
		}
	}
}
