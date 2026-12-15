package vds

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func exampleChunksYAML() string {
	evalJSON := paths.CLIUsage("workflow", "vds", "evaluate", "--format", "json")
	evalBrief := paths.CLIUsage("workflow", "vds", "evaluate", "--format", "agent-prompt")
	return `# Verifiable Decomposition Spine — working chunks
# Policy: POL-WORKFLOW-VDS
# Evaluate: ` + evalJSON + `
# Brief:    ` + evalBrief + `
#
# Each chunk must stand alone. Chat is never evidence.

schema: zqk_vds_chunks_v1
chunks:
  - chunk_id: vds-bootstrap-profiles
    stage: intent_capture
    claim: "Workspace has default VDS spine and customization profiles installed"
    rubric_ref: POL-WORKFLOW-VDS#chunk-contract
    dsl_checks:
      - path_exists:` + DefaultSpineProfileRel + `
      - path_exists:` + DefaultCustomizationProfileRel + `
    evidence_refs:
      - ` + DefaultSpineProfileRel + `
      - ` + DefaultCustomizationProfileRel + `
    gate_intent: yes
    independent_verify: pending
`
}

// InitChunksFile writes the default chunks scaffold if missing (or force).
func InitChunksFile(projectRoot string, force bool) (path string, created bool, err error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", false, errfmt.Errorf("vds: project root is required")
	}
	path = filepath.Join(projectRoot, DefaultChunksRel)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return path, false, errfmt.Errorf("vds: mkdir: %w", err)
	}
	if !force {
		if _, err := fileutil.Stat(path); err == nil {
			return path, false, nil
		}
	}
	if err := fileutil.WriteFile(path, []byte(exampleChunksYAML()), paths.FilePerm644); err != nil {
		return path, false, errfmt.Errorf("vds: write chunks: %w", err)
	}
	return path, true, nil
}
