package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/adapters/ide"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// PruneOptions configures PruneStaleEntries.
type PruneOptions struct {
	Global      bool
	DryRun      bool
	HomeDir     string
	ProjectRoot string
}

// PrunedEntry describes a single stale ZQK-owned MCP server entry removed (or previewed).
type PrunedEntry struct {
	ConfigLabel string `json:"config_label"`
	ConfigPath  string `json:"config_path"`
	ServerKey   string `json:"server_key"`
	PinnedRoot  string `json:"pinned_root"`
	Reason      string `json:"reason"`
	Managed     bool   `json:"managed"`
}

// PruneFileResult summarizes pruning activity for one MCP config file.
type PruneFileResult struct {
	Label     string `json:"label"`
	Path      string `json:"path"`
	Pruned    int    `json:"pruned"`
	Preserved int    `json:"preserved"`
	Modified  bool   `json:"modified"`
}

// PruneReport is the structured output of PruneStaleEntries.
type PruneReport struct {
	DryRun       bool              `json:"dry_run"`
	Global       bool              `json:"global"`
	ScannedFiles int               `json:"scanned_files"`
	PrunedCount  int               `json:"pruned_count"`
	Pruned       []PrunedEntry     `json:"pruned"`
	Files        []PruneFileResult `json:"files,omitempty"`
}

// PruneStaleEntries scans MCP config files for ZQK-owned server entries whose
// pinned project root (env.ZQK_PROJECT_ROOT or cwd) no longer exists on disk,
// and removes them while preserving live ZQK entries and all non-ZQK servers.
func PruneStaleEntries(opts PruneOptions) (*PruneReport, error) {
	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir == "" && opts.Global {
		h, err := fileutil.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("failed to resolve home directory: %w", err)
		}
		homeDir = h
	}

	targets := collectPruneTargets(opts, homeDir)
	report := &PruneReport{
		DryRun: opts.DryRun,
		Global: opts.Global,
		Pruned: make([]PrunedEntry, 0),
	}

	// Sort deterministically by label, deduplicating by cleaned path.
	labels := sortedStringMapKeys(targets)

	seenPaths := make(map[string]struct{}, len(targets))
	for _, label := range labels {
		cfgPath := filepath.Clean(targets[label])
		if cfgPath == "" || cfgPath == "." {
			continue
		}
		if _, dup := seenPaths[cfgPath]; dup {
			continue
		}
		seenPaths[cfgPath] = struct{}{}

		if !fileutil.IsRegularFile(cfgPath) {
			continue
		}

		report.ScannedFiles++
		fileRes, pruned, err := pruneConfigFile(label, cfgPath, opts.ProjectRoot, opts.DryRun)
		if err != nil {
			return nil, err
		}
		if fileRes != nil {
			report.Files = append(report.Files, *fileRes)
		}
		report.Pruned = append(report.Pruned, pruned...)
	}

	report.PrunedCount = len(report.Pruned)
	return report, nil
}

func collectPruneTargets(opts PruneOptions, homeDir string) map[string]string {
	targets := make(map[string]string)
	if opts.Global {
		for label, p := range collectGlobalConfigSnapshotTargets(homeDir) {
			targets[label] = p
		}
		if cleanHome := filepath.Clean(strings.TrimSpace(homeDir)); cleanHome != "" && cleanHome != "." {
			targets["Gemini (Global)"] = filepath.Join(cleanHome, ".gemini", "config", "mcp_config.json")
		}
		return targets
	}

	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return targets
	}
	for _, a := range ide.All() {
		label, cfgPath := a.WorkspaceConfig(projectRoot)
		if label != "" && cfgPath != "" {
			targets[label] = filepath.Clean(cfgPath)
		}
	}
	return targets
}

