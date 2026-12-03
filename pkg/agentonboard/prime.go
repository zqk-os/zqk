package agentonboard

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DefaultAgentHooksJSON returns the default .agents/hooks.json content.
func DefaultAgentHooksJSON() string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`{
  "subagent-context-enforcer": {
    "PreToolUse": [
      {
        "matcher": "invoke_subagent",
        "hooks": [
          {
            "type": "command",
            "command": "for p in ./bin/%s ../bin/%s \"$HOME/.gemini/antigravity-cli/bin/%s\"; do if [ -x \"$p\" ]; then exec \"$p\" agent hook pre-subagent --vendor antigravity; fi; done; exec %s agent hook pre-subagent --vendor antigravity",
            "timeout": 45
          }
        ]
      }
    ]
  },
  "cap-loop-anti-idle": {
    "Stop": [
      {
        "type": "command",
        "command": "for p in ./bin/%s ../bin/%s \"$HOME/.gemini/antigravity-cli/bin/%s\"; do if [ -x \"$p\" ]; then exec \"$p\" agent hook stop --vendor antigravity; fi; done; exec %s agent hook stop --vendor antigravity",
        "timeout": 15
      }
    ]
  }
}
`, exe, exe, exe, exe, exe, exe, exe, exe)
}

// DefaultClaudeCodeSettingsJSON returns Claude Code native .claude/settings.json hooks (#1309).
func DefaultClaudeCodeSettingsJSON() string {
	exe := brand.ExecutableName()
	return fmt.Sprintf(`{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Agent",
        "hooks": [
          {
            "type": "command",
            "command": "if [ -x ./bin/%s ]; then exec ./bin/%s agent hook pre-subagent --vendor claude_code; else exec %s agent hook pre-subagent --vendor claude_code; fi",
            "timeout": 30
          }
        ]
      }
    ]
  }
}
`, exe, exe, exe)
}

func hasVendorID(vendors []Vendor, id VendorID) bool {
	for _, v := range vendors {
		if v.ID == id {
			return true
		}
	}
	return false
}

func hasAgentHooksVendor(vendors []Vendor) bool {
	for _, v := range vendors {
		if v.ID == VendorAgent || v.ID == VendorGemini {
			return true
		}
	}
	// Preserve universal .agents/hooks.json when running default/all-vendor priming
	// without an explicit Claude-Code-only selection.
	if hasVendorID(vendors, VendorAgentsMD) && !hasVendorID(vendors, VendorClaudeCode) {
		return true
	}
	return false
}

// WriteResult summarizes a prime-workspace write pass.
type WriteResult struct {
	Written []string
	Skipped []string // existing files left untouched (use Force to overwrite)
}