func pruneConfigFile(label, cfgPath, projectRoot string, dryRun bool) (*PruneFileResult, []PrunedEntry, error) {
	data, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", cfgPath, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &PruneFileResult{Label: label, Path: cfgPath}, nil, nil
	}

	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawDoc); err != nil {
		// Leave malformed/foreign JSON files untouched.
		logging.LogSwallowedError(err)
		return &PruneFileResult{Label: label, Path: cfgPath}, nil, nil
	}

	rawServersBytes, hasServers := rawDoc["mcpServers"]
	if !hasServers || len(bytes.TrimSpace(rawServersBytes)) == 0 {
		return &PruneFileResult{Label: label, Path: cfgPath}, nil, nil
	}

	var rawServers map[string]json.RawMessage
	if err := json.Unmarshal(rawServersBytes, &rawServers); err != nil {
		logging.LogSwallowedError(err)
		return &PruneFileResult{Label: label, Path: cfgPath}, nil, nil
	}

	keys := make([]string, 0, len(rawServers))
	for k := range rawServers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var pruned []PrunedEntry
	preserved := 0

	for _, key := range keys {
		var entry mcpServerConfig
		if err := json.Unmarshal(rawServers[key], &entry); err != nil {
			preserved++
			continue
		}

		owned, stamped := isZQKOwnedServerEntry(entry)
		if !owned {
			preserved++
			continue
		}

		pinnedRoot := extractServerConfigProjectPin(entry)
		if pinnedRoot == "" {
			preserved++
			continue
		}

		if directoryExists(pinnedRoot) {
			preserved++
			continue
		}

		pruned = append(pruned, PrunedEntry{
			ConfigLabel: label,
			ConfigPath:  cfgPath,
			ServerKey:   key,
			PinnedRoot:  pinnedRoot,
			Reason:      "project root directory does not exist",
			Managed:     stamped,
		})
		delete(rawServers, key)
	}

	res := &PruneFileResult{
		Label:     label,
		Path:      cfgPath,
		Pruned:    len(pruned),
		Preserved: preserved,
	}

	if len(pruned) > 0 && !dryRun {
		if err := GuardHostGlobalConfigWrite(projectRoot, cfgPath); err != nil {
			return nil, nil, err
		}
		updatedServers, err := json.Marshal(rawServers)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal mcpServers for %s: %w", cfgPath, err)
		}
		rawDoc["mcpServers"] = updatedServers
		updatedDoc, err := json.MarshalIndent(rawDoc, "", "  ")
		if err != nil {
			return nil, nil, fmt.Errorf("marshal config %s: %w", cfgPath, err)
		}
		if err := fileutil.WriteStandardFile(cfgPath, updatedDoc); err != nil {
			return nil, nil, fmt.Errorf("write config %s: %w", cfgPath, err)
		}
		res.Modified = true
	}

	return res, pruned, nil
}

// isZQKOwnedServerEntry reports whether an MCP server entry is owned by ZQK
// (either explicitly stamped with ZQK_MANAGED=1, or carrying ZQK_PROJECT_ROOT
// with ZQK's ["mcp", "serve"] / ["mcp", "ide-adapter"] args).
func isZQKOwnedServerEntry(entry mcpServerConfig) (owned bool, stamped bool) {
	managedKey := zqkenv.Managed().Name()
	for k, v := range entry.Env {
		if (strings.EqualFold(k, managedKey) || strings.EqualFold(k, "ZQK_MANAGED")) && strings.TrimSpace(v) == "1" {
			return true, true
		}
	}

	hasProjectRootEnv := false
	projectRootKey := zqkenv.ProjectRoot().Name()
	for k, v := range entry.Env {
		if (strings.EqualFold(k, projectRootKey) || strings.EqualFold(k, "ZQK_PROJECT_ROOT")) && strings.TrimSpace(v) != "" {
			hasProjectRootEnv = true
			break
		}
	}

	if hasProjectRootEnv && hasZQKMCPArgs(entry.Args) {
		return true, false
	}
	return false, false
}

func hasZQKMCPArgs(args []string) bool {
	if len(args) < 2 {
		return false
	}
	return args[0] == "mcp" && (args[1] == "serve" || args[1] == "ide-adapter")
}

func directoryExists(path string) bool {
	st, err := fileutil.Stat(path)
	return err == nil && st.IsDir()
}

func sortedStringMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