// WriteVendorConfigs writes BootPayloadFor each vendor's config paths.
// Existing files are skipped unless force is true (non-destructive default).
func WriteVendorConfigs(projectRoot string, vendors []Vendor, dryRun, force bool) (WriteResult, error) {
	var out WriteResult
	for _, v := range vendors {
		payload := []byte(BootPayloadFor(v))
		for _, rel := range v.ConfigRelPaths {
			relSlash := filepath.ToSlash(rel)
			abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
			exists := pathExists(abs)
			if exists && !force {
				out.Skipped = append(out.Skipped, relSlash)
				continue
			}
			if dryRun {
				out.Written = append(out.Written, relSlash)
				continue
			}
			if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
				return out, errfmt.Newf("ensure dir for %s", relSlash).Wrap(err)
			}
			if err := fileutil.WriteSecureFile(abs, payload); err != nil {
				return out, errfmt.Newf("write agent config %s", relSlash).Wrap(err)
			}
			out.Written = append(out.Written, relSlash)
		}
	}

	if hasAgentHooksVendor(vendors) {
		targetHooks := []string{".agents/hooks.json"}
		if pathExists(filepath.Join(projectRoot, ".agent")) {
			targetHooks = append(targetHooks, ".agent/hooks.json")
		}
		for _, hooksRel := range targetHooks {
			hooksAbs := filepath.Join(projectRoot, filepath.FromSlash(hooksRel))
			if pathExists(hooksAbs) && !force {
				out.Skipped = append(out.Skipped, hooksRel)
				continue
			}
			if dryRun {
				out.Written = append(out.Written, hooksRel)
				continue
			}
			if err := fileutil.EnsureDir(filepath.Dir(hooksAbs)); err != nil {
				return out, errfmt.Newf("ensure dir for %s", hooksRel).Wrap(err)
			}
			if err := fileutil.WriteSecureFile(hooksAbs, []byte(DefaultAgentHooksJSON())); err != nil {
				return out, errfmt.Newf("write hooks config %s", hooksRel).Wrap(err)
			}
			out.Written = append(out.Written, hooksRel)
		}
	}

	if hasVendorID(vendors, VendorClaudeCode) {
		claudeSettingsRel := ".claude/settings.json"
		claudeSettingsAbs := filepath.Join(projectRoot, filepath.FromSlash(claudeSettingsRel))
		if pathExists(claudeSettingsAbs) && !force {
			out.Skipped = append(out.Skipped, claudeSettingsRel)
		} else if dryRun {
			out.Written = append(out.Written, claudeSettingsRel)
		} else {
			if err := fileutil.EnsureDir(filepath.Dir(claudeSettingsAbs)); err != nil {
				return out, errfmt.Newf("ensure dir for %s", claudeSettingsRel).Wrap(err)
			}
			if err := fileutil.WriteSecureFile(claudeSettingsAbs, []byte(DefaultClaudeCodeSettingsJSON())); err != nil {
				return out, errfmt.Newf("write Claude Code hooks config %s", claudeSettingsRel).Wrap(err)
			}
			out.Written = append(out.Written, claudeSettingsRel)
		}
	}

	return out, nil
}

// SyncReport is the workspace→kernel registration artifact.
type SyncReport struct {
	Schema         string           `json:"schema"`
	UpdatedAt      string           `json:"updated_at"`
	Vector         string           `json:"vector"`
	Fingerprint    string           `json:"fingerprint,omitempty"`
	Detected       []DetectedVendor `json:"detected"`
	PrimedFiles    []string         `json:"primed_files"`
	SkippedFiles   []string         `json:"skipped_files,omitempty"`
	PackPaths      []string         `json:"pack_paths,omitempty"`
	SkillsLinked   []string         `json:"skills_linked,omitempty"`
	SkillsPruned   []string         `json:"skills_pruned,omitempty"`
	EdgeSignals    []EdgeSignal     `json:"edge_signals,omitempty"`
	SeatingCreated int              `json:"seating_created"`
	SmokeOK        bool             `json:"smoke_ok"`
	Notes          []string         `json:"notes,omitempty"`
}

// WriteSyncReport persists the sync report under SyncReportRelPath.
func WriteSyncReport(projectRoot string, report SyncReport, dryRun bool) (relPath string, err error) {
	relPath = SyncReportRelPath
	if report.Schema == "" {
		report.Schema = SyncReportSchema
	}
	if report.UpdatedAt == "" {
		report.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if dryRun {
		return relPath, nil
	}
	abs := filepath.Join(projectRoot, filepath.FromSlash(relPath))
	if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
		return "", errfmt.Newf("ensure sync report dir").Wrap(err)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", errfmt.Newf("marshal sync report").Wrap(err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteSecureFile(abs, data); err != nil {
		return "", errfmt.Newf("write sync report").Wrap(err)
	}
	return relPath, nil
}

// ReadSyncReport loads an existing sync report if present.
func ReadSyncReport(projectRoot string) (*SyncReport, error) {
	abs := filepath.Join(projectRoot, filepath.FromSlash(SyncReportRelPath))
	data, err := fileutil.ReadFile(abs)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("read sync report").Wrap(err)
	}
	var report SyncReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, errfmt.Newf("parse sync report").Wrap(err)
	}
	return &report, nil
}
